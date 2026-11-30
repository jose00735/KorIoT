package homeapp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	ck "github.com/jose00735/koriot/core/cloud/ewelink"
	"github.com/jose00735/koriot/core/cloud/tuya"
	ewd "github.com/jose00735/koriot/core/driver/ewelink"
	"github.com/jose00735/koriot/core/netlog"
)

// A vendor cloud KorIoT can sign in to, to list the account's devices and
// their local keys. The app profile (keys read from the vendor's own app in
// the Lab) and the session stay on this PC.
type vendorDef struct {
	ID, Name, Package string
	Kind              string // "" = Tuya OEM app, "ewelink"
	Base              tuya.Profile
}

var vendorDefs = []vendorDef{
	{ID: "vta-plus", Name: "VTA+", Package: "com.smart.vta",
		Base: tuya.Profile{Vendor: "VTA+", Package: "com.smart.vta", Host: "a1-us.iotbing.com", AppVersion: "1.2.4", SDKVersion: "7.9.0"}},
	{ID: "ozom", Name: "OZOM", Package: "com.sodimac.ozomv2",
		Base: tuya.Profile{Vendor: "OZOM", Package: "com.sodimac.ozomv2", Host: "a1-us.ozomsmarthome.com", AppVersion: "1.1.4", SDKVersion: "7.11.0"}},
	// eWeLink's keys are built in (read from the app with the Lab, 5.30.0)
	{ID: "ewelink", Name: "eWeLink", Package: "com.coolkit", Kind: "ewelink"},
}

func vendorByID(id string) (vendorDef, bool) {
	for _, v := range vendorDefs {
		if v.ID == id {
			return v, true
		}
	}
	return vendorDef{}, false
}

// vendorState is saved per vendor in <home>/vendors/<id>.json.
type vendorState struct {
	Profile  *tuya.Profile `json:"profile,omitempty"`
	DeviceID string        `json:"device_id"`
	Email    string        `json:"email,omitempty"`
	Country  string        `json:"country,omitempty"`
	Session  *tuya.Session `json:"session,omitempty"`
	EWeLink  *ck.Session   `json:"ewelink,omitempty"`
	SignedIn time.Time     `json:"signed_in,omitempty"`
}

// VendorView is what the UI shows for a vendor.
type VendorView struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Package  string `json:"package"`
	Ready    bool   `json:"ready"`    // app keys are in place
	CanRead  bool   `json:"can_read"` // the Lab can read them now
	Email    string `json:"email,omitempty"`
	Country  string `json:"country,omitempty"`
	SignedIn bool   `json:"signed_in"`
	Kind     string `json:"kind,omitempty"`
	Account  string `json:"account_hint,omitempty"` // what to type: email (or +phone)
	// FromPC: on a phone, the PC hub the keys are copied from ("" = not paired)
	FromPC string `json:"from_pc,omitempty"`
	NoLab  bool   `json:"no_lab,omitempty"` // a phone: no Lab here
}

type vendorCache struct {
	mu   sync.Mutex
	devs map[string][]FoundDevice // vendor id -> last listing (with keys)
}

var vcache = vendorCache{devs: map[string][]FoundDevice{}}

// ewelinkBase points the eWeLink client elsewhere (tests).
var ewelinkBase func(region string) string

func (m *Manager) vendorPath(id string) string { return filepath.Join(m.dir, "vendors", id+".json") }

func (m *Manager) loadVendor(id string) vendorState {
	var s vendorState
	if b, err := os.ReadFile(m.vendorPath(id)); err == nil {
		json.Unmarshal(b, &s)
	}
	if s.DeviceID == "" {
		s.DeviceID = tuya.NewDeviceID()
	}
	return s
}

func (m *Manager) saveVendor(id string, s vendorState) error {
	os.MkdirAll(filepath.Dir(m.vendorPath(id)), 0o700)
	b, _ := json.MarshalIndent(s, "", " ")
	return os.WriteFile(m.vendorPath(id), b, 0o600)
}

