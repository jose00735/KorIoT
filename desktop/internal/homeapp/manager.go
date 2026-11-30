// Package homeapp is the Home section of the PC app: it runs a local hub
// ("This PC"), pairs with hubs elsewhere (the Raspberry Pi), sends the
// dashboard to whichever hub controls the home, and mirrors that hub's
// config so this PC can take over if it goes down.
package homeapp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/jose00735/koriot/core/actlog"
	"github.com/jose00735/koriot/core/bus"
	"github.com/jose00735/koriot/core/identity"
	"github.com/jose00735/koriot/core/people"
	"github.com/jose00735/koriot/core/verbose"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/jose00735/koriot/core/api"
	"github.com/jose00735/koriot/core/hub"
	"github.com/jose00735/koriot/core/plugin"
	"github.com/jose00735/koriot/core/store"
	"github.com/jose00735/koriot/core/wifinet"
	"github.com/jose00735/koriot/desktop/internal/labapp"
	"github.com/jose00735/koriot/plugins"
)

// Remote is a paired hub on another machine.
type Remote struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Addr  string `json:"addr"`           // host:port of its API
	Token string `json:"token"`          // hub secret from the pairing link
	Host  string `json:"host,omitempty"` // SSH host, when this PC deployed it
	User  string `json:"user,omitempty"`
	// Member: joined as a family member (their own token and permissions):
	// works through that hub, never keeps a copy nor takes over.
	Member bool   `json:"member,omitempty"`
	Person string `json:"person,omitempty"`
	Role   string `json:"role,omitempty"`
	// HubKey is that hub's public key: log captures are sealed to it.
	HubKey identity.B64 `json:"hub_key,omitempty"`
	Home   string       `json:"home,omitempty"` // the home's name, for members
	// PhoneID is this phone's id in that home (members): it hosts devices under it.
	PhoneID string `json:"phone_id,omitempty"`
}

type deskState struct {
	LocalID string            `json:"local_id"`
	Active  string            `json:"active"` // "local" or a remote id
	Remotes []Remote          `json:"remotes"`
	PiHost  string            `json:"pi_host"`
	PiUser  string            `json:"pi_user"`
	PiArch  string            `json:"pi_arch,omitempty"`
	PiDone  map[string]string `json:"pi_done,omitempty"`        // deploy step -> detail
	Mirror  int64             `json:"mirror_version,omitempty"` // remote config version last mirrored
	// this hub offered on the home network (the PC as main hub for the phones)
	ShareOn    bool   `json:"share_on,omitempty"`
	ShareToken string `json:"share_token,omitempty"`
}

// Manager owns the local hub and the list of remote hubs.
type Manager struct {
	dir   string
	eng   *labapp.Engine
	Local *hub.Hub
	local http.Handler

	mu    sync.Mutex
	st    deskState
	stop  chan struct{}
	alive map[string]time.Time // remote id -> last successful contact

	shareSrv *http.Server // this hub on the home network
	people   *people.Store
	guard    *people.Guard
	alog     *actlog.Log
	bus      *bus.HubBus
	hubDir   string
	standIn  bool      // leading while the main hub is away
	upSince  time.Time // main hub answering continuously since
	started  time.Time

	hubKey   *identity.SoftKey // this hub's own key (log captures are sealed to it)
	hostMu   sync.Mutex        // one hostStep at a time
	agent    *bus.Agent        // this phone reaching devices for the active hub
	agentFor string
	hostAt   time.Time   // when the running agent last checked its hosting with the hub
	hostHave []byte      // what it got then (relays, port, key)
	direct   directState // devices this phone may control itself (family phones)
	ringMu   sync.Mutex
	ring     []string // recent log lines, for log captures
}

