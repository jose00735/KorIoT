package homeapp

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jose00735/koriot/core/api"
	"github.com/jose00735/koriot/core/grants"
	"github.com/jose00735/koriot/core/store"
	"github.com/jose00735/koriot/core/hub"
	"github.com/jose00735/koriot/core/plugin"
	"github.com/jose00735/koriot/plugins"
)

// The phone works through the PC; the PC goes away; the phone takes over;
// the PC comes back and, after settling, gets the home back.
func TestStandInAndHandBack(t *testing.T) {
	ms, _ := plugin.LoadFS(plugins.FS, "p")
	pc, err := hub.New(hub.Options{DataDir: t.TempDir(), Plugins: ms, ID: "hub-pc", Name: "PC"})
	if err != nil {
		t.Fatal(err)
	}
	pc.Start()
	defer pc.Stop()
	var down atomic.Bool
	inner := http.StripPrefix("/api", (&api.Server{H: pc, Token: "pcsecret0123456789"}).Handler())
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if down.Load() {
			http.Error(w, "off", http.StatusServiceUnavailable)
			return
		}
		inner.ServeHTTP(w, r)
	}))
	defer ts.Close()
	u, _ := url.Parse(ts.URL)
	link := "koriot://pair?" + url.Values{"hub": {"hub-pc"}, "name": {"PC"}, "addr": {u.Host}, "secret": {"pcsecret0123456789"}}.Encode()

	phone, err := New(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer phone.Stop()
	rem, _ := ParsePairLink(link)
	if _, err := phone.Pair(context.Background(), rem); err != nil {
		t.Fatal(err)
	}
	if err := phone.Activate("hub-pc"); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	phone.failoverStep(now)
	if phone.StandingIn() || phone.Local.Role() != "standby" {
		t.Fatal("should work through the PC")
	}
	down.Store(true)
	phone.failoverStep(now.Add(30 * time.Second))
	if phone.StandingIn() {
		t.Fatal("took over too early")
	}
	phone.failoverStep(now.Add(100 * time.Second))
	if !phone.StandingIn() || phone.Local.Role() != "leader" {
		t.Fatal("should have taken over")
	}
	down.Store(false)
	phone.failoverStep(now.Add(110 * time.Second))
	if !phone.StandingIn() {
		t.Fatal("handed back before the PC settled")
	}
	phone.failoverStep(now.Add(110*time.Second + 2*time.Minute))
	if phone.StandingIn() || phone.Local.Role() != "standby" {
		t.Fatal("should have handed back")
	}
}

func TestShareLink(t *testing.T) {
	m, err := New(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Stop()
	v, err := m.Share(true)
	if err != nil {
		t.Skip("port in use here: ", err)
	}
	r, err := ParsePairLink(v.Link)
	if err != nil || r.Token == "" || r.ID == "" {
		t.Fatal(v, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	r.Addr = "127.0.0.1:" + fmtPort()
	var info hub.Info
	if err := remoteCall(ctx, r, "GET", "/hub", nil, &info); err != nil {
		t.Fatal(err)
	}
	m.Share(false)
}

func fmtPort() string { return "8737" }

// The owner invites Ana from the People API; her phone joins with the link
// and then sees only what is shared with her.
func TestJoinWithInvite(t *testing.T) {
	pc, err := New(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Stop()
	pc.Local.UpdateConfig(0, "t", func(c *store.Config) error {
		c.Devices = append(c.Devices, store.DeviceConfig{ID: "lamp", Name: "Lamp", Plugin: "sim-outlet"},
			store.DeviceConfig{ID: "tv", Name: "TV", Plugin: "sim-outlet"})
		return nil
	})
	srv := httptest.NewServer(http.StripPrefix("/api", pc.apiServer("ownertok0123456789").Handler()))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	in, _ := pc.people.NewInvite("", "Ana", "member")
	link := "koriot://join?" + url.Values{"hub": {pc.Local.Info().ID}, "name": {"PC"}, "addr": {u.Host}, "inv": {in.Code}}.Encode()
	phone, _ := New(t.TempDir(), nil)
	defer phone.Stop()
	rem, err := phone.Join(context.Background(), link, "Ana's Redmi", "")
	if err != nil || !rem.Member {
		t.Fatal(rem, err)
	}
	ana := pc.people.List()[0]
	g := []grants.Grant{{Devices: []string{"lamp"}, Allow: []string{"switch.*"}}}
	pc.people.Update(ana.ID, nil, nil, &g)
	var st struct {
		Devices []struct{ ID string }
		Me      *struct{ Name string }
	}
	if err := remoteCall(context.Background(), rem, "GET", "/state", nil, &st); err != nil {
		t.Fatal(err)
	}
	if len(st.Devices) != 1 || st.Devices[0].ID != "lamp" || st.Me == nil || st.Me.Name != "Ana" {
		t.Fatalf("%+v", st)
	}
	if err := remoteCall(context.Background(), rem, "GET", "/people", nil, nil); err == nil {
		t.Fatal("a member listed people")
	}
	if _, err := phone.Join(context.Background(), link, "again", ""); err == nil {
		t.Fatal("an invite worked twice")
	}
}
