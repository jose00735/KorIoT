// Package people is who may use the home: the owner, family members,
// tenants and guests, each with their own phones (one token per phone),
// their permissions (core/grants: devices, actions, hours, time limits) and
// the invites that bring new phones in by QR code. Every command from a
// person goes through Guard, which checks the permission, spends the time
// limit, writes the device's own countdown and records the activity log.
package people

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/jose00735/koriot/core/verbose"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jose00735/koriot/core/actlog"
	"github.com/jose00735/koriot/core/grants"
	"github.com/jose00735/koriot/core/hub"
	"github.com/jose00735/koriot/core/model"
)

// Phone is one device of a person.
type Phone struct {
	ID       string `json:"id"`
	Name     string `json:"name"`               // "Ana's Redmi"
	PeerKey  string `json:"peer_key,omitempty"` // base64url P-256 point (core/identity)
	Token    string `json:"token"`
	Joined   int64  `json:"joined"`
	LastSeen int64  `json:"last_seen,omitempty"`
}

// Person is one user of the home.
type Person struct {
	ID     string         `json:"id"`
	Name   string         `json:"name"`
	Role   string         `json:"role"` // owner, member, tenant, guest
	Phones []Phone        `json:"phones"`
	Grants []grants.Grant `json:"grants"`
	Added  int64          `json:"added"`
}

// Invite brings a new phone in (QR code or link). One use, 30 minutes.
type Invite struct {
	Code    string `json:"code"`
	Person  string `json:"person"` // existing person, or "" to create one
	Name    string `json:"name"`
	Role    string `json:"role"`
	Expires int64  `json:"expires"`
}

type file struct {
	People  []Person         `json:"people"`
	Invites []Invite         `json:"invites"`
	Ledger  map[string]int64 `json:"ledger,omitempty"`
	Serial  int64            `json:"serial"`
}

// Store keeps people.json in the hub's data folder.
type Store struct {
	path   string
	mu     sync.Mutex
	f      file
	Ledger *grants.Ledger
}

// Open loads (or starts) the people of a hub.
func Open(dir string) (*Store, error) {
	s := &Store{path: filepath.Join(dir, "people.json"), Ledger: grants.NewLedger()}
	if b, err := os.ReadFile(s.path); err == nil {
		if err := json.Unmarshal(b, &s.f); err != nil {
			return nil, fmt.Errorf("people.json: %w", err)
		}
	}
	s.Ledger.Restore(s.f.Ledger)
	return s, nil
}

