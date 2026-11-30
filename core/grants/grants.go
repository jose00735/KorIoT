// Package grants decides who may do what: the master-signed grants (devices,
// rooms, actions, hours, expiry, direct or through a hub) and time quotas
// (minutes per day or week, per person or shared), with the ledger the
// active hub keeps and the short-lived budgets it signs for phones.
package grants

import (
	"errors"
	"fmt"
	"path"
	"sort"
	"strings"
	"sync"
	"time"
)

// Hours limits when a grant applies (local time). Empty means always.
type Hours struct {
	Days []int  `json:"days,omitempty"` // 0 = Sunday … 6; empty = every day
	From string `json:"from,omitempty"` // "06:00"
	To   string `json:"to,omitempty"`   // "23:30" (may pass midnight: 22:00–06:00)
}

// Quota limits on-time per day or week.
type Quota struct {
	Per     string `json:"per"`              // day, week
	Minutes int    `json:"minutes"`          // allowance
	Shared  bool   `json:"shared,omitempty"` // one pool for everyone on the device
	Reset   string `json:"reset,omitempty"`  // "00:00"
	Warn    []int  `json:"warn,omitempty"`   // minutes left that trigger a notice
	AskMore bool   `json:"ask_more,omitempty"`
}

// Grant is what the master signs for one person.
type Grant struct {
	Type    string   `json:"typ"` // "grant"
	Home    string   `json:"home"`
	ID      string   `json:"id"`
	User    string   `json:"user"`
	Devices []string `json:"devices,omitempty"`
	Rooms   []string `json:"rooms,omitempty"`
	Allow   []string `json:"allow"` // "switch.*", "climate.set", "energy.read", "*"
	Hours   *Hours   `json:"hours,omitempty"`
	Limits  struct {
		MaxOnMin int `json:"max_on_min,omitempty"`
	} `json:"limits,omitempty"`
	Quota  *Quota `json:"quota,omitempty"`
	Direct bool   `json:"direct,omitempty"`
	// Relay: may the hub (or another phone near the device) carry out this
	// person's orders when their phone isn't on the device's network?
	// "allow" (also ""), "ask" (the owner approves each order) or "deny"
	// (only directly, on the device's own Wi-Fi).
	Relay   string `json:"relay,omitempty"`
	Expires int64  `json:"expires"`
	Serial  int64  `json:"serial"`
}

// Relay modes.
const (
	RelayAllow = "allow"
	RelayAsk   = "ask"
	RelayDeny  = "deny"
)

// RelayMode is a grant's relay mode ("" means allow: grants made before 0.18).
func (g *Grant) RelayMode() string {
	switch g.Relay {
	case RelayAsk, RelayDeny:
		return g.Relay
	}
	return RelayAllow
}

// Request is one thing someone wants to do.
type Request struct {
	User       string
	Role       string // owner skips every check
	Device     string
	Room       string
	Capability string
	Action     string
	Time       time.Time
	Direct     bool // carried out by the phone itself
}

// Decision explains the answer.
type Decision struct {
	OK       bool
	Grant    *Grant
	Reason   string
	Quota    *Quota // the quota that applies, if any
	MaxOnMin int
}

func matchAction(allow []string, capability, action string) bool {
	want := capability + "." + action
	for _, a := range allow {
		if a == "*" || a == want {
			return true
		}
		if ok, _ := path.Match(a, want); ok {
			return true
		}
	}
	return false
}

func hm(s string) (int, bool) {
	var h, m int
	if _, err := fmt.Sscanf(s, "%d:%d", &h, &m); err != nil {
		return 0, false
	}
	return h*60 + m, true
}

func (h *Hours) allows(t time.Time) bool {
	if h == nil {
		return true
	}
	if len(h.Days) > 0 {
		ok := false
		for _, d := range h.Days {
			if d == int(t.Weekday()) {
				ok = true
			}
		}
		if !ok {
			return false
		}
	}
	from, ok1 := hm(h.From)
	to, ok2 := hm(h.To)
	if !ok1 || !ok2 {
		return true
	}
	now := t.Hour()*60 + t.Minute()
	if from <= to {
		return now >= from && now < to
	}
	return now >= from || now < to // passes midnight
}

// Check finds a grant that allows the request. revoked reports revoked serials.
func Check(gs []Grant, r Request, revoked func(int64) bool) Decision {
	if r.Role == "owner" {
		return Decision{OK: true, Reason: "owner"}
	}
	reason := "no grant covers this device"
	for i := range gs {
		g := &gs[i]
		if g.User != r.User {
			continue
		}
		covers := false
		for _, d := range g.Devices {
			if d == r.Device {
				covers = true
			}
		}
		for _, rm := range g.Rooms {
			if rm != "" && rm == r.Room {
				covers = true
			}
		}
		if !covers {
			continue
		}
		switch {
		case revoked != nil && revoked(g.Serial):
			reason = "this permission was removed"
		case g.Expires != 0 && r.Time.Unix() > g.Expires:
			reason = "this permission expired (the hub renews it when online)"
		case !matchAction(g.Allow, r.Capability, r.Action):
			reason = fmt.Sprintf("not allowed to %s.%s", r.Capability, r.Action)
		case !g.Hours.allows(r.Time):
			reason = fmt.Sprintf("only allowed %s–%s", g.Hours.From, g.Hours.To)
		case r.Direct && !g.Direct:
			reason = "this device is controlled through the hub for you"
		default:
			return Decision{OK: true, Grant: g, Reason: "grant " + g.ID, Quota: g.Quota, MaxOnMin: g.Limits.MaxOnMin}
		}
	}
	return Decision{Reason: reason}
}

