package bus

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/jose00735/koriot/core/hub"
	"github.com/jose00735/koriot/core/model"
	"github.com/jose00735/koriot/core/people"
	"github.com/jose00735/koriot/core/plugin"
	"github.com/jose00735/koriot/core/store"
	"github.com/jose00735/koriot/plugins"
)

// fakeEMQX is an EMQX deployment: the management API (built-in database
// users and authorization rules) and the broker that obeys them.
type fakeEMQX struct {
	mu    sync.Mutex
	users map[string]string    // user → password
	rules map[string][]aclRule // user → rules
	calls []string
}

func (f *fakeEMQX) api(w http.ResponseWriter, r *http.Request) {
	if u, p, ok := r.BasicAuth(); !ok || u != "app" || p != "sec" {
		w.WriteHeader(401)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, r.Method+" "+r.URL.Path)
	path := strings.TrimPrefix(r.URL.Path, "/api/v5")
	switch {
	case path == apiUsers && r.Method == "GET":
		w.Write([]byte(`{"data":[]}`))
	case path == apiUsers && r.Method == "POST":
		var b struct {
			UserID   string `json:"user_id"`
			Password string
		}
		json.NewDecoder(r.Body).Decode(&b)
		if _, ok := f.users[b.UserID]; ok {
			w.WriteHeader(409)
			w.Write([]byte(`{"code":"ALREADY_EXISTS"}`))
			return
		}
		f.users[b.UserID] = b.Password
		w.WriteHeader(201)
	case strings.HasPrefix(path, apiUsers+"/"):
		u := strings.TrimPrefix(path, apiUsers+"/")
		if _, ok := f.users[u]; !ok {
			w.WriteHeader(404)
			return
		}
		if r.Method == "DELETE" {
			delete(f.users, u)
			w.WriteHeader(204)
			return
		}
		var b struct{ Password string }
		json.NewDecoder(r.Body).Decode(&b)
		f.users[u] = b.Password
	case path == apiRules && r.Method == "POST":
		var b []struct {
			Username string
			Rules    []aclRule
		}
		json.NewDecoder(r.Body).Decode(&b)
		for _, x := range b {
			if _, ok := f.rules[x.Username]; ok {
				w.WriteHeader(409)
				return
			}
			f.rules[x.Username] = x.Rules
		}
		w.WriteHeader(204)
	case strings.HasPrefix(path, apiRules+"/"):
		u := strings.TrimPrefix(path, apiRules+"/")
		if r.Method == "DELETE" {
			if _, ok := f.rules[u]; !ok {
				w.WriteHeader(404)
				return
			}
			delete(f.rules, u)
			w.WriteHeader(204)
			return
		}
		var b struct{ Rules []aclRule }
		json.NewDecoder(r.Body).Decode(&b)
		f.rules[u] = b.Rules
		w.WriteHeader(204)
	default:
		w.WriteHeader(404)
	}
}

// allowed applies a user's rules in order (EMQX: first match wins; no rules: allow).
func (f *fakeEMQX) allowed(user, topic string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range f.rules[user] {
		if r.Topic == "#" || strings.HasPrefix(topic, strings.TrimSuffix(r.Topic, "#")) {
			return r.Permission == "allow"
		}
	}
	return true
}

func (f *fakeEMQX) login(user, pass string) (string, bool, func(string) bool, func(string) bool) {
	f.mu.Lock()
	ok := user != "" && f.users[user] == pass
	f.mu.Unlock()
	can := func(t string) bool { return f.allowed(user, t) }
	return user, ok, can, can
}