// keyFiles are places an app-keys file for pkg may already be.
func (m *Manager) keyFiles(pkg string) []string {
	if m.eng == nil {
		return nil
	}
	cache := m.eng.Paths().Cache
	files := []string{m.eng.AppKeysPath(pkg)}
	if more, _ := filepath.Glob(filepath.Join(cache, "apks", "secrets", "*.json")); len(more) > 0 {
		files = append(files, more...)
	}
	return files
}

// importKeys builds the vendor's app profile from the first keys file that
// checks out.
func (m *Manager) importKeys(v vendorDef, s *vendorState) error {
	var last error = errors.New("no app keys yet")
	for _, f := range m.keyFiles(v.Package) {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		var probe struct{ Package string }
		json.Unmarshal(b, &probe)
		if probe.Package != "" && probe.Package != v.Package {
			continue
		}
		p, err := tuya.ProfileFromSecrets(b, v.Base)
		if err != nil {
			last = err
			continue
		}
		if p.Package != v.Package {
			continue
		}
		s.Profile = &p
		return nil
	}
	return last
}

// Vendors lists the vendor clouds and their state; app keys the Lab has
// already read are picked up on the way.
func (m *Manager) Vendors() []VendorView {
	var out []VendorView
	for _, v := range vendorDefs {
		s := m.loadVendor(v.ID)
		if v.Kind == "ewelink" {
			out = append(out, VendorView{ID: v.ID, Name: v.Name, Package: v.Package, Ready: true, Kind: v.Kind,
				Email: s.Email, Country: s.Country, SignedIn: s.EWeLink != nil, Account: "email, or phone number starting with +"})
			continue
		}
		if s.Profile == nil && m.importKeys(v, &s) == nil {
			m.saveVendor(v.ID, s)
			m.log("ok", v.Name+": app keys found and checked")
		}
		view := VendorView{ID: v.ID, Name: v.Name, Package: v.Package, Ready: s.Profile != nil,
			Email: s.Email, Country: s.Country, SignedIn: s.Session != nil, NoLab: m.eng == nil}
		if m.eng != nil {
			vm := m.eng.VM()
			view.CanRead = vm.State == "on"
		} else if pc, ok := m.pcRemote(); ok { // a phone: the keys come from the PC
			view.CanRead, view.FromPC = true, pc.Name
		}
		out = append(out, view)
	}
	return out
}

// ReadVendorKeys has the Lab read the vendor app's keys from the emulator.
func (m *Manager) ReadVendorKeys(ctx context.Context, id string) error {
	v, ok := vendorByID(id)
	if !ok {
		return errors.New("unknown vendor")
	}
	if m.eng == nil { // a phone running the home: the PC hub has them
		return m.keysFromPC(ctx, v)
	}
	if _, err := m.eng.ReadAppKeys(ctx, v.Package); err != nil {
		return err
	}
	s := m.loadVendor(id)
	s.Profile = nil
	if err := m.importKeys(v, &s); err != nil {
		return err
	}
	return m.saveVendor(id, s)
}

func (m *Manager) vendorClient(v vendorDef, s vendorState) (*tuya.Client, error) {
	if s.Profile == nil {
		return nil, errors.New("KorIoT needs " + v.Name + "'s app keys first")
	}
	tz := "UTC"
	if l := time.Local.String(); l != "" && l != "Local" {
		tz = l
	} else if z := os.Getenv("TZ"); z != "" {
		tz = z
	}
	return &tuya.Client{P: *s.Profile, DeviceID: s.DeviceID, Lang: "en_US", TimeZone: tz, Trace: m.trace}, nil
}

