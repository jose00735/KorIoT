package homeapp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/jose00735/koriot/core/verbose"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/jose00735/koriot/core/hub"
	"github.com/jose00735/koriot/core/identity"
	"github.com/jose00735/koriot/core/store"
)

// Setup is what the Setup Assistant decided on the first start.
type Setup struct {
	Done    bool   `json:"done"`
	Lang    string `json:"lang"`    // en, es
	Profile string `json:"profile"` // pc (the PC hub), hub (phone or Pi hub), member (family, tenant, guest)
	Name    string `json:"name"`    // the person using this app
	At      int64  `json:"at,omitempty"`
}

func (m *Manager) setupPath() string { return filepath.Join(m.dir, "setup.json") }

// A phone that joined a home as a family member stays one: it can't be set
// up as a hub, nor paired with a PC as the owner's phone. Only clearing the
// app's data (Android: Settings › Apps › KorIoT › Storage) starts it fresh.
func (m *Manager) lockPath() string { return filepath.Join(m.dir, "member.lock") }

// MemberLocked reports whether this app is a family member's for good.
func (m *Manager) MemberLocked() bool {
	_, err := os.Stat(m.lockPath())
	return err == nil
}

func (m *Manager) lockMember() {
	os.WriteFile(m.lockPath(), []byte("joined as a family member\n"), 0o600)
}

var errMemberLocked = errors.New("this phone joined a home as a family member: it can only join homes with an invite")

// SetupState reads setup.json. Existing installs without one report what
// they already have, so the assistant can start from it.
func (m *Manager) SetupState() map[string]any {
	var s Setup
	if data, err := os.ReadFile(m.setupPath()); err == nil {
		json.Unmarshal(data, &s)
	}
	ds := m.snapshot()
	cfg := m.Local.Config()
	member, home := false, cfg.Home.Name
	for _, r := range ds.Remotes {
		if r.ID == ds.Active && r.Member {
			member = true
			if r.Home != "" {
				home = r.Home
			}
		}
	}
	return map[string]any{"setup": s, "home": home, "devices": len(cfg.Devices), "remotes": len(ds.Remotes),
		"member": member, "member_locked": m.MemberLocked(), "os": runtime.GOOS}
}

func (m *Manager) saveSetup(s Setup) error {
	s.Done, s.At = true, time.Now().Unix()
	if s.Lang != "es" {
		s.Lang = "en"
	}
	data, _ := json.MarshalIndent(s, "", "  ")
	return os.WriteFile(m.setupPath(), data, 0o600)
}

// snapshot is the desk state with its remotes (tokens included: internal use only).
func (m *Manager) snapshot() deskState {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.st
	s.Remotes = append([]Remote(nil), m.st.Remotes...)
	return s
}

// activeMember is the remote this app works through as a family member.
func (m *Manager) activeMember() (Remote, bool) {
	ds := m.snapshot()
	for _, r := range ds.Remotes {
		if r.ID == ds.Active && r.Member {
			return r, true
		}
	}
	return Remote{}, false
}

// LogFile is a sealed log capture: only the hub it was sealed to opens it.
type LogFile struct {
	Kind   string          `json:"koriot"` // "log/1"
	Hub    string          `json:"hub"`
	Person string          `json:"person,omitempty"`
	Time   int64           `json:"time"`
	Sealed identity.Sealed `json:"sealed"`
}

var safeName = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