// New starts the local hub with data in dir.
func New(dir string, eng *labapp.Engine) (*Manager, error) {
	m := &Manager{dir: dir, eng: eng, stop: make(chan struct{}), alive: map[string]time.Time{}, started: time.Now()}
	m.load()
	m.loadVerbose()
	if m.st.LocalID == "" {
		h, _ := os.Hostname()
		m.st.LocalID = "pc-" + hub.Slug(h)
		if m.st.LocalID == "pc-" {
			m.st.LocalID = hub.NewID("pc-")
		}
	}
	if m.st.Active == "" {
		m.st.Active = "local"
	}
	if m.st.PiUser == "" {
		m.st.PiUser = "koriot"
	}
	if m.st.PiHost == "" {
		m.st.PiHost = "koriot-hub.local"
	}
	m.save()
	ms, errs := plugin.LoadFS(plugins.FS, "built-in")
	extra, _ := plugin.LoadDir(filepath.Join(dir, "plugins"))
	for k, v := range extra {
		ms[k] = v
	}
	for _, e := range errs {
		m.log("warn", "plugin: "+e.Error())
	}
	role := "leader"
	if m.st.Active != "local" {
		role = "standby"
	}
	m.hubDir = dir
	h, err := hub.New(hub.Options{DataDir: dir, Plugins: ms, ID: m.st.LocalID, Name: localName(), Role: role, WiFi: wifinet.Current,
		Logf: func(f string, a ...any) { m.log("info", fmt.Sprintf(f, a...)) }})
	if err != nil {
		return nil, err
	}
	h.Start()
	m.Local = h
	if k, err := identity.LoadOrCreate(filepath.Join(dir, "hub-key.json")); err == nil {
		m.hubKey = k
	} else {
		m.log("warn", "hub key: "+err.Error())
	}
	m.people, _ = people.Open(dir)
	if m.people == nil {
		m.people, _ = people.Open(m.dir)
	}
	m.alog, err = actlog.Open(filepath.Join(dir, "activity.jsonl"))
	if err != nil {
		m.log("warn", "activity log: "+err.Error())
	}
	m.guard = &people.Guard{H: h, People: m.people, Log: m.alog}
	go m.guard.Watch(m.stop)
	m.local = m.apiServer("").Handler()
	go m.watch()
	go m.failover()
	if os.Getenv("KORIOT_SHELL") == "phone" {
		go m.hostLoop()
	}
	if m.st.ShareOn {
		if _, err := m.Share(true); err != nil {
			m.log("warn", err.Error())
		}
	}
	return m, nil
}

func (m *Manager) log(level, msg string) {
	m.ringMu.Lock() // own lock: log is called with m.mu held
	m.ring = append(m.ring, time.Now().Format("15:04:05")+" "+level+" "+msg)
	if len(m.ring) > 400 {
		m.ring = m.ring[len(m.ring)-300:]
	}
	m.ringMu.Unlock()
	switch level {
	case "warn":
		verbose.Warnf(verbose.Process, "%s", msg)
	case "error", "err":
		verbose.Errorf(verbose.Process, "%s", msg)
	default:
		verbose.Logf(verbose.Process, "%s", msg)
	}
	if m.eng != nil {
		m.eng.Log("hub", level, msg)
	}
}

func (m *Manager) path() string { return filepath.Join(m.dir, "desktop.json") }

func (m *Manager) load() {
	data, err := os.ReadFile(m.path())
	if err == nil {
		json.Unmarshal(data, &m.st)
	}
	if m.st.PiDone == nil {
		m.st.PiDone = map[string]string{}
	}
}

// save must be called with m.mu held (or before concurrency starts).
func (m *Manager) save() {
	os.MkdirAll(m.dir, 0o700)
	data, _ := json.MarshalIndent(m.st, "", "  ")
	tmp := m.path() + ".tmp"
	if os.WriteFile(tmp, data, 0o600) == nil {
		os.Rename(tmp, m.path())
	}
}

// Stop closes the local hub.
func (m *Manager) Stop() {
	close(m.stop)
	m.mu.Lock()
	if m.shareSrv != nil {
		m.shareSrv.Close()
	}
	if m.bus != nil {
		m.bus.Stop()
	}
	ag := m.agent
	m.agent = nil
	m.mu.Unlock()
	if ag != nil {
		ag.Stop()
	}
	m.Local.Stop()
}

func (m *Manager) active() (Remote, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range m.st.Remotes {
		if r.ID == m.st.Active {
			return r, true
		}
	}
	return Remote{}, false
}

// Handler serves the active hub's API (mount under /api/home/).
func (m *Manager) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rem, ok := m.active()
		if !ok || m.StandingIn() {
			m.local.ServeHTTP(w, r)
			return
		}
		if m.directCommand(w, r, rem) {
			return
		}
		m.proxyLogged(rem, w, r)
	})
}

