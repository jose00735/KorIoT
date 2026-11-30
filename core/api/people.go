package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/jose00735/koriot/core/identity"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jose00735/koriot/core/bus"
	"github.com/jose00735/koriot/core/grants"
	"github.com/jose00735/koriot/core/model"
	"github.com/jose00735/koriot/core/people"
	"github.com/jose00735/koriot/core/store"
	"github.com/jose00735/koriot/core/third_party/qrcode"
)

type whoKey struct{}

func withWho(ctx context.Context, w people.Who) context.Context {
	return context.WithValue(ctx, whoKey{}, w)
}

// whoOf is the person behind a request (the owner when none: the hub token).
func whoOf(r *http.Request) people.Who {
	w, _ := r.Context().Value(whoKey{}).(people.Who)
	return w
}

// open paths need no token: a phone joining with an invite.
func open(r *http.Request) bool {
	return strings.HasPrefix(r.URL.Path, "/join")
}

// memberMay lists what family phones may call; everything else is the owner's.
func memberMay(r *http.Request) bool {
	p := r.URL.Path
	switch {
	case r.Method == http.MethodGet && (p == "/hub" || p == "/state" || p == "/events" || p == "/me" || p == "/activity" || p == "/plugins" || p == "/hosting"):
		return true
	case r.Method == http.MethodPost && p == "/command":
		return true
	case r.Method == http.MethodGet && strings.HasPrefix(p, "/energy/"):
		return true
	}
	return false
}

// Me is what a family phone learns about itself.
type Me struct {
	ID        string            `json:"id"`
	Name      string            `json:"name"`
	Role      string            `json:"role"`
	Phone     string            `json:"phone"`
	Remaining map[string]string `json:"remaining,omitempty"` // device -> "1 h 20 min left today"
}

func (s *Server) me(r *http.Request) *Me {
	w := whoOf(r)
	if w.Person == nil {
		return nil
	}
	m := &Me{ID: w.Person.ID, Name: w.Person.Name, Role: w.Person.Role, Remaining: map[string]string{}}
	if w.Phone != nil {
		m.Phone = w.Phone.Name
	}
	if s.Guard != nil {
		for _, d := range s.H.Devices() {
			if s.canSee(r, d.ID) {
				if left := s.Guard.Remaining(w, d.ID); left != "" {
					m.Remaining[d.ID] = left
				}
			}
		}
	}
	return m
}

func (s *Server) canSee(r *http.Request, device string) bool {
	w := whoOf(r)
	if w.Owner() || s.Guard == nil {
		return true
	}
	return s.Guard.Visible(w, device)
}

func (s *Server) visible(r *http.Request, ds []model.Device) []model.Device {
	if whoOf(r).Owner() {
		return ds
	}
	out := []model.Device{}
	for _, d := range ds {
		if s.canSee(r, d.ID) {
			out = append(out, d)
		}
	}
	return out
}

func (s *Server) rules(r *http.Request, rs []store.Rule) []store.Rule {
	if whoOf(r).Owner() {
		return rs
	}
	// members see (read only) the automations of the devices they were given
	out := []store.Rule{}
	for _, x := range rs {
		if s.canSee(r, x.DeviceID) {
			out = append(out, x)
		}
	}
	return out
}

// JoinLink is what the QR code holds.
func (s *Server) joinLink(code string) string {
	addr := ""
	if s.JoinAddr != nil {
		addr = s.JoinAddr()
	}
	info := s.H.Info()
	q := url.Values{"hub": {info.ID}, "name": {info.Name}, "addr": {addr}, "inv": {code}}
	return "koriot://join?" + q.Encode()
}

