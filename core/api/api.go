// Package api serves a hub over HTTP: JSON endpoints plus a Server-Sent
// Events stream. The PC app mounts it under /api/home/; korhub serves it at
// /api/ and requires the hub token (Authorization: Bearer, or ?token= for
// EventSource).
package api

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/jose00735/koriot/core/driver/samsungspp"
	"github.com/jose00735/koriot/core/verbose"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jose00735/koriot/core/actlog"
	"github.com/jose00735/koriot/core/bus"
	"github.com/jose00735/koriot/core/hub"
	"github.com/jose00735/koriot/core/model"
	"github.com/jose00735/koriot/core/netlog"
	"github.com/jose00735/koriot/core/people"
	"github.com/jose00735/koriot/core/store"
)

// Server is the HTTP face of a hub.
type Server struct {
	H     *hub.Hub
	Token string // empty: no auth (only when mounted behind another authenticated server)
	// People, when set, lets family phones in with their own tokens and
	// permissions; Guard carries out their commands; Log is the activity log.
	People *people.Store
	Guard  *people.Guard
	Log    *actlog.Log
	// JoinAddr is the address phones use to reach this hub (for invite links).
	JoinAddr func() string
	// Bus is the hub's message bus, when it runs.
	Bus func() *bus.HubBus
	// HubKey is the hub's public key (P-256): phones seal their log captures to it.
	HubKey func() []byte
	// EnsureShare offers the hub to phones on the home network (inviting
	// someone turns it on).
	EnsureShare func() error
	// AppKeys gives the owner's other devices (a phone hub) a vendor app's
	// keys this PC read in its Lab, so they can sign in to that cloud too.
	AppKeys func(vendor string) (json.RawMessage, error)
}

// Handler returns the routes, relative to wherever it is mounted.
func (s *Server) Handler() http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("GET /hub", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, s.H.Info()) })
	s.peopleRoutes(m)
	m.HandleFunc("GET /state", s.state)
	m.HandleFunc("GET /events", s.events)
	m.HandleFunc("POST /command", s.command)
	m.HandleFunc("GET /config", s.getConfig)
	m.HandleFunc("PUT /config", s.putConfig)
	m.HandleFunc("POST /config/replace", s.replaceConfig)
	m.HandleFunc("POST /devices", s.addDevice)
	m.HandleFunc("PATCH /devices/{id}", s.patchDevice)
	m.HandleFunc("DELETE /devices/{id}", s.deleteDevice)
	m.HandleFunc("POST /devices/{id}/refresh", func(w http.ResponseWriter, r *http.Request) {
		if err := s.H.Refresh(r.Context(), r.PathValue("id")); err != nil {
			fail(w, http.StatusConflict, err)
			return
		}
		writeJSON(w, map[string]bool{"ok": true})
	})
	m.HandleFunc("POST /rules", s.addRule)
	m.HandleFunc("DELETE /rules/{id}", s.deleteRule)
	m.HandleFunc("GET /energy/{id}", s.energy)
	m.HandleFunc("GET /energy/{id}/insights", func(w http.ResponseWriter, r *http.Request) {
		if id := r.PathValue("id"); !s.canSee(r, id) || (id == "all" && !whoOf(r).Owner()) {
			fail(w, http.StatusForbidden, errors.New("not shared with you"))
			return
		}
		writeJSON(w, s.H.Insights(r.PathValue("id")))
	})
	m.HandleFunc("GET /plugins", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, s.H.Plugins()) })
	m.HandleFunc("GET /bluetooth/paired", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		ds, err := samsungspp.PairedDevices(ctx)
		if err != nil {
			writeJSON(w, map[string]any{"devices": []any{}, "error": err.Error()})
			return
		}
		writeJSON(w, map[string]any{"devices": BluetoothMatches(ds, s.H.Plugins(), s.H.Config().Devices)})
	})
	m.HandleFunc("POST /discover", func(w http.ResponseWriter, r *http.Request) {
		found, err := s.H.Discover(r.Context())
		if err != nil {
			fail(w, http.StatusInternalServerError, fmt.Errorf("could not listen for devices: %w", err))
			return
		}
		writeJSON(w, found)
	})
	m.HandleFunc("GET /net", func(w http.ResponseWriter, r *http.Request) {
		tr, pk := s.H.Net().Recent()
		writeJSON(w, map[string]any{"traces": tr, "packets": pk, "status": s.H.Net().Status()})
	})
	m.HandleFunc("POST /net/record", func(w http.ResponseWriter, r *http.Request) {
		var b struct {
			On bool `json:"on"`
		}
		if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
			fail(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, s.H.Net().Record(b.On))
	})
	m.HandleFunc("POST /net/clear", func(w http.ResponseWriter, r *http.Request) {
		s.H.Net().Clear()
		writeJSON(w, map[string]bool{"ok": true})
	})
	m.HandleFunc("GET /net/pcap", func(w http.ResponseWriter, r *http.Request) {
		pk := s.H.Net().Packets(r.URL.Query().Get("recorded") != "0")
		w.Header().Set("Content-Type", "application/vnd.tcpdump.pcap")
		w.Header().Set("Content-Disposition", "attachment; filename=\"koriot-"+time.Now().Format("20060102-150405")+".pcap\"")
		netlog.WritePCAP(w, pk)
	})
	m.HandleFunc("GET /appkeys/{vendor}", func(w http.ResponseWriter, r *http.Request) {
		if s.AppKeys == nil {
			fail(w, http.StatusNotFound, errors.New("this hub has no app keys to give (only the PC reads them, in its Lab)"))
			return
		}
		k, err := s.AppKeys(r.PathValue("vendor"))
		if err != nil {
			fail(w, http.StatusNotFound, err)
			return
		}
		verbose.Logf(verbose.Hub, "gave %s's app keys to %s", r.PathValue("vendor"), r.Header.Get("X-KorIoT-Client"))
		w.Header().Set("Content-Type", "application/json")
		w.Write(k)
	})
	m.HandleFunc("POST /alerts/dismiss", func(w http.ResponseWriter, r *http.Request) {
		s.H.DismissAlerts()
		writeJSON(w, map[string]bool{"ok": true})
	})
	return s.auth(m)
}

