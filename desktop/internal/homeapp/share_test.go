package homeapp

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"github.com/jose00735/koriot/core/cloud/tuya"
	"github.com/jose00735/koriot/core/verbose"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jose00735/koriot/core/api"
	"github.com/jose00735/koriot/core/grants"
	"github.com/jose00735/koriot/core/hub"
	"github.com/jose00735/koriot/core/plugin"
	"github.com/jose00735/koriot/core/store"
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
	pdir := t.TempDir() // the phone has its own hub id (both run on this machine here)
	os.WriteFile(filepath.Join(pdir, "desktop.json"), []byte(`{"local_id":"ph-test"}`), 0o600)
	phone, _ := New(pdir, nil)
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
	// a log capture sealed on the phone opens only on the PC
	if len(rem.HubKey) == 0 {
		t.Fatal("no hub key from the join")
	}
	call := func(m *Manager, method, path string, body any, out any) int {
		data, _ := json.Marshal(body)
		rec := httptest.NewRecorder()
		m.DeskHandler().ServeHTTP(rec, httptest.NewRequest(method, path, bytes.NewReader(data)))
		if out != nil {
			json.Unmarshal(rec.Body.Bytes(), out)
		}
		return rec.Code
	}
	var sealed struct{ Name, B64 string }
	if c := call(phone, "POST", "/logs/seal", map[string]string{"data": `{"events":[1,2,3]}`}, &sealed); c != 200 || sealed.B64 == "" {
		t.Fatalf("seal: %d %+v %+v", c, sealed, phone.DeskState())
	}
	if bytes.Contains([]byte(sealed.B64), []byte("events")) {
		t.Fatal("not sealed")
	}
	if c := call(phone, "POST", "/logs/open", sealed, nil); c == 200 {
		t.Fatal("the phone opened its own capture")
	}
	var opened struct {
		Person string
		Data   json.RawMessage
	}
	if c := call(pc, "POST", "/logs/open", sealed, &opened); c != 200 || !bytes.Contains(opened.Data, []byte(`"events":[1,2,3]`)) ||
		!bytes.Contains(opened.Data, []byte(`"verbose"`)) || opened.Person != ana.ID {
		t.Fatalf("open: %d %+v", c, opened)
	}
	// setup, then leaving the home
	if c := call(phone, "PUT", "/setup", map[string]string{"lang": "es", "profile": "member", "name": "Ana"}, nil); c != 200 {
		t.Fatal("setup", c)
	}
	var st2 struct{ Setup Setup }
	call(phone, "GET", "/setup", nil, &st2)
	if !st2.Setup.Done || st2.Setup.Lang != "es" {
		t.Fatalf("%+v", st2)
	}
	// the verbose streams: a family member's zip is sealed to the hub
	verbose.Logf(verbose.Process, "a line for the test")
	var vz struct {
		Name, B64 string
		Sealed    bool
	}
	if c := call(phone, "POST", "/verbose/zip", map[string]string{}, &vz); c != 200 || !vz.Sealed || !strings.HasSuffix(vz.Name, ".korlog") {
		t.Fatalf("verbose zip: %d %+v", c, vz)
	}
	var vo struct{ Zip string }
	if c := call(pc, "POST", "/logs/open", vz, &vo); c != 200 || vo.Zip == "" {
		t.Fatalf("verbose open: %d", c)
	}
	zr, err := zip.NewReader(bytes.NewReader(mustB64(t, vo.Zip)), int64(len(mustB64(t, vo.Zip))))
	if err != nil || len(zr.File) != 3 || zr.File[0].Name != "broker.log" {
		t.Fatalf("zip: %v %d", err, len(zr.File))
	}
	vz.Sealed = false
	if c := call(pc, "POST", "/verbose/zip", map[string]string{}, &vz); c != 200 || vz.Sealed || !strings.HasSuffix(vz.Name, ".zip") {
		t.Fatalf("hub zip: %d %+v", c, vz)
	}
	if c := call(phone, "PUT", "/verbose", map[string]bool{"enabled": false}, nil); c != 200 || verbose.Enabled() {
		t.Fatal("verbose off")
	}
	call(phone, "PUT", "/verbose", map[string]bool{"enabled": true}, nil)
	if c := call(phone, "POST", "/leave", map[string]string{}, nil); c != 200 || phone.DeskState().Active != "local" || len(phone.snapshot().Remotes) != 0 || phone.SetupState()["setup"].(Setup).Done {
		t.Fatalf("leave %d %+v", c, phone.DeskState())
	}
	// a family member's phone stays one: no hub, no pairing as the owner's phone
	if !phone.MemberLocked() || phone.SetupState()["member_locked"] != true {
		t.Fatal("not locked")
	}
	if c := call(phone, "PUT", "/setup", map[string]string{"lang": "es", "profile": "hub", "name": "Ana"}, nil); c == 200 {
		t.Fatal("a family member's phone became a hub")
	}
	if c := call(phone, "POST", "/hubs/pair", map[string]string{"link": "koriot://pair?addr=1.2.3.4:8737&hub=x&secret=y"}, nil); c == 200 {
		t.Fatal("a family member's phone paired as the owner's")
	}
}

func mustB64(t *testing.T, s string) []byte {
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// A phone running the home has no Lab: it copies a vendor's app keys from
// the PC it's paired with.
func TestVendorKeysFromPC(t *testing.T) {
	pc, err := New(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Stop()
	srv := httptest.NewServer(http.StripPrefix("/api", pc.apiServer("ownertok0123456789").Handler()))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	pdir := t.TempDir()
	os.WriteFile(filepath.Join(pdir, "desktop.json"), []byte(`{"local_id":"ph-hub"}`), 0o600)
	phone, _ := New(pdir, nil)
	defer phone.Stop()
	if err := phone.ReadVendorKeys(context.Background(), "vta-plus"); err == nil || !strings.Contains(err.Error(), "paired") {
		t.Fatalf("unpaired: %v", err)
	}
	if _, err := phone.Pair(context.Background(), Remote{ID: pc.Local.Info().ID, Name: "Jose's PC", Addr: u.Host, Token: "ownertok0123456789"}); err != nil {
		t.Fatal(err)
	}
	if err := phone.ReadVendorKeys(context.Background(), "vta-plus"); err == nil || !strings.Contains(err.Error(), "doesn't have") {
		t.Fatalf("PC without keys: %v", err)
	}
	pc.saveVendor("vta-plus", vendorState{Profile: &tuya.Profile{Vendor: "VTA+", Package: "com.smart.vta", AppID: "k", AppSecret: "s"}})
	if err := phone.ReadVendorKeys(context.Background(), "vta-plus"); err != nil {
		t.Fatal(err)
	}
	if p := phone.loadVendor("vta-plus").Profile; p == nil || p.AppID != "k" {
		t.Fatalf("%+v", p)
	}
	var vs []VendorView
	for _, v := range phone.Vendors() {
		if v.ID == "vta-plus" {
			vs = append(vs, v)
		}
	}
	if len(vs) != 1 || !vs[0].Ready || vs[0].FromPC == "" || !vs[0].NoLab {
		t.Fatalf("%+v", vs)
	}
}