func (s *Store) save() error {
	s.f.Ledger = s.Ledger.Snapshot()
	b, _ := json.MarshalIndent(s.f, "", " ")
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

func rnd(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// Who is the person behind a request.
type Who struct {
	Person *Person
	Phone  *Phone
}

// Owner reports whether the request comes from the owner (or the hub's own token).
func (w Who) Owner() bool { return w.Person == nil || w.Person.Role == "owner" }

// Name for logs.
func (w Who) Name() string {
	if w.Person == nil {
		return "owner"
	}
	return w.Person.Name
}

// ByToken finds the person and phone holding a token.
func (s *Store) ByToken(tok string) (Who, bool) {
	if tok == "" {
		return Who{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.f.People {
		p := &s.f.People[i]
		for j := range p.Phones {
			if subtle.ConstantTimeCompare([]byte(p.Phones[j].Token), []byte(tok)) == 1 {
				p.Phones[j].LastSeen = time.Now().Unix()
				cp := *p
				ph := p.Phones[j]
				return Who{Person: &cp, Phone: &ph}, true
			}
		}
	}
	return Who{}, false
}

// Fresh reads a person's current permissions again (a live stream keeps the
// Who it started with). False when they or that phone were removed.
func (s *Store) Fresh(w Who) (Who, bool) {
	if w.Person == nil {
		return w, true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.f.People {
		p := &s.f.People[i]
		if p.ID != w.Person.ID {
			continue
		}
		cp := *p
		if w.Phone == nil {
			return Who{Person: &cp}, true
		}
		for j := range p.Phones {
			if p.Phones[j].ID == w.Phone.ID {
				ph := p.Phones[j]
				return Who{Person: &cp, Phone: &ph}, true
			}
		}
	}
	return Who{}, false
}

// List returns everyone, tokens hidden.
func (s *Store) List() []Person {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Person, len(s.f.People))
	for i, p := range s.f.People {
		p.Phones = append([]Phone{}, p.Phones...)
		for j := range p.Phones {
			p.Phones[j].Token = ""
		}
		if p.Grants == nil {
			p.Grants = []grants.Grant{}
		}
		out[i] = p
	}
	return out
}

var roles = map[string]bool{"owner": true, "member": true, "tenant": true, "guest": true}

// NewInvite makes a one-use invite for a new person (or another phone of an existing one).
func (s *Store) NewInvite(personID, name, role string) (Invite, error) {
	if personID == "" && strings.TrimSpace(name) == "" {
		return Invite{}, errors.New("type the person's name")
	}
	if role == "" {
		role = "member"
	}
	if !roles[role] {
		return Invite{}, fmt.Errorf("unknown role %q", role)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().Unix()
	keep := s.f.Invites[:0]
	for _, in := range s.f.Invites {
		if in.Expires > now {
			keep = append(keep, in)
		}
	}
	in := Invite{Code: rnd(16), Person: personID, Name: strings.TrimSpace(name), Role: role, Expires: now + 30*60}
	s.f.Invites = append(keep, in)
	return in, s.save()
}

// Peek describes an invite without using it (the phone shows "Join … as …?").
func (s *Store) Peek(code string) (Invite, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, in := range s.f.Invites {
		if in.Code == code && in.Expires > time.Now().Unix() {
			return in, nil
		}
	}
	return Invite{}, errors.New("this invite was used already or expired: ask for a new QR code")
}

// Join uses an invite: the phone becomes one of the person's phones and gets its own token.
func (s *Store) Join(code, phoneName, peerKey string) (Person, Phone, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().Unix()
	idx := -1
	for i, in := range s.f.Invites {
		if in.Code == code && in.Expires > now {
			idx = i
		}
	}
	if idx < 0 {
		return Person{}, Phone{}, errors.New("this invite was used already or expired: ask for a new QR code")
	}
	in := s.f.Invites[idx]
	s.f.Invites = append(s.f.Invites[:idx], s.f.Invites[idx+1:]...)
	var p *Person
	for i := range s.f.People {
		if s.f.People[i].ID == in.Person && in.Person != "" {
			p = &s.f.People[i]
		}
	}
	if p == nil {
		s.f.People = append(s.f.People, Person{ID: "u-" + rnd(4), Name: in.Name, Role: in.Role, Added: now, Grants: []grants.Grant{}})
		p = &s.f.People[len(s.f.People)-1]
	}
	if phoneName == "" {
		phoneName = p.Name + "'s phone"
	}
	ph := Phone{ID: "ph-" + rnd(4), Name: phoneName, PeerKey: peerKey, Token: rnd(24), Joined: now}
	p.Phones = append(p.Phones, ph)
	return *p, ph, s.save()
}

// Update changes a person's name, role or permissions (owner only, checked by the caller).
func (s *Store) Update(id string, name, role *string, gs *[]grants.Grant) (Person, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.f.People {
		p := &s.f.People[i]
		if p.ID != id {
			continue
		}
		if name != nil && strings.TrimSpace(*name) != "" {
			p.Name = strings.TrimSpace(*name)
		}
		if role != nil {
			if !roles[*role] {
				return Person{}, fmt.Errorf("unknown role %q", *role)
			}
			p.Role = *role
		}
		if gs != nil {
			out := make([]grants.Grant, 0, len(*gs))
			for _, g := range *gs {
				s.f.Serial++
				g.Type, g.User, g.Serial = "grant", p.ID, s.f.Serial
				if g.ID == "" {
					g.ID = fmt.Sprintf("g-%d", s.f.Serial)
				}
				if len(g.Allow) == 0 {
					g.Allow = []string{"*"}
				}
				out = append(out, g)
			}
			p.Grants = out
		}
		return *p, s.save()
	}
	return Person{}, errors.New("unknown person")
}

// Remove deletes a person (all their phones stop working at once).
func (s *Store) Remove(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, p := range s.f.People {
		if p.ID == id {
			s.f.People = append(s.f.People[:i], s.f.People[i+1:]...)
			return s.save()
		}
	}
	return errors.New("unknown person")
}

// EndSessions gives each of a person's phones a new token: they must join again.
// With phoneID set, only that phone is removed.
func (s *Store) EndSessions(id, phoneID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.f.People {
		p := &s.f.People[i]
		if p.ID != id {
			continue
		}
		keep := p.Phones[:0]
		for _, ph := range p.Phones {
			if phoneID == "" || ph.ID == phoneID {
				continue
			}
			keep = append(keep, ph)
		}
		p.Phones = keep
		return s.save()
	}
	return errors.New("unknown person")
}

// ---- the guard every command goes through ----

// Guard checks and carries out commands from people, and keeps the log.
type Guard struct {
	H      *hub.Hub
	People *Store
	Log    *actlog.Log
	seq    int64
	pend   map[string]*pending // orders waiting for the owner
	mu     sync.Mutex
}

func (g *Guard) device(id string) (model.Device, string) {
	for _, d := range g.H.Devices() {
		if d.ID == id {
			return d, d.Room
		}
	}
	return model.Device{}, ""
}

// Visible reports whether a person may see a device at all.
func (g *Guard) Visible(w Who, deviceID string) bool {
	if w.Owner() {
		return true
	}
	d, room := g.device(deviceID)
	for _, gr := range w.Person.Grants {
		for _, x := range gr.Devices {
			if x == d.ID {
				return true
			}
		}
		for _, r := range gr.Rooms {
			if r != "" && r == room {
				return true
			}
		}
	}
	return false
}

// Remaining tells a person how much time is left on a device ("" when no limit).
func (g *Guard) Remaining(w Who, deviceID string) string {
	if w.Owner() {
		return ""
	}
	d, room := g.device(deviceID)
	dec := grants.Check(w.Person.Grants, grants.Request{User: w.Person.ID, Role: w.Person.Role, Device: d.ID, Room: room,
		Capability: model.CapSwitch, Action: "set", Time: time.Now()}, nil)
	if !dec.OK || dec.Quota == nil {
		return ""
	}
	return grants.Describe(dec.Quota, g.People.Ledger.Remaining(dec.Quota, d.ID, w.Person.ID, time.Now()))
}

func turnsOn(cmd model.Command) bool {
	if cmd.Capability != model.CapSwitch {
		return false
	}
	if cmd.Action == "toggle" {
		return true // decided below from the current state
	}
	on, _ := cmd.Params["on"].(bool)
	return on
}

// Command checks a person's permission and carries the command out.
func (g *Guard) Command(ctx context.Context, w Who, cmd model.Command, route string) error {
	g.mu.Lock()
	g.seq++
	id := fmt.Sprintf("%s/%d", hubID(g.H), g.seq)
	g.mu.Unlock()
	d, room := g.device(cmd.DeviceID)
	user, role := "owner", "owner"
	if w.Person != nil {
		user, role = w.Person.ID, w.Person.Role
	}
	cmd.UserID = user
	order := actlog.Order{Type: "cmd", ID: id, Peer: phoneID(w), User: user, TS: time.Now().Unix(), Device: cmd.DeviceID,
		Capability: cmd.Capability, Action: cmd.Action, Params: cmd.Params, Exec: "hub"}
	if g.Log != nil {
		g.Log.AddOrder(order)
	}
	done := func(err error, countdown int) error {
		res := actlog.Result{Type: "res", ID: id, By: hubID(g.H), Route: route, Result: "ok", TS: time.Now().Unix(), Countdown: countdown}
		if err != nil {
			res.Result = err.Error()
		}
		if g.Log != nil {
			g.Log.AddResult(res)
		}
		return err
	}
	on := turnsOn(cmd)
	if cmd.Action == "toggle" && cmd.Capability == model.CapSwitch {
		on = !d.State.Bool(model.CapSwitch, "on")
	}
	var dec grants.Decision
	if !w.Owner() {
		dec = grants.Check(w.Person.Grants, grants.Request{User: user, Role: role, Device: d.ID, Room: room,
			Capability: cmd.Capability, Action: cmd.Action, Time: time.Now()}, nil)
		if !dec.OK {
			verbose.Warnf(verbose.Process, "%s: %s.%s on %s refused: %s", w.Person.Name, cmd.Capability, cmd.Action, d.Name, dec.Reason)
			return done(fmt.Errorf("%s can't do that: %s", w.Person.Name, dec.Reason), 0)
		}
		// the hub (or another phone) carries it out: a relay, which the owner may restrict
		verbose.Logf(verbose.Process, "%s: %s.%s on %s by %s: allowed by permission %s, relay %s", w.Person.Name, cmd.Capability, cmd.Action, d.Name, route, dec.Grant.ID, dec.Grant.RelayMode())
		switch dec.Grant.RelayMode() {
		case grants.RelayDeny:
			return done(fmt.Errorf("%s can use %s only from its own Wi-Fi: the owner doesn't let the hub pass on %s's orders", w.Person.Name, d.Name, w.Person.Name), 0)
		case grants.RelayAsk:
			return g.ask(w, d, cmd, route, func(ctx context.Context) error { return g.carryOut(ctx, w, d, cmd, dec, on, done) }, done)
		}
	}
	return g.carryOut(ctx, w, d, cmd, dec, on, done)
}

// carryOut checks the time left and runs an order that passed its checks.
func (g *Guard) carryOut(ctx context.Context, w Who, d model.Device, cmd model.Command, dec grants.Decision, on bool, done func(error, int) error) error {
	user := cmd.UserID
	countdown := 0
	if !w.Owner() {
		if on {
			left := time.Duration(0)
			if dec.Quota != nil {
				left = g.People.Ledger.Remaining(dec.Quota, d.ID, user, time.Now())
				if left <= 0 {
					return done(fmt.Errorf("no time left: %s", grants.Describe(dec.Quota, 0)), 0)
				}
			}
			countdown = grants.Countdown(dec, left)
		}
	}
	if err := g.H.Command(ctx, cmd); err != nil {
		return done(err, 0)
	}
	if on {
		g.People.Ledger.TurnedOn(d.ID, user, time.Now())
		// the device switches itself off on time, even with every hub down
		if countdown > 0 && d.Has(model.CapCountdown) {
			g.H.Command(ctx, model.Command{DeviceID: d.ID, Capability: model.CapCountdown, Action: "set",
				Params: map[string]any{"seconds": countdown * 60}, Source: "quota", UserID: user})
		}
	}
	return done(nil, countdown)
}

// Watch charges on-time when devices switch off (whoever switched them).
func (g *Guard) Watch(stop <-chan struct{}) {
	ch, cancel := g.H.Subscribe()
	defer cancel()
	on := map[string]bool{}
	for _, d := range g.H.Devices() {
		on[d.ID] = d.State.Bool(model.CapSwitch, "on")
	}
	quotaOf := func(device string) func(string) *grants.Quota {
		return func(user string) *grants.Quota {
			for _, p := range g.People.List() {
				if p.ID != user {
					continue
				}
				dec := grants.Check(p.Grants, grants.Request{User: p.ID, Role: p.Role, Device: device,
					Capability: model.CapSwitch, Action: "set", Time: time.Now()}, nil)
				return dec.Quota
			}
			return nil
		}
	}
	for {
		select {
		case <-stop:
			return
		case e, ok := <-ch:
			if !ok {
				return
			}
			if e.Type != model.EvDeviceState {
				continue
			}
			d, ok := e.Data.(model.Device)
			if !ok {
				continue
			}
			now := d.State.Bool(model.CapSwitch, "on")
			if now && !on[d.ID] {
				g.People.Ledger.TurnedOn(d.ID, "", time.Now()) // at the device: nobody's allowance
			}
			if !now && on[d.ID] {
				g.People.Ledger.TurnedOff(d.ID, time.Now(), quotaOf(d.ID))
				g.People.mu.Lock()
				g.People.save()
				g.People.mu.Unlock()
			}
			on[d.ID] = now
		}
	}
}

func hubID(h *hub.Hub) string { return h.Info().ID }

func phoneID(w Who) string {
	if w.Phone == nil {
		return "hub"
	}
	return w.Phone.ID
}

// Sorted is people for display: owner first, then by name.
func Sorted(ps []Person) []Person {
	sort.SliceStable(ps, func(i, j int) bool {
		if (ps[i].Role == "owner") != (ps[j].Role == "owner") {
			return ps[i].Role == "owner"
		}
		return strings.ToLower(ps[i].Name) < strings.ToLower(ps[j].Name)
	})
	return ps
}