// VendorSignIn signs in to the vendor cloud and lists the account's devices.
// The password is used once and never saved.
func (m *Manager) VendorSignIn(ctx context.Context, id, email, password, country, tz string) ([]FoundDevice, error) {
	v, ok := vendorByID(id)
	if !ok {
		return nil, errors.New("unknown vendor")
	}
	email, country = strings.TrimSpace(email), strings.TrimPrefix(strings.TrimSpace(country), "+")
	if email == "" || password == "" {
		return nil, errors.New("enter the email and password you use in " + v.Name)
	}
	if country == "" {
		return nil, errors.New("enter your country calling code (57 for Colombia)")
	}
	s := m.loadVendor(id)
	if v.Kind != "ewelink" && s.Profile == nil && m.eng == nil { // a phone: copy the keys from the PC first
		if err := m.keysFromPC(ctx, v); err != nil {
			return nil, err
		}
		s = m.loadVendor(id)
	}
	if v.Kind == "ewelink" {
		c := &ck.Client{Trace: m.trace, Base: ewelinkBase}
		sess, err := c.Login(ctx, email, password, "+"+country)
		if err != nil {
			m.log("warn", v.Name+" sign-in: "+err.Error())
			return nil, err
		}
		s.Email, s.Country, s.EWeLink, s.SignedIn = email, country, &sess, time.Now()
		if err := m.saveVendor(id, s); err != nil {
			return nil, err
		}
		m.log("ok", "signed in to eWeLink as "+email+" (region "+sess.Region+")")
		return m.ewelinkList(ctx, v, c, true)
	}
	c, err := m.vendorClient(v, s)
	if err != nil {
		return nil, err
	}
	if tz != "" {
		c.TimeZone = tz
	}
	if err := c.Login(ctx, email, password, country); err != nil {
		m.log("warn", v.Name+" sign-in: "+err.Error())
		return nil, err
	}
	sess := c.Session()
	s.Email, s.Country, s.Session, s.SignedIn = email, country, &sess, time.Now()
	if err := m.saveVendor(id, s); err != nil {
		return nil, err
	}
	m.log("ok", "signed in to "+v.Name+" as "+email)
	devs, err := m.vendorList(ctx, v, c)
	if err != nil {
		m.log("warn", v.Name+" device list: "+err.Error())
	}
	return devs, err
}

// VendorDevices lists the devices again with the saved session.
func (m *Manager) VendorDevices(ctx context.Context, id string) ([]FoundDevice, error) {
	v, ok := vendorByID(id)
	if !ok {
		return nil, errors.New("unknown vendor")
	}
	s := m.loadVendor(id)
	if v.Kind == "ewelink" {
		if s.EWeLink == nil {
			return nil, errors.New("sign in to eWeLink first")
		}
		c := &ck.Client{S: *s.EWeLink, Trace: m.trace, Base: ewelinkBase}
		c.OnAuth = func(ns ck.Session) { s.EWeLink = &ns; m.saveVendor(id, s) }
		devs, err := m.ewelinkList(ctx, v, c, false)
		if ck.Expired(err) {
			s.EWeLink = nil
			m.saveVendor(id, s)
			return nil, errors.New("the eWeLink session expired: sign in again")
		}
		return devs, err
	}
	if s.Session == nil {
		return nil, errors.New("sign in to " + v.Name + " first")
	}
	c, err := m.vendorClient(v, s)
	if err != nil {
		return nil, err
	}
	c.Resume(*s.Session)
	devs, err := m.vendorList(ctx, v, c)
	if tuya.SessionExpired(err) {
		s.Session = nil
		m.saveVendor(id, s)
		return nil, errors.New("the " + v.Name + " session expired: sign in again")
	}
	return devs, err
}

// VendorSignOut forgets the saved session.
func (m *Manager) VendorSignOut(id string) error {
	if _, ok := vendorByID(id); !ok {
		return errors.New("unknown vendor")
	}
	s := m.loadVendor(id)
	if s.EWeLink != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		(&ck.Client{S: *s.EWeLink, Trace: m.trace, Base: ewelinkBase}).Logout(ctx)
		cancel()
	}
	s.Session, s.EWeLink = nil, nil
	vcache.mu.Lock()
	delete(vcache.devs, id)
	vcache.mu.Unlock()
	return m.saveVendor(id, s)
}