func (s *Server) auth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if open(r) {
			next.ServeHTTP(w, r)
			return
		}
		if s.Token != "" {
			got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			if got == "" {
				got = r.URL.Query().Get("token")
			}
			if subtle.ConstantTimeCompare([]byte(got), []byte(s.Token)) != 1 {
				// a family member's phone?
				if s.People != nil {
					if who, ok := s.People.ByToken(got); ok {
						name := who.Person.Name
						if who.Phone != nil {
							name += " (" + who.Phone.Name + ")"
						}
						if !memberMay(r) {
							verbose.Warnf(verbose.Hub, "%s asked %s %s: only the owner may", name, r.Method, r.URL.Path)
							fail(w, http.StatusForbidden, errors.New("only the home's owner can do that"))
							return
						}
						rec := &statusRec{ResponseWriter: w, code: 200}
						start := time.Now()
						if r.URL.Path == "/events" {
							verbose.Logf(verbose.Hub, "%s opened the live event stream", name)
						}
						next.ServeHTTP(rec, r.WithContext(withWho(r.Context(), who)))
						if r.URL.Path == "/events" {
							verbose.Logf(verbose.Hub, "%s's live event stream closed", name)
						} else {
							verbose.Logf(verbose.Hub, "%s: %s %s → %d (%d ms)", name, r.Method, r.URL.RequestURI(), rec.code, time.Since(start).Milliseconds())
						}
						return
					}
				}
				verbose.Warnf(verbose.Hub, "%s %s from %s: wrong or old token", r.Method, r.URL.Path, r.RemoteAddr)
				fail(w, http.StatusUnauthorized, errors.New("missing or wrong hub token"))
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// State is everything a dashboard needs in one call.
type State struct {
	Hub     hub.Info       `json:"hub"`
	Version int64          `json:"config_version"`
	Home    store.Home     `json:"home"`
	Remote  store.Remote   `json:"remote"`
	Rooms   []string       `json:"rooms"`
	Devices []model.Device `json:"devices"`
	Rules   []store.Rule   `json:"rules"`
	Alerts  []model.Alert  `json:"alerts"`
	Me      *Me            `json:"me,omitempty"` // set for family phones
}

func (s *Server) state(w http.ResponseWriter, r *http.Request) {
	cfg := s.H.Config()
	alerts := s.H.Alerts()
	if alerts == nil {
		alerts = []model.Alert{}
	}
	writeJSON(w, State{Hub: s.H.Info(), Version: cfg.Version, Home: cfg.Home, Remote: cfg.Remote, Rooms: cfg.SortedRooms(),
		Devices: s.visible(r, s.H.Devices()), Rules: s.rules(r, cfg.Rules), Alerts: alerts, Me: s.me(r)})
}

func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	fl, ok := w.(http.Flusher)
	if !ok {
		fail(w, http.StatusInternalServerError, errors.New("streaming unsupported"))
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	ch, stop := s.H.Subscribe()
	defer stop()
	fmt.Fprint(w, ": koriot\n\n")
	fl.Flush()
	keep := time.NewTicker(20 * time.Second)
	defer keep.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-keep.C:
			fmt.Fprint(w, ": ping\n\n")
			fl.Flush()
		case e, ok := <-ch:
			if !ok {
				return
			}
			if who := whoOf(r); !who.Owner() && s.People != nil {
				// permissions change while the stream is open: check them now
				fresh, ok := s.People.Fresh(who)
				if !ok {
					return // removed, or this phone was signed out
				}
				r = r.WithContext(withWho(r.Context(), fresh))
			}
			if e.DeviceID != "" && !s.canSee(r, e.DeviceID) {
				continue
			}
			if a, ok := e.Data.(people.Approval); ok && !whoOf(r).Owner() {
				// only the answer, and only to the one who asked
				if a.Status == "waiting" || whoOf(r).Person == nil || a.User != whoOf(r).Person.ID {
					continue
				}
			}
			b, _ := json.Marshal(e)
			if a, ok := e.Data.(people.Approval); ok {
				to := "this hub's own screen"
				if w := whoOf(r); w.Person != nil {
					to = w.Person.Name + "'s phone"
				} else if c := r.Header.Get("X-KorIoT-Client"); c != "" {
					to = c
				}
				verbose.Logf(verbose.Hub, "live stream → %s: request %s (%s)", to, a.ID, a.Status)
			}
			if _, err := fmt.Fprintf(w, "data: %s\n\n", b); err != nil {
				verbose.Warnf(verbose.Hub, "a live stream broke while sending %s: %v", e.Type, err)
				return
			}
			fl.Flush()
		}
	}
}

