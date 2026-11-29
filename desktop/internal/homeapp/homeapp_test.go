package homeapp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/jose00735/koriot/core/api"
	"github.com/jose00735/koriot/core/hub"
	"github.com/jose00735/koriot/core/plugin"
	"github.com/jose00735/koriot/core/store"
	"github.com/jose00735/koriot/plugins"
)

func TestParsePairLink(t *testing.T) {
	r, err := ParsePairLink("koriot://pair?addr=192.168.1.20%3A8737&hub=hub-ab12&name=Raspberry+Pi&secret=0123456789abcdef0123")
	if err != nil || r.ID != "hub-ab12" || r.Addr != "192.168.1.20:8737" || r.Name != "Raspberry Pi" {
		t.Fatalf("%+v %v", r, err)
	}
	for _, bad := range []string{"https://x", "koriot://pair?hub=x", "koriot://pair?hub=x&addr=nohost&secret=0123456789abcdef0"} {
		if _, err := ParsePairLink(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

// The install script must be valid shell (it runs on the Pi over SSH).
func TestInstallScriptSyntax(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash")
	}
	script := strings.Join([]string{"set -e", "printf '%s' '" + strings.ReplaceAll(unit, "'", "'\\''") + "' > /dev/null"}, "\n")
	cmd := exec.Command("bash", "-n", "-c", script)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
}

// A "Pi": a real hub behind the API with a token, as korhub runs it.
func fakePi(t *testing.T) (*hub.Hub, *httptest.Server, string) {
	ms, _ := plugin.LoadFS(plugins.FS, "p")
	h, err := hub.New(hub.Options{DataDir: t.TempDir(), Plugins: ms, ID: "hub-pi1", Name: "Raspberry Pi"})
	if err != nil {
		t.Fatal(err)
	}
	h.Start()
	mux := http.NewServeMux()
	mux.Handle("/api/", http.StripPrefix("/api", (&api.Server{H: h, Token: "pisecret0123456789"}).Handler()))
	ts := httptest.NewServer(mux)
	u, _ := url.Parse(ts.URL)
	link := "koriot://pair?" + url.Values{"hub": {"hub-pi1"}, "name": {"Raspberry Pi"}, "addr": {u.Host}, "secret": {"pisecret0123456789"}}.Encode()
	return h, ts, link
}

func TestPairPushActivateProxyMirror(t *testing.T) {
	pi, ts, link := fakePi(t)
	defer ts.Close()
	defer pi.Stop()
	m, err := New(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Stop()
	// a device on this PC first
	if _, err := m.Local.UpdateConfig(0, "test", func(c *store.Config) error {
		c.Devices = append(c.Devices, store.DeviceConfig{ID: "lamp", Name: "Lamp", Plugin: "sim-outlet"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	r, err := ParsePairLink(link)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Pair(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Push(context.Background(), r.ID); err != nil {
		t.Fatal(err)
	}
	if got := pi.Config().Devices; len(got) != 1 || got[0].ID != "lamp" {
		t.Fatalf("pi devices %+v", got)
	}
	if err := m.Activate(r.ID); err != nil {
		t.Fatal(err)
	}
	if m.Local.Role() != "standby" {
		t.Fatalf("local role %s", m.Local.Role())
	}
	// the dashboard now talks to the Pi through the proxy
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/state", nil))
	var st api.State
	json.Unmarshal(rec.Body.Bytes(), &st)
	if rec.Code != 200 || st.Hub.ID != "hub-pi1" || len(st.Devices) != 1 {
		t.Fatalf("proxy %d %s", rec.Code, rec.Body.String())
	}
	// a change made on the Pi is mirrored back to this PC
	pi.UpdateConfig(0, "pi", func(c *store.Config) error { c.Home.Name = "Casa"; return nil })
	m.mirror()
	if m.Local.Config().Home.Name != "Casa" {
		t.Fatalf("mirror: %q", m.Local.Config().Home.Name)
	}
	// the Pi going away: the proxy reports it, and this PC can take over
	ts.Close()
	rec = httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/state", nil))
	if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "hub_offline") {
		t.Fatalf("offline: %d %s", rec.Code, rec.Body.String())
	}
	if err := m.Activate("local"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		d, ok := m.Local.Device("lamp")
		if ok && d.Online {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("this PC did not take over the lamp")
		}
		time.Sleep(50 * time.Millisecond)
	}
	_ = os.Getenv
}