func (m *Manager) vendorList(ctx context.Context, v vendorDef, c *tuya.Client) ([]FoundDevice, error) {
	homes, err := c.Homes(ctx)
	if err != nil {
		return nil, err
	}
	var out []FoundDevice
	for _, h := range homes {
		devs, err := c.Devices(ctx, h)
		if err != nil {
			return nil, err
		}
		for _, d := range devs {
			out = append(out, FoundDevice{Vendor: "tuya", Name: d.Name, RemoteID: d.ID, ProductID: d.ProductID,
				KeyLen: len(d.LocalKey), Home: h.Name, Online: d.Online, Gateway: d.SubDevice, key: d.LocalKey})
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Home != out[j].Home {
			return out[i].Home < out[j].Home
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	m.markFound(out)
	vcache.mu.Lock()
	vcache.devs[v.ID] = out
	vcache.mu.Unlock()
	return out, nil
}

// ewelinkList lists the eWeLink account's devices. Each device's key carries
// the devicekey (LAN) and the session (cloud). After a new sign-in, devices
// already in the home get the new session right away: eWeLink allows one
// session per app, so the old one stops working.
func (m *Manager) ewelinkList(ctx context.Context, v vendorDef, c *ck.Client, refreshHome bool) ([]FoundDevice, error) {
	devs, err := c.Devices(ctx)
	if err != nil {
		m.log("warn", "eWeLink device list: "+err.Error())
		return nil, err
	}
	sess := c.S
	var out []FoundDevice
	for _, d := range devs {
		on := d.Online
		k := ewd.Key{DeviceKey: d.DeviceKey, Session: &sess}
		if d.APIKey != sess.APIKey {
			k.Owner = d.APIKey
		}
		out = append(out, FoundDevice{Vendor: "ewelink", Name: d.Name, RemoteID: d.ID, ProductID: d.Model,
			Category: fmt.Sprint(d.UIID), KeyLen: len(d.DeviceKey), Home: d.Home, Online: &on, key: k.String()})
	}
	sort.SliceStable(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	m.markFound(out)
	if refreshHome {
		for i := range out {
			if out[i].InHome != "" && out[i].KeyChanged {
				body, _ := json.Marshal(map[string]string{"key": out[i].key})
				if m.homeCall("PATCH", "/devices/"+out[i].InHome, body, nil) == nil {
					out[i].KeyChanged = false
					m.log("ok", out[i].Name+": eWeLink session updated in the home")
				}
			}
		}
	}
	vcache.mu.Lock()
	vcache.devs[v.ID] = out
	vcache.mu.Unlock()
	return out, nil
}

// AddVendorDevice adds a device from the last listing (or updates its key).
func (m *Manager) AddVendorDevice(id, remoteID, name, room, pluginID string) (string, error) {
	vcache.mu.Lock()
	list := vcache.devs[id]
	vcache.mu.Unlock()
	for i := range list {
		if list[i].RemoteID == remoteID {
			if list[i].key == "" {
				return "", errors.New("the cloud didn't give a key for this device")
			}
			return m.addFound(&list[i], name, room, pluginID)
		}
	}
	return "", errors.New("list the devices again: that one isn't in the last listing")
}

func (m *Manager) vendorRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /vendors", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, m.Vendors())
	})
	mux.HandleFunc("POST /vendors/{id}/keys", func(w http.ResponseWriter, r *http.Request) {
		if err := m.ReadVendorKeys(r.Context(), r.PathValue("id")); err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, map[string]bool{"ok": true})
	})
	mux.HandleFunc("POST /vendors/{id}/signin", func(w http.ResponseWriter, r *http.Request) {
		var b struct{ Email, Password, Country, TZ string }
		if err := decode(r, &b); err != nil {
			fail(w, err)
			return
		}
		devs, err := m.VendorSignIn(r.Context(), r.PathValue("id"), b.Email, b.Password, b.Country, b.TZ)
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, devs)
	})
	mux.HandleFunc("GET /vendors/{id}/devices", func(w http.ResponseWriter, r *http.Request) {
		devs, err := m.VendorDevices(r.Context(), r.PathValue("id"))
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, devs)
	})
	mux.HandleFunc("POST /vendors/{id}/signout", func(w http.ResponseWriter, r *http.Request) {
		if err := m.VendorSignOut(r.PathValue("id")); err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, map[string]bool{"ok": true})
	})
	mux.HandleFunc("POST /vendors/{id}/add", func(w http.ResponseWriter, r *http.Request) {
		var b struct {
			RemoteID string `json:"remote_id"`
			Name     string `json:"name"`
			Room     string `json:"room"`
			Plugin   string `json:"plugin"`
		}
		if err := decode(r, &b); err != nil {
			fail(w, err)
			return
		}
		id, err := m.AddVendorDevice(r.PathValue("id"), b.RemoteID, b.Name, b.Room, b.Plugin)
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, map[string]string{"id": id})
	})
}