// proxyLogged passes a request to the hub and writes it to the verbose Hub
// stream: what was asked, the answer, how long it took; for the live event
// stream, each event that isn't a plain device update.
func (m *Manager) proxyLogged(rem Remote, w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	rec := &linkRec{ResponseWriter: w, code: 200, events: r.URL.Path == "/events", hub: rem.Name}
	if rec.events {
		verbose.Logf(verbose.Hub, "live event stream to %s (%s) opening", rem.Name, rem.Addr)
	}
	m.proxy(rem).ServeHTTP(rec, r)
	ms := time.Since(start).Milliseconds()
	switch {
	case rec.events:
		verbose.Warnf(verbose.Hub, "live event stream to %s closed after %d s", rem.Name, ms/1000)
	case rec.code >= 400:
		verbose.Warnf(verbose.Hub, "%s %s → %s: %d (%d ms) %s", r.Method, r.URL.RequestURI(), rem.Name, rec.code, ms, strings.TrimSpace(string(rec.head)))
	case r.Method != http.MethodGet:
		verbose.Logf(verbose.Hub, "%s %s → %s: %d (%d ms) %s", r.Method, r.URL.RequestURI(), rem.Name, rec.code, ms, strings.TrimSpace(string(rec.head)))
	default:
		verbose.Logf(verbose.Hub, "%s %s → %s: %d (%d ms)", r.Method, r.URL.RequestURI(), rem.Name, rec.code, ms)
	}
}

// linkRec keeps an answer's status and its first bytes (or, on the live
// stream, notes the events that pass).
type linkRec struct {
	http.ResponseWriter
	code   int
	head   []byte
	events bool
	hub    string
}

func (l *linkRec) WriteHeader(c int) { l.code = c; l.ResponseWriter.WriteHeader(c) }

func (l *linkRec) Write(b []byte) (int, error) {
	if l.events {
		for _, line := range strings.Split(string(b), "\n") {
			if !strings.HasPrefix(line, "data: ") {
				continue
			}
			var e struct {
				Type     string `json:"type"`
				DeviceID string `json:"device_id"`
				Data     struct {
					ID     string `json:"id"`
					Status string `json:"status"`
				} `json:"data"`
			}
			if json.Unmarshal([]byte(line[6:]), &e) == nil && e.Type != "device.state" && e.Type != "ping" {
				verbose.Logf(verbose.Hub, "event from %s: %s %s %s %s", l.hub, e.Type, e.DeviceID, e.Data.ID, e.Data.Status)
			}
		}
	} else if len(l.head) < 300 {
		n := 300 - len(l.head)
		if n > len(b) {
			n = len(b)
		}
		l.head = append(l.head, b[:n]...)
	}
	return l.ResponseWriter.Write(b)
}

func (l *linkRec) Flush() {
	if f, ok := l.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (m *Manager) proxy(rem Remote) http.Handler {
	target := &url.URL{Scheme: "http", Host: rem.Addr}
	return &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			pr.Out.URL.Path = "/api" + pr.In.URL.Path
			pr.Out.URL.RawPath = ""
			pr.Out.Header.Del("Cookie")
			pr.Out.Header.Set("Authorization", "Bearer "+rem.Token)
			pr.Out.Header.Set("X-KorIoT-Client", "pc:"+m.st.LocalID)
		},
		FlushInterval: -1,
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadGateway)
			json.NewEncoder(w).Encode(map[string]string{"error": fmt.Sprintf("%s (%s) is not answering: %v", rem.Name, rem.Addr, err), "hub_offline": rem.ID})
		},
	}
}