func (m *Manager) setupRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /setup", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, m.SetupState()) })
	mux.HandleFunc("PUT /setup", func(w http.ResponseWriter, r *http.Request) {
		var s Setup
		if err := decode(r, &s); err != nil {
			fail(w, err)
			return
		}
		if s.Profile == "" {
			s.Profile = "pc"
		}
		if s.Profile != "member" && m.MemberLocked() {
			fail(w, errMemberLocked)
			return
		}
		// the home's name, when this app runs the home
		if hn := strings.TrimSpace(r.URL.Query().Get("home")); hn != "" && s.Profile != "member" {
			if _, err := m.Local.UpdateConfig(0, "setup", func(c *store.Config) error { c.Home.Name = hn; return nil }); err != nil {
				fail(w, err)
				return
			}
		}
		if err := m.saveSetup(s); err != nil {
			fail(w, err)
			return
		}
		if s.Profile == "member" {
			m.lockMember()
		}
		writeJSON(w, m.SetupState())
	})

	// diag: what the app knows about itself (no tokens), for log captures
	mux.HandleFunc("GET /diag", func(w http.ResponseWriter, r *http.Request) {
		ds := m.snapshot()
		type rem struct {
			ID, Name, Addr, Role string
			Member, Online       bool
		}
		var rs []rem
		for _, x := range ds.Remotes {
			m.mu.Lock()
			seen := m.alive[x.ID]
			m.mu.Unlock()
			rs = append(rs, rem{x.ID, x.Name, x.Addr, x.Role, x.Member, time.Since(seen) < 90*time.Second})
		}
		m.ringMu.Lock()
		ring := append([]string(nil), m.ring...)
		m.ringMu.Unlock()
		writeJSON(w, map[string]any{"version": hub.Version, "os": runtime.GOOS, "arch": runtime.GOARCH, "shell": os.Getenv("KORIOT_SHELL"),
			"active": ds.Active, "remotes": rs, "log": ring, "time": time.Now().Unix()})
	})

	mux.HandleFunc("GET /hosting", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, m.HostingState()) })

	// seal a log capture to the hub this phone works through
	mux.HandleFunc("POST /logs/seal", func(w http.ResponseWriter, r *http.Request) {
		var b struct{ Data string }
		if err := decode(r, &b); err != nil {
			fail(w, err)
			return
		}
		rem, ok := m.activeMember()
		if !ok {
			ds := m.snapshot()
			for _, x := range ds.Remotes {
				if x.ID == ds.Active {
					rem, ok = x, true
				}
			}
		}
		if !ok || len(rem.HubKey) == 0 {
			fail(w, errors.New("this app isn't joined to a home whose hub can read logs: join with a new invite first"))
			return
		}
		payload := []byte(b.Data)
		var obj map[string]any
		if json.Unmarshal(payload, &obj) == nil && obj != nil {
			vs := map[string]string{}
			for _, st := range verbose.Streams {
				vs[st] = verbose.Text(verbose.Since(st, 0))
			}
			obj["verbose"] = vs
			payload, _ = json.Marshal(obj)
		}
		sealed, err := identity.Seal(rem.HubKey, payload)
		if err != nil {
			fail(w, err)
			return
		}
		now := time.Now()
		f := LogFile{Kind: "log/1", Hub: rem.ID, Person: rem.Person, Time: now.Unix(), Sealed: sealed}
		data, _ := json.Marshal(f)
		writeJSON(w, map[string]any{"name": "koriot-log-" + now.Format("2006-01-02-1504") + ".korlog", "b64": base64.StdEncoding.EncodeToString(data)})
	})

	// open a log capture sealed to this hub (the owner, on the PC)
	mux.HandleFunc("POST /logs/open", func(w http.ResponseWriter, r *http.Request) {
		var b struct{ Name, B64 string }
		if err := decode(r, &b); err != nil {
			fail(w, err)
			return
		}
		raw, err := base64.StdEncoding.DecodeString(b.B64)
		if err != nil {
			fail(w, fmt.Errorf("that file isn't a KorIoT log: %w", err))
			return
		}
		var f LogFile
		if err := json.Unmarshal(raw, &f); err != nil || (f.Kind != "log/1" && f.Kind != "verbose/1") {
			fail(w, errors.New("that file isn't a KorIoT log capture (.korlog)"))
			return
		}
		if m.hubKey == nil {
			fail(w, errors.New("this hub has no key"))
			return
		}
		priv, err := m.hubKey.ECDH()
		if err != nil {
			fail(w, err)
			return
		}
		plain, err := identity.Unseal(priv, f.Sealed)
		if err != nil {
			fail(w, fmt.Errorf("this hub can't open it: it was sealed for hub %s", f.Hub))
			return
		}
		dir := filepath.Join(m.dir, "member-logs")
		os.MkdirAll(dir, 0o700)
		name := safeName.ReplaceAllString(strings.TrimSuffix(filepath.Base(b.Name), ".korlog"), "_")
		if name == "" {
			name = "log-" + time.Now().Format("2006-01-02-1504")
		}
		if f.Kind == "verbose/1" { // a family phone's verbose streams: the zip of three files
			path := filepath.Join(dir, name+".zip")
			os.WriteFile(path, plain, 0o600)
			writeJSON(w, map[string]any{"person": f.Person, "time": f.Time, "saved": path, "zip": base64.StdEncoding.EncodeToString(plain),
				"zip_name": name + ".zip"})
			return
		}
		path := filepath.Join(dir, name+".json")
		os.WriteFile(path, plain, 0o600)
		writeJSON(w, map[string]any{"person": f.Person, "time": f.Time, "saved": path, "data": json.RawMessage(validJSON(plain))})
	})

	// a family member's scan: this phone's own network, nothing gets added
	mux.HandleFunc("POST /scan", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		found, err := m.Local.Discover(ctx)
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, found)
	})

	// a family member leaves the home: back to this app's own (empty) hub
	mux.HandleFunc("POST /leave", func(w http.ResponseWriter, r *http.Request) {
		rem, ok := m.activeMember()
		if !ok {
			fail(w, errors.New("this app isn't joined to someone else's home"))
			return
		}
		if err := m.Activate("local"); err != nil {
			fail(w, err)
			return
		}
		if err := m.Forget(rem.ID); err != nil {
			fail(w, err)
			return
		}
		os.Remove(m.setupPath()) // the Setup Assistant runs again
		writeJSON(w, map[string]bool{"ok": true})
	})
}

func validJSON(b []byte) []byte {
	if json.Valid(b) {
		return b
	}
	q, _ := json.Marshal(string(b))
	return q
}