// trace shows a step in the console (cloud requests made from this PC).
func (m *Manager) trace(t netlog.Trace) {
	if t.Time.IsZero() {
		t.Time = time.Now()
	}
	if m.eng != nil {
		m.eng.Emit("trace", t)
	}
}

// appKeys answers GET /appkeys/{vendor} for the owner's other devices: the
// app profile this PC built from the keys its Lab read.
func (m *Manager) appKeys(id string) (json.RawMessage, error) {
	v, ok := vendorByID(id)
	if !ok || v.Kind == "ewelink" {
		return nil, errors.New("no app keys for " + id)
	}
	s := m.loadVendor(v.ID)
	if s.Profile == nil {
		if m.importKeys(v, &s) != nil {
			return nil, fmt.Errorf("%s doesn't have %s's app keys yet", localName(), v.Name)
		}
		m.saveVendor(v.ID, s)
	}
	b, err := json.Marshal(s.Profile)
	return b, err
}

// keyHubs are the hubs this phone is paired with as the owner's phone, the
// active one first: any of them may have a vendor's app keys.
func (m *Manager) keyHubs() []Remote {
	ds := m.snapshot()
	var out []Remote
	for _, r := range ds.Remotes {
		if r.Member {
			continue
		}
		if r.ID == ds.Active {
			out = append([]Remote{r}, out...)
		} else {
			out = append(out, r)
		}
	}
	return out
}

func (m *Manager) pcRemote() (Remote, bool) {
	hs := m.keyHubs()
	if len(hs) == 0 {
		return Remote{}, false
	}
	return hs[0], true
}

// keysFromPC copies a vendor's app keys from a hub that has them: over the
// local network, or over the message bus (the relays) when the phone is away.
func (m *Manager) keysFromPC(ctx context.Context, v vendorDef) error {
	hubs := m.keyHubs()
	if len(hubs) == 0 {
		return fmt.Errorf("this phone isn't paired with a hub that has %s's app keys: pair it in Hubs", v.Name)
	}
	var p tuya.Profile
	var errs []string
	got := false
	for _, h := range hubs {
		c, cancel := context.WithTimeout(ctx, 6*time.Second)
		err := remoteCall(c, h, "GET", "/appkeys/"+v.ID, nil, &p)
		cancel()
		if err == nil {
			got = true
			m.log("ok", fmt.Sprintf("%s: app keys from %s (local network)", v.Name, h.Name))
			break
		}
		errs = append(errs, h.Name+": "+err.Error())
		m.mu.Lock()
		a, aFor := m.agent, m.agentFor
		m.mu.Unlock()
		if a != nil && aFor == h.ID {
			c, cancel := context.WithTimeout(ctx, 15*time.Second)
			raw, err := a.AppKeys(c, v.ID)
			cancel()
			if err == nil && json.Unmarshal(raw, &p) == nil {
				got = true
				m.log("ok", fmt.Sprintf("%s: app keys from %s (message bus)", v.Name, h.Name))
				break
			}
			if err != nil {
				errs = append(errs, h.Name+" (bus): "+err.Error())
			}
		}
	}
	if !got {
		return fmt.Errorf("couldn't get %s's app keys: %s", v.Name, strings.Join(errs, "; "))
	}
	if p.Package != v.Package {
		return fmt.Errorf("the hub sent keys for another app (%s)", p.Package)
	}
	s := m.loadVendor(v.ID)
	s.Profile = &p
	if err := m.saveVendor(v.ID, s); err != nil {
		return err
	}
	return nil
}