func (s *Server) command(w http.ResponseWriter, r *http.Request) {
	var cmd model.Command
	if err := json.NewDecoder(r.Body).Decode(&cmd); err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	if cmd.Source == "" {
		cmd.Source = "ui"
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	var err error
	if s.Guard != nil {
		err = s.Guard.Command(ctx, whoOf(r), cmd, "hub-lan")
	} else {
		err = s.H.Command(ctx, cmd)
	}
	var pend *people.Pending
	if errors.As(err, &pend) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		json.NewEncoder(w).Encode(map[string]any{"pending": true, "approval": pend.Approval,
			"message": "Waiting for the owner to allow it"})
		return
	}
	if err != nil {
		fail(w, http.StatusConflict, err)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *Server) getConfig(w http.ResponseWriter, r *http.Request) {
	cfg := s.H.Config()
	if r.URL.Query().Get("secrets") != "1" {
		cfg = cfg.Redacted()
	}
	writeJSON(w, cfg)
}

func (s *Server) putConfig(w http.ResponseWriter, r *http.Request) {
	var c store.Config
	if err := json.NewDecoder(r.Body).Decode(&c); err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	s.H.MergeMaskedKeys(&c)
	out, err := s.H.UpdateConfig(c.Version, by(r), func(cur *store.Config) error {
		v := cur.Version
		*cur = c
		cur.Version = v
		return nil
	})
	if err != nil {
		code := http.StatusBadRequest
		if errors.Is(err, store.ErrConflict) {
			code = http.StatusConflict
		}
		fail(w, code, err)
		return
	}
	writeJSON(w, out.Redacted())
}

func (s *Server) replaceConfig(w http.ResponseWriter, r *http.Request) {
	var c store.Config
	if err := json.NewDecoder(r.Body).Decode(&c); err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	out, err := s.H.ReplaceConfig(c, by(r))
	if err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, out.Redacted())
}