// remoteCall calls a remote hub's API.
func remoteCall(ctx context.Context, rem Remote, method, path string, body io.Reader, out any) error {
	req, err := http.NewRequestWithContext(ctx, method, "http://"+rem.Addr+"/api"+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+rem.Token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	start := time.Now()
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		verbose.Warnf(verbose.Hub, "%s %s → %s: %v", method, path, rem.Name, err)
		return err
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	verbose.Logf(verbose.Hub, "%s %s → %s: %d (%d ms)", method, path, rem.Name, res.StatusCode, time.Since(start).Milliseconds())
	if res.StatusCode >= 300 {
		var e struct{ Error string }
		json.Unmarshal(data, &e)
		if e.Error == "" {
			e.Error = res.Status
		}
		return errors.New(e.Error)
	}
	if out != nil {
		return json.Unmarshal(data, out)
	}
	return nil
}

// watch pings remotes and mirrors the active remote's config into the local hub.
func (m *Manager) watch() {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	m.mirror()
	for {
		select {
		case <-m.stop:
			return
		case <-t.C:
			m.mirror()
		}
	}
}

func (m *Manager) mirror() {
	rem, ok := m.active()
	if !ok || rem.Member {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var cfg store.Config
	if err := remoteCall(ctx, rem, "GET", "/config?secrets=1", nil, &cfg); err != nil {
		return
	}
	m.mu.Lock()
	m.alive[rem.ID] = time.Now()
	same := cfg.Version == m.st.Mirror
	m.mu.Unlock()
	if same {
		return
	}
	if _, err := m.Local.ReplaceConfig(cfg, "mirror:"+rem.ID); err != nil {
		m.log("warn", "could not keep a copy of "+rem.Name+"'s configuration: "+err.Error())
		return
	}
	m.mu.Lock()
	m.st.Mirror = cfg.Version
	m.save()
	m.mu.Unlock()
	m.log("info", fmt.Sprintf("kept a copy of %s's configuration (version %d)", rem.Name, cfg.Version))
}

// HubView is one hub in the Hubs list.
type HubView struct {
	ID      string    `json:"id"`
	Name    string    `json:"name"`
	Addr    string    `json:"addr,omitempty"`
	Local   bool      `json:"local"`
	Active  bool      `json:"active"`
	Online  bool      `json:"online"`
	Info    *hub.Info `json:"info,omitempty"`
	Error   string    `json:"error,omitempty"`
	Host    string    `json:"host,omitempty"`
	Devices int       `json:"devices"`
	Version int64     `json:"config_version"`
	// the main hub is away and this device runs the home meanwhile
	StandingIn bool `json:"standing_in,omitempty"`
}

// Hubs lists this PC and the paired hubs, checking each remote.
func (m *Manager) Hubs(ctx context.Context) []HubView {
	m.mu.Lock()
	active := m.st.Active
	remotes := append([]Remote{}, m.st.Remotes...)
	m.mu.Unlock()
	li := m.Local.Info()
	cfg := m.Local.Config()
	out := []HubView{{ID: "local", Name: localName(), Local: true, Active: active == "local", Online: true, Info: &li, Devices: len(cfg.Devices), Version: cfg.Version, StandingIn: m.StandingIn()}}
	var wg sync.WaitGroup
	views := make([]HubView, len(remotes))
	for i, r := range remotes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			v := HubView{ID: r.ID, Name: r.Name, Addr: r.Addr, Active: active == r.ID, Host: r.Host}
			c, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
			defer cancel()
			var info hub.Info
			if err := remoteCall(c, r, "GET", "/hub", nil, &info); err != nil {
				v.Error = err.Error()
			} else {
				v.Online, v.Info = true, &info
				var st struct {
					Version int64 `json:"config_version"`
					Devices []any `json:"devices"`
				}
				if remoteCall(c, r, "GET", "/state", nil, &st) == nil {
					v.Devices, v.Version = len(st.Devices), st.Version
				}
				m.mu.Lock()
				m.alive[r.ID] = time.Now()
				m.mu.Unlock()
			}
			views[i] = v
		}()
	}
	wg.Wait()
	return append(out, views...)
}

// ParsePairLink reads koriot://pair?hub=…&name=…&addr=…&secret=….
func ParsePairLink(link string) (Remote, error) {
	link = strings.TrimSpace(link)
	u, err := url.Parse(link)
	if err != nil || u.Scheme != "koriot" || u.Host != "pair" {
		return Remote{}, errors.New("that is not a KorIoT pairing link (it starts with koriot://pair?)")
	}
	q := u.Query()
	r := Remote{ID: q.Get("hub"), Name: q.Get("name"), Addr: q.Get("addr"), Token: q.Get("secret")}
	if r.ID == "" || r.Addr == "" || len(r.Token) < 16 {
		return Remote{}, errors.New("the pairing link is incomplete")
	}
	if _, _, err := net.SplitHostPort(r.Addr); err != nil {
		return Remote{}, fmt.Errorf("bad hub address %q", r.Addr)
	}
	if r.Name == "" {
		r.Name = r.ID
	}
	return r, nil
}

