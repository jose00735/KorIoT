package homeapp

import (
	"encoding/json"
	"io"
	"net/http"
)

// DeskHandler serves the PC-only endpoints (mount under /api/desk/):
// the hub list, pairing, switching hubs, and the Pi's SSH address.
func (m *Manager) DeskHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /hubs", func(w http.ResponseWriter, r *http.Request) {
		ds := m.DeskState()
		writeJSON(w, map[string]any{"hubs": m.Hubs(r.Context()), "active": ds.Active, "pi": map[string]any{
			"host": ds.PiHost, "user": ds.PiUser, "arch": ds.PiArch, "key": m.PublicKey(), "bundled": HasKorhub(), "done": ds.PiDone}})
	})
	mux.HandleFunc("POST /hubs/pair", func(w http.ResponseWriter, r *http.Request) {
		if m.MemberLocked() {
			fail(w, errMemberLocked)
			return
		}
		var b struct{ Link string }
		if err := decode(r, &b); err != nil {
			fail(w, err)
			return
		}
		rem, err := ParsePairLink(b.Link)
		if err == nil {
			rem, err = m.Pair(r.Context(), rem)
		}
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, map[string]string{"id": rem.ID, "name": rem.Name})
	})
	mux.HandleFunc("POST /hubs/join", func(w http.ResponseWriter, r *http.Request) {
		var b struct{ Link, Phone, PeerKey string }
		if err := decode(r, &b); err != nil {
			fail(w, err)
			return
		}
		rem, err := m.Join(r.Context(), b.Link, b.Phone, b.PeerKey)
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, map[string]any{"id": rem.ID, "name": rem.Name, "home": rem.Home, "role": rem.Role})
	})
	mux.HandleFunc("GET /hubs/share", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, m.ShareState())
	})
	mux.HandleFunc("POST /hubs/share", func(w http.ResponseWriter, r *http.Request) {
		if m.MemberLocked() {
			fail(w, errMemberLocked)
			return
		}
		var b struct{ On bool }
		if err := decode(r, &b); err != nil {
			fail(w, err)
			return
		}
		v, err := m.Share(b.On)
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, v)
	})
	mux.HandleFunc("POST /hubs/activate", func(w http.ResponseWriter, r *http.Request) {
		var b struct{ ID string }
		if err := decode(r, &b); err != nil {
			fail(w, err)
			return
		}
		if m.MemberLocked() { // a family member's phone switches between homes it joined, never to running one
			ok := false
			for _, x := range m.snapshot().Remotes {
				ok = ok || (x.ID == b.ID && x.Member)
			}
			if !ok {
				fail(w, errMemberLocked)
				return
			}
		}
		if err := m.Activate(b.ID); err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, map[string]bool{"ok": true})
	})
	mux.HandleFunc("POST /hubs/push", func(w http.ResponseWriter, r *http.Request) {
		if m.MemberLocked() {
			fail(w, errMemberLocked)
			return
		}
		var b struct{ ID string }
		if err := decode(r, &b); err != nil {
			fail(w, err)
			return
		}
		v, err := m.Push(r.Context(), b.ID)
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, map[string]int64{"config_version": v})
	})
	mux.HandleFunc("POST /hubs/forget", func(w http.ResponseWriter, r *http.Request) {
		var b struct{ ID string }
		if err := decode(r, &b); err != nil {
			fail(w, err)
			return
		}
		if err := m.Forget(b.ID); err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, map[string]bool{"ok": true})
	})
	mux.HandleFunc("POST /pi", func(w http.ResponseWriter, r *http.Request) {
		var b struct{ Host, User string }
		if err := decode(r, &b); err != nil {
			fail(w, err)
			return
		}
		m.SetPi(b.Host, b.User)
		if m.eng != nil {
			for _, s := range []string{"pi-card", "pi-connect", "pi-install", "pi-pair"} {
				m.eng.Recheck(s)
			}
		}
		writeJSON(w, map[string]bool{"ok": true})
	})
	mux.HandleFunc("GET /found/{session}", func(w http.ResponseWriter, r *http.Request) {
		found, err := m.Found(r.PathValue("session"))
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, found)
	})
	mux.HandleFunc("POST /found/{session}/add", func(w http.ResponseWriter, r *http.Request) {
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
		id, err := m.AddFound(r.PathValue("session"), b.RemoteID, b.Name, b.Room, b.Plugin)
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, map[string]string{"id": id})
	})
	m.vendorRoutes(mux)
	mux.HandleFunc("POST /net/save-pcap", func(w http.ResponseWriter, r *http.Request) {
		var b struct {
			Recorded bool `json:"recorded"`
		}
		decode(r, &b)
		path, n, err := m.SavePCAP(b.Recorded)
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, map[string]any{"path": path, "bytes": n})
	})
	m.setupRoutes(mux)
	m.verboseRoutes(mux)
	return mux
}

func decode(r *http.Request, v any) error {
	return json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(v)
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, err error) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusBadRequest)
	json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
}