func (s *Server) addDevice(w http.ResponseWriter, r *http.Request) {
	var d store.DeviceConfig
	if err := json.NewDecoder(r.Body).Decode(&d); err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	if strings.TrimSpace(d.Name) == "" {
		fail(w, http.StatusBadRequest, errors.New("give the device a name"))
		return
	}
	out, err := s.H.UpdateConfig(0, by(r), func(c *store.Config) error {
		if d.ID == "" {
			d.ID = hub.Slug(d.Name)
			if d.ID == "" {
				d.ID = hub.NewID("dev-")
			}
			for base, n := d.ID, 2; ; n++ {
				if _, taken := c.Device(d.ID); !taken {
					break
				}
				d.ID = base + "-" + strconv.Itoa(n)
			}
		}
		if _, taken := c.Device(d.ID); taken {
			return fmt.Errorf("a device with id %q already exists", d.ID)
		}
		c.Devices = append(c.Devices, d)
		return nil
	})
	if err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, map[string]any{"id": d.ID, "config_version": out.Version})
}

func (s *Server) patchDevice(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var patch map[string]json.RawMessage
	if err := json.NewDecoder(r.Body).Decode(&patch); err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	out, err := s.H.UpdateConfig(0, by(r), func(c *store.Config) error {
		for i := range c.Devices {
			if c.Devices[i].ID != id {
				continue
			}
			cur, _ := json.Marshal(c.Devices[i])
			var m map[string]json.RawMessage
			json.Unmarshal(cur, &m)
			for k, v := range patch {
				if k == "id" {
					continue
				}
				if k == "key" && string(v) == `"••••"` {
					continue
				}
				m[k] = v
			}
			b, _ := json.Marshal(m)
			var d store.DeviceConfig
			if err := json.Unmarshal(b, &d); err != nil {
				return err
			}
			c.Devices[i] = d
			return nil
		}
		return fmt.Errorf("unknown device %q", id)
	})
	if err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, map[string]any{"config_version": out.Version})
}

func (s *Server) deleteDevice(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	out, err := s.H.UpdateConfig(0, by(r), func(c *store.Config) error {
		n := c.Devices[:0]
		for _, d := range c.Devices {
			if d.ID != id {
				n = append(n, d)
			}
		}
		c.Devices = n
		rs := c.Rules[:0]
		for _, x := range c.Rules {
			if x.DeviceID != id {
				rs = append(rs, x)
			}
		}
		c.Rules = rs
		return nil
	})
	if err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, map[string]any{"config_version": out.Version})
}

func (s *Server) addRule(w http.ResponseWriter, r *http.Request) {
	var x store.Rule
	if err := json.NewDecoder(r.Body).Decode(&x); err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	if x.ID == "" {
		x.ID = hub.NewID("rule-")
	}
	out, err := s.H.UpdateConfig(0, by(r), func(c *store.Config) error {
		for i := range c.Rules {
			if c.Rules[i].ID == x.ID {
				c.Rules[i] = x
				return nil
			}
		}
		c.Rules = append(c.Rules, x)
		return nil
	})
	if err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, map[string]any{"id": x.ID, "config_version": out.Version})
}

func (s *Server) deleteRule(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	out, err := s.H.UpdateConfig(0, by(r), func(c *store.Config) error {
		rs := c.Rules[:0]
		for _, x := range c.Rules {
			if x.ID != id {
				rs = append(rs, x)
			}
		}
		c.Rules = rs
		return nil
	})
	if err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, map[string]any{"config_version": out.Version})
}

var spans = map[string]time.Duration{"1h": time.Hour, "24h": 24 * time.Hour, "7d": 7 * 24 * time.Hour, "30d": 30 * 24 * time.Hour}

func (s *Server) energy(w http.ResponseWriter, r *http.Request) {
	if id := r.PathValue("id"); !s.canSee(r, id) || (id == "all" && !whoOf(r).Owner()) {
		fail(w, http.StatusForbidden, errors.New("not shared with you"))
		return
	}
	span, ok := spans[r.URL.Query().Get("range")]
	if !ok {
		span = 24 * time.Hour
	}
	buckets, _ := strconv.Atoi(r.URL.Query().Get("buckets"))
	writeJSON(w, s.H.Energy(r.PathValue("id"), span, buckets))
}

func by(r *http.Request) string {
	if v := r.Header.Get("X-KorIoT-Client"); v != "" {
		return v
	}
	return "api"
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, code int, err error) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
}

// statusRec remembers the answer's status (and keeps live streams flowing).
type statusRec struct {
	http.ResponseWriter
	code int
}

func (r *statusRec) WriteHeader(c int) { r.code = c; r.ResponseWriter.WriteHeader(c) }

func (r *statusRec) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}