func (s *Server) peopleRoutes(m *http.ServeMux) {
	m.HandleFunc("GET /me", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, s.me(r)) })
	m.HandleFunc("GET /activity", func(w http.ResponseWriter, r *http.Request) {
		if s.Log == nil {
			writeJSON(w, []any{})
			return
		}
		n, _ := strconv.Atoi(r.URL.Query().Get("n"))
		if n <= 0 || n > 2000 {
			n = 300
		}
		who := whoOf(r)
		out := s.Log.Recent(n)
		if !who.Owner() {
			mine := out[:0]
			for _, e := range out {
				if e.Order != nil && e.Order.User == who.Person.ID {
					mine = append(mine, e)
				}
			}
			out = mine
		}
		writeJSON(w, out)
	})
	m.HandleFunc("GET /bus", func(w http.ResponseWriter, r *http.Request) {
		if s.Bus == nil || s.Bus() == nil {
			writeJSON(w, map[string]any{"running": false})
			return
		}
		writeJSON(w, map[string]any{"running": true, "state": s.Bus().State()})
	})
	// what a phone needs to reach devices for the hub: its host key and the relays
	m.HandleFunc("GET /hosting", func(w http.ResponseWriter, r *http.Request) {
		if s.Bus == nil || s.Bus() == nil {
			fail(w, http.StatusConflict, errors.New("the hub's bus is off: turn on Hubs › Let Phones Connect"))
			return
		}
		who := whoOf(r)
		host := r.URL.Query().Get("host")
		if !who.Owner() {
			if who.Phone == nil {
				fail(w, http.StatusForbidden, errors.New("only a phone can host devices"))
				return
			}
			host = who.Phone.ID
		}
		if host == "" {
			fail(w, http.StatusBadRequest, errors.New("which phone?"))
			return
		}
		if who.Owner() {
			writeJSON(w, s.Bus().HostingFor(host)) // the owner's own phones: the hub's relay login
			return
		}
		// a family phone: its own relay logins, never the hub's
		ctx, cancel := context.WithTimeout(r.Context(), 40*time.Second)
		defer cancel()
		writeJSON(w, s.Bus().HostingForPhone(ctx, host))
	})
	// what the phones near devices report (owner)
	m.HandleFunc("GET /nearby", func(w http.ResponseWriter, r *http.Request) {
		if s.Bus == nil || s.Bus() == nil {
			writeJSON(w, []bus.Nearby{})
			return
		}
		ns := s.Bus().NearbyReports()
		if s.People != nil {
			for i := range ns {
				for _, p := range s.People.List() {
					for _, ph := range p.Phones {
						if ph.ID == ns[i].Host {
							ns[i].Person = p.Name
						}
					}
				}
			}
		}
		writeJSON(w, ns)
	})
	m.HandleFunc("PUT /bus/relays", func(w http.ResponseWriter, r *http.Request) {
		var rs []bus.Relay
		if err := json.NewDecoder(r.Body).Decode(&rs); err != nil {
			fail(w, http.StatusBadRequest, err)
			return
		}
		if s.Bus == nil || s.Bus() == nil {
			fail(w, http.StatusConflict, errors.New("the bus isn't running on this hub: turn on Let Phones Connect first"))
			return
		}
		if err := s.Bus().SetRelays(rs); err != nil {
			fail(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, s.Bus().State())
	})
	if s.People == nil {
		return
	}
	// ---- joining (no token: the invite code is the secret) ----
	m.HandleFunc("GET /join/{code}", func(w http.ResponseWriter, r *http.Request) {
		in, err := s.People.Peek(r.PathValue("code"))
		if err != nil {
			fail(w, http.StatusNotFound, err)
			return
		}
		writeJSON(w, map[string]any{"home": s.H.Config().Home.Name, "hub": s.H.Info().Name, "name": in.Name, "role": in.Role})
	})
	m.HandleFunc("POST /join", func(w http.ResponseWriter, r *http.Request) {
		var b struct {
			Code    string `json:"code"`
			Phone   string `json:"phone"`
			PeerKey string `json:"peer_key"`
		}
		if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
			fail(w, http.StatusBadRequest, err)
			return
		}
		p, ph, err := s.People.Join(b.Code, b.Phone, b.PeerKey)
		if err != nil {
			fail(w, http.StatusForbidden, err)
			return
		}
		s.H.Notify(model.EvPeople) // the owner's People screen shows the new phone
		info := s.H.Info()
		out := map[string]any{"hub": info.ID, "hub_name": info.Name, "home": s.H.Config().Home.Name, "token": ph.Token, "person": p.ID, "name": p.Name, "role": p.Role, "phone": ph.ID}
		if s.HubKey != nil {
			out["hub_key"] = identity.B64(s.HubKey()) // the phone seals its log captures to it
		}
		writeJSON(w, out)
	})
	// ---- the People screen (owner) ----
	m.HandleFunc("GET /people", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, people.Sorted(s.People.List()))
	})
	m.HandleFunc("POST /people/invite", func(w http.ResponseWriter, r *http.Request) {
		var b struct{ Person, Name, Role string }
		if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
			fail(w, http.StatusBadRequest, err)
			return
		}
		// the invited phone joins over the home network: offer the hub there first
		if (s.JoinAddr == nil || s.JoinAddr() == "") && s.EnsureShare != nil {
			if err := s.EnsureShare(); err != nil {
				fail(w, http.StatusConflict, fmt.Errorf("phones can't reach this hub yet: %w", err))
				return
			}
		}
		in, err := s.People.NewInvite(b.Person, b.Name, b.Role)
		if err != nil {
			fail(w, http.StatusBadRequest, err)
			return
		}
		link := s.joinLink(in.Code)
		png, err := qrcode.Encode(link, qrcode.Medium, 360)
		if err != nil {
			fail(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, map[string]any{"code": in.Code, "link": link, "expires": in.Expires,
			"qr": "data:image/png;base64," + base64.StdEncoding.EncodeToString(png), "addr_missing": s.JoinAddr == nil || s.JoinAddr() == ""})
	})
	// orders waiting for the owner (relay mode "ask")
	m.HandleFunc("GET /approvals", func(w http.ResponseWriter, r *http.Request) {
		if s.Guard == nil {
			writeJSON(w, []people.Approval{})
			return
		}
		writeJSON(w, s.Guard.Approvals())
	})
	m.HandleFunc("POST /approvals/{id}", func(w http.ResponseWriter, r *http.Request) {
		var b struct {
			Allow bool `json:"allow"`
		}
		if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
			fail(w, http.StatusBadRequest, err)
			return
		}
		if s.Guard == nil {
			fail(w, http.StatusConflict, errors.New("nothing is waiting"))
			return
		}
		a, err := s.Guard.Decide(r.PathValue("id"), b.Allow)
		if err != nil {
			fail(w, http.StatusConflict, err)
			return
		}
		writeJSON(w, a)
	})
	m.HandleFunc("PUT /people/{id}", func(w http.ResponseWriter, r *http.Request) {
		var b struct {
			Name   *string         `json:"name"`
			Role   *string         `json:"role"`
			Grants *[]grants.Grant `json:"grants"`
		}
		if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
			fail(w, http.StatusBadRequest, err)
			return
		}
		p, err := s.People.Update(r.PathValue("id"), b.Name, b.Role, b.Grants)
		if err != nil {
			fail(w, http.StatusBadRequest, err)
			return
		}
		s.H.Notify(model.EvPeople) // their phones show the new permissions now
		writeJSON(w, p)
	})
	m.HandleFunc("DELETE /people/{id}", func(w http.ResponseWriter, r *http.Request) {
		if err := s.People.Remove(r.PathValue("id")); err != nil {
			fail(w, http.StatusBadRequest, err)
			return
		}
		s.H.Notify(model.EvPeople)
		if s.Bus != nil && s.Bus() != nil {
			s.Bus().Reconcile() // their phones' relay logins are deleted
		}
		writeJSON(w, map[string]bool{"ok": true})
	})
	m.HandleFunc("POST /people/{id}/end-sessions", func(w http.ResponseWriter, r *http.Request) {
		var b struct{ Phone string }
		json.NewDecoder(r.Body).Decode(&b)
		if err := s.People.EndSessions(r.PathValue("id"), b.Phone); err != nil {
			fail(w, http.StatusBadRequest, err)
			return
		}
		s.H.Notify(model.EvPeople)
		if s.Bus != nil && s.Bus() != nil {
			s.Bus().Reconcile() // their phones' relay logins are deleted
		}
		writeJSON(w, map[string]bool{"ok": true})
	})
}