// ---- quota ledger (kept by the active hub, replicated to standbys) ----

// Period returns the start of the quota period containing t.
func (q *Quota) Period(t time.Time) time.Time {
	rm, _ := hm(q.Reset)
	day := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location()).Add(time.Duration(rm) * time.Minute)
	if t.Before(day) {
		day = day.AddDate(0, 0, -1)
	}
	if q.Per == "week" {
		wd := (int(day.Weekday()) + 6) % 7 // Monday first
		day = day.AddDate(0, 0, -wd)
	}
	return day
}

// Ledger counts on-time per user (or pool) and device.
type Ledger struct {
	mu   sync.Mutex
	used map[string]time.Duration // key: period|device|user-or-pool
	on   map[string]onState       // device -> who turned it on and when
}

type onState struct {
	user string
	at   time.Time
}

// NewLedger starts an empty ledger.
func NewLedger() *Ledger {
	return &Ledger{used: map[string]time.Duration{}, on: map[string]onState{}}
}

func key(q *Quota, device, user string, t time.Time) string {
	who := user
	if q.Shared {
		who = "*"
	}
	return q.Period(t).Format(time.RFC3339) + "|" + device + "|" + who
}

// TurnedOn records that user turned device on (user "" = at the device or the vendor app).
func (l *Ledger) TurnedOn(device, user string, at time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if _, already := l.on[device]; !already {
		l.on[device] = onState{user, at}
	}
}

// TurnedOff charges the on-time to whoever turned the device on.
func (l *Ledger) TurnedOff(device string, at time.Time, quotaOf func(user string) *Quota) {
	l.mu.Lock()
	defer l.mu.Unlock()
	st, ok := l.on[device]
	if !ok {
		return
	}
	delete(l.on, device)
	if st.user == "" || quotaOf == nil {
		return // unattributed: nobody's allowance
	}
	q := quotaOf(st.user)
	if q == nil {
		return
	}
	// split across period boundaries (a night-long run spends two days)
	for from := st.at; from.Before(at); {
		end := q.Period(from).AddDate(0, 0, map[bool]int{true: 7, false: 1}[q.Per == "week"])
		if end.After(at) {
			end = at
		}
		l.used[key(q, device, st.user, from)] += end.Sub(from)
		from = end
	}
}

// Remaining is the allowance left now, counting a run in progress.
func (l *Ledger) Remaining(q *Quota, device, user string, now time.Time) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	used := l.used[key(q, device, user, now)]
	if st, ok := l.on[device]; ok && (q.Shared || st.user == user) && st.user != "" {
		start := st.at
		if p := q.Period(now); start.Before(p) {
			start = p
		}
		used += now.Sub(start)
	}
	left := time.Duration(q.Minutes)*time.Minute - used
	if left < 0 {
		left = 0
	}
	return left
}

// TopUp adds extra minutes for this period (the master approved "more time").
func (l *Ledger) TopUp(q *Quota, device, user string, now time.Time, extra time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.used[key(q, device, user, now)] -= extra
}

// Snapshot is the ledger for replication to standby hubs.
func (l *Ledger) Snapshot() map[string]int64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := map[string]int64{}
	keys := make([]string, 0, len(l.used))
	for k := range l.used {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		out[k] = int64(l.used[k] / time.Second)
	}
	return out
}

// Restore loads a snapshot.
func (l *Ledger) Restore(s map[string]int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for k, v := range s {
		l.used[k] = time.Duration(v) * time.Second
	}
}

// Budget is what the active hub signs so a phone may turn a quota'd device
// on: how many minutes are left, valid for a few minutes.
type Budget struct {
	Type      string `json:"typ"` // "budget"
	User      string `json:"user"`
	Device    string `json:"device"`
	Remaining int    `json:"remaining_min"`
	Until     int64  `json:"valid_until"`
	Epoch     uint64 `json:"epoch"`
}

// Usable checks a budget for an order.
func (b Budget) Usable(user, device string, now time.Time) error {
	switch {
	case b.Type != "budget" || b.User != user || b.Device != device:
		return errors.New("budget for someone or something else")
	case now.Unix() > b.Until:
		return errors.New("budget expired: ask the hub again")
	case b.Remaining <= 0:
		return errors.New("no time left today")
	}
	return nil
}

// Countdown is the minutes to write into the device's own countdown: the
// quota left, or the per-run limit, whichever is smaller (0 = none).
func Countdown(d Decision, remaining time.Duration) int {
	m := 0
	if d.Quota != nil {
		m = int(remaining / time.Minute)
		if m < 1 && remaining > 0 {
			m = 1
		}
	}
	if d.MaxOnMin > 0 && (m == 0 || d.MaxOnMin < m) {
		m = d.MaxOnMin
	}
	return m
}

// Describe is a short human line for the app ("1 h 20 min left today").
func Describe(q *Quota, left time.Duration) string {
	per := map[string]string{"day": "today", "week": "this week"}[q.Per]
	h, m := int(left.Hours()), int(left.Minutes())%60
	switch {
	case h > 0 && m > 0:
		return fmt.Sprintf("%d h %d min left %s", h, m, per)
	case h > 0:
		return fmt.Sprintf("%d h left %s", h, per)
	}
	return strings.TrimSpace(fmt.Sprintf("%d min left %s", m, per))
}