// A family phone gets its own relay login, limited to its own topics; the
// hub's login gets a new password the phones never saw; removing the person
// deletes the phone's login.
func TestPhoneRelayLogins(t *testing.T) {
	dir := t.TempDir()
	ms, _ := plugin.LoadFS(plugins.FS, "p")
	h, err := hub.New(hub.Options{DataDir: dir, Plugins: ms, ID: "hub-h", Name: "Test", Role: "leader"})
	if err != nil {
		t.Fatal(err)
	}
	h.Start()
	defer h.Stop()
	ps, _ := people.Open(dir)
	in, _ := ps.NewInvite("", "Ana", "tenant")
	ana, phone, err := ps.Join(in.Code, "Ana's phone", "")
	if err != nil {
		t.Fatal(err)
	}
	saveSettings(dir, Settings{Port: freePort(t)})
	b := &HubBus{H: h, People: ps, Guard: &people.Guard{H: h, People: ps}, Token: "ownertoken", Dir: dir}
	if err := b.Start(); err != nil {
		t.Fatal(err)
	}
	defer b.Stop()
	h.UpdateConfig(0, "t", func(c *store.Config) error {
		c.Devices = append(c.Devices, store.DeviceConfig{ID: "ac", Name: "AC", Plugin: "sim-outlet", Host: phone.ID})
		return nil
	})

	f := &fakeEMQX{users: map[string]string{"koriot-hub": "typed-by-jose"}, rules: map[string][]aclRule{}}
	api := httptest.NewServer(http.HandlerFunc(f.api))
	defer api.Close()
	cloud := NewBroker(f.login)
	cport := freePort(t)
	cloud.Listen("127.0.0.1:" + strconv.Itoa(cport))
	defer cloud.Close()
	relay := "127.0.0.1:" + strconv.Itoa(cport)

	// without an API key a family phone gets no relay at all
	if err := b.SetRelays([]Relay{{Addr: relay, User: "koriot-hub", Pass: "typed-by-jose"}}); err != nil {
		t.Fatal(err)
	}
	if hs := b.HostingForPhone(context.Background(), phone.ID); len(hs.Relays) != 0 || len(hs.Notes) != 1 {
		t.Fatalf("no API: %+v", hs)
	}

	// with it: the hub's password changes, the relay reconnects with it
	if err := b.SetRelays([]Relay{{Addr: relay, User: "koriot-hub", API: &RelayAPI{URL: api.URL, AppID: "app", Secret: "sec"}}}); err != nil {
		t.Fatal(err)
	}
	wait(t, "the hub's login has a new password", func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.users["koriot-hub"] != "typed-by-jose"
	})
	wait(t, "the hub is back on the relay", func() bool { st := b.State().Relays[0]; return st.Connected && st.API != nil && st.API.OK })
	if _, ok, _, _ := f.login("koriot-hub", "typed-by-jose"); ok {
		t.Fatal("the old hub password still works")
	}

	hs := b.HostingForPhone(context.Background(), phone.ID)
	if len(hs.Relays) != 1 || hs.Relays[0].User != "koriot-"+phone.ID || hs.Relays[0].Pass == "" {
		t.Fatalf("phone hosting: %+v", hs)
	}
	for _, r := range hs.Relays {
		if r.User == "koriot-hub" {
			t.Fatal("a family phone got the hub's login")
		}
	}
	if !f.allowed(hs.Relays[0].User, "koriot/hub-h/host/"+phone.ID+"/dev/ac/raw") || f.allowed(hs.Relays[0].User, "koriot/hub-h/dev/ac/state") ||
		f.allowed(hs.Relays[0].User, "koriot/hub-h/host/ph-other/config") {
		t.Fatalf("phone rules: %+v", f.rules[hs.Relays[0].User])
	}
	// asking again doesn't make a new password
	if again := b.HostingForPhone(context.Background(), phone.ID); again.Relays[0].Pass != hs.Relays[0].Pass {
		t.Fatal("the phone's password changed on every call")
	}

	// the phone works through the relay with its own login
	away := &Agent{Hosting: hs, Token: phone.Token, Name: "Ana's phone", Plugins: ms}
	away.Start()
	wait(t, "opened through the relay", func() bool { return len(away.Hosted()) == 1 })
	if err := h.Command(context.Background(), model.Command{DeviceID: "ac", Capability: "switch", Action: "set", Params: map[string]any{"on": true}}); err != nil {
		t.Fatal(err)
	}
	wait(t, "on through the relay", func() bool {
		for _, d := range h.Devices() {
			if d.ID == "ac" {
				return d.State.Bool(model.CapSwitch, "on")
			}
		}
		return false
	})
	away.Stop()

	// Ana leaves: her phone's login is deleted on the relay
	if err := ps.Remove(ana.ID); err != nil {
		t.Fatal(err)
	}
	b.Reconcile()
	wait(t, "her login is gone", func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		_, u := f.users["koriot-"+phone.ID]
		_, r := f.rules["koriot-"+phone.ID]
		return !u && !r
	})
	if st := b.State().Relays[0].API; st.Phones != 0 {
		t.Fatalf("still counted: %+v", st)
	}
}

func TestNormalizeAPI(t *testing.T) {
	for in, want := range map[string]string{
		"k41e1661.ala.eu-central-1.emqxsl.com":                      "https://k41e1661.ala.eu-central-1.emqxsl.com:8443/api/v5",
		"https://k41e1661.ala.eu-central-1.emqxsl.com:8443/api/v5/": "https://k41e1661.ala.eu-central-1.emqxsl.com:8443/api/v5",
		"http://192.168.1.5:18083":                                  "http://192.168.1.5:18083/api/v5",
		"":                                                          "",
	} {
		if got := NormalizeAPI(in); got != want {
			t.Errorf("%q → %q, want %q", in, got, want)
		}
	}
}