// Pair checks a remote hub answers and remembers it.
func (m *Manager) Pair(ctx context.Context, r Remote) (Remote, error) {
	c, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	var info hub.Info
	if err := remoteCall(c, r, "GET", "/hub", nil, &info); err != nil {
		return r, fmt.Errorf("could not reach the hub at %s: %w", r.Addr, err)
	}
	if info.ID != r.ID {
		return r, fmt.Errorf("the hub at %s is %s, not %s", r.Addr, info.ID, r.ID)
	}
	if info.Name != "" {
		r.Name = info.Name
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, x := range m.st.Remotes {
		if x.ID == r.ID {
			if r.Host == "" {
				r.Host, r.User = x.Host, x.User
			}
			m.st.Remotes[i] = r
			m.save()
			return r, nil
		}
	}
	m.st.Remotes = append(m.st.Remotes, r)
	m.save()
	m.log("ok", fmt.Sprintf("paired with %s (%s)", r.Name, r.Addr))
	return r, nil
}

// Forget removes a paired hub.
func (m *Manager) Forget(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.st.Active == id {
		return errors.New("make another hub the active one first")
	}
	out := m.st.Remotes[:0]
	for _, r := range m.st.Remotes {
		if r.ID != id {
			out = append(out, r)
		}
	}
	m.st.Remotes = out
	m.save()
	return nil
}

// Activate chooses which hub controls the home. Only one hub should talk to
// the devices, so this PC's hub goes on standby while a remote one leads.
func (m *Manager) Activate(id string) error {
	m.mu.Lock()
	if id != "local" {
		found := false
		for _, r := range m.st.Remotes {
			if r.ID == id {
				found = true
			}
		}
		if !found {
			m.mu.Unlock()
			return errors.New("unknown hub")
		}
	}
	m.st.Active = id
	m.st.Mirror = 0
	m.standIn = false
	m.save()
	m.mu.Unlock()
	if os.Getenv("KORIOT_SHELL") == "phone" { // start (or stop) reaching devices for that hub now
		go m.hostStep()
	}
	if id == "local" {
		m.Local.SetRole("leader")
		m.log("ok", "this PC now controls the home")
	} else {
		m.Local.SetRole("standby")
		r, _ := m.active()
		m.log("ok", r.Name+" now controls the home; this PC keeps a copy of its configuration")
		go m.mirror()
	}
	return nil
}

// Push sends this PC's configuration (with device keys) to a remote hub.
func (m *Manager) Push(ctx context.Context, id string) (int64, error) {
	var rem Remote
	m.mu.Lock()
	for _, r := range m.st.Remotes {
		if r.ID == id {
			rem = r
		}
	}
	m.mu.Unlock()
	if rem.ID == "" {
		return 0, errors.New("unknown hub")
	}
	body, _ := json.Marshal(m.Local.Config())
	var out store.Config
	if err := remoteCall(ctx, rem, "POST", "/config/replace", strings.NewReader(string(body)), &out); err != nil {
		return 0, err
	}
	m.log("ok", fmt.Sprintf("sent this PC's home (%d devices) to %s", len(out.Devices), rem.Name))
	return out.Version, nil
}

// DeskState returns the desktop-side settings.
func (m *Manager) DeskState() deskState {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.st
	s.Remotes = nil
	return s
}

// SetPi stores the Raspberry Pi's SSH address.
func (m *Manager) SetPi(host, user string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	host, user = strings.TrimSpace(host), strings.TrimSpace(user)
	if host != m.st.PiHost || user != m.st.PiUser {
		m.st.PiDone = map[string]string{}
	}
	m.st.PiHost, m.st.PiUser = host, user
	m.save()
}

// localName is how this device's own hub is called: "This PC", or "This
// phone" inside the Android app.
func localName() string {
	if os.Getenv("KORIOT_SHELL") == "phone" {
		return "This phone"
	}
	return "This PC"
}

// apiServer is this device's hub API with people, the activity log and the bus.
func (m *Manager) apiServer(token string) *api.Server {
	return &api.Server{H: m.Local, Token: token, People: m.people, Guard: m.guard, Log: m.alog, AppKeys: m.appKeys,
		JoinAddr: func() string {
			if v := m.ShareState(); v.On {
				return v.Addr
			}
			return ""
		},
		Bus:         func() *bus.HubBus { m.mu.Lock(); defer m.mu.Unlock(); return m.bus },
		EnsureShare: func() error { _, err := m.Share(true); return err },
		HubKey: func() []byte {
			if m.hubKey == nil {
				return nil
			}
			return m.hubKey.Public()
		}}
}
