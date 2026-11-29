// Package actlog keeps the home's activity log: every order (who asked what,
// of which device, by which route) and its result, plus changes nobody
// reported (the wall switch, the vendor app). Entries are hash-chained, so a
// removed or edited entry shows. Peers keep an outbox until the active hub
// confirms their entries.
package actlog

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"sync"
	"time"
)

// Order is posted on koriot/<home>/dev/<id>/cmd.
type Order struct {
	Type       string          `json:"t"`  // "cmd"
	ID         string          `json:"id"` // "<peer>/<seq>"
	Peer       string          `json:"peer"`
	User       string          `json:"user"`
	TS         int64           `json:"ts"`
	Epoch      uint64          `json:"epoch"`
	Device     string          `json:"device"`
	Capability string          `json:"cap"`
	Action     string          `json:"action"`
	Params     map[string]any  `json:"params,omitempty"`
	Exec       string          `json:"exec"`             // self (the phone does it) or hub
	Budget     json.RawMessage `json:"budget,omitempty"` // signed budget for quota'd devices
}

// Result is posted on …/res by whoever carried the order out.
type Result struct {
	Type      string         `json:"t"` // "res"
	ID        string         `json:"id"`
	By        string         `json:"by"`
	Route     string         `json:"route"`  // direct-lan, direct-ble, hub-lan, cloud
	Result    string         `json:"result"` // ok, or the error
	State     map[string]any `json:"state_after,omitempty"`
	Countdown int            `json:"countdown_min,omitempty"`
	TS        int64          `json:"ts"`
}

// Entry is one line of the log.
type Entry struct {
	N      int64   `json:"n"`
	Time   int64   `json:"time"` // when the hub recorded it
	Kind   string  `json:"kind"` // order, result, unreported, failed
	Order  *Order  `json:"order,omitempty"`
	Result *Result `json:"result,omitempty"`
	Device string  `json:"device,omitempty"`
	Note   string  `json:"note,omitempty"`
	Prev   string  `json:"prev"`
	Hash   string  `json:"hash"`
}

// Log is the hub's append-only log (one JSON line per entry).
type Log struct {
	path    string
	mu      sync.Mutex
	n       int64
	last    string
	seen    map[string]bool // order and result ids
	pending map[string]Order
	recent  []Entry
}

// Open reads (or creates) a log file and checks its chain.
func Open(path string) (*Log, error) {
	l := &Log{path: path, seen: map[string]bool{}, pending: map[string]Order{}}
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return l, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<24)
	for sc.Scan() {
		var e Entry
		if json.Unmarshal(sc.Bytes(), &e) != nil {
			continue
		}
		if e.Prev != l.last || e.Hash != hashOf(e) {
			return l, errors.New("the activity log was changed outside KorIoT (broken chain at entry " + itoa(e.N) + ")")
		}
		l.n, l.last = e.N, e.Hash
		l.remember(e)
	}
	return l, sc.Err()
}

func itoa(n int64) string { b, _ := json.Marshal(n); return string(b) }

func hashOf(e Entry) string {
	e.Hash = ""
	b, _ := json.Marshal(e)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func (l *Log) remember(e Entry) {
	if e.Order != nil {
		l.seen["cmd:"+e.Order.ID] = true
		if e.Kind == "order" {
			l.pending[e.Order.ID] = *e.Order
		}
	}
	if e.Result != nil {
		l.seen["res:"+e.Result.ID] = true
		delete(l.pending, e.Result.ID)
	}
	l.recent = append(l.recent, e)
	if len(l.recent) > 2000 {
		l.recent = l.recent[len(l.recent)-1000:]
	}
}

func (l *Log) append(e Entry) (Entry, error) {
	l.n++
	e.N, e.Prev = l.n, l.last
	if e.Time == 0 {
		e.Time = time.Now().Unix()
	}
	e.Hash = hashOf(e)
	b, _ := json.Marshal(e)
	f, err := os.OpenFile(l.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		l.n--
		return e, err
	}
	_, err = f.Write(append(b, '\n'))
	f.Close()
	if err != nil {
		l.n--
		return e, err
	}
	l.last = e.Hash
	l.remember(e)
	return e, nil
}

// AddOrder records an order once (duplicates from the LAN and the relay are dropped).
func (l *Log) AddOrder(o Order) (bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.seen["cmd:"+o.ID] {
		return false, nil
	}
	_, err := l.append(Entry{Kind: "order", Order: &o, Device: o.Device})
	return err == nil, err
}

// AddResult records a result once.
func (l *Log) AddResult(r Result) (bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.seen["res:"+r.ID] {
		return false, nil
	}
	dev := ""
	if o, ok := l.pending[r.ID]; ok {
		dev = o.Device
	}
	_, err := l.append(Entry{Kind: "result", Result: &r, Device: dev})
	return err == nil, err
}

// Unreported records a state change no order explains.
func (l *Log) Unreported(device, note string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	_, err := l.append(Entry{Kind: "unreported", Device: device, Note: note})
	return err
}

// Expire marks orders with no result after timeout as failed (the hub never
// retries a phone's own order: it may have happened anyway).
func (l *Log) Expire(now time.Time, timeout time.Duration) []Order {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []Order
	for id, o := range l.pending {
		if now.Unix()-o.TS > int64(timeout/time.Second) {
			delete(l.pending, id)
			oo := o
			l.append(Entry{Kind: "failed", Order: &oo, Device: o.Device, Note: "no result reported"})
			out = append(out, o)
		}
	}
	return out
}

// Recent returns the newest entries, newest last.
func (l *Log) Recent(n int) []Entry {
	l.mu.Lock()
	defer l.mu.Unlock()
	if n > len(l.recent) {
		n = len(l.recent)
	}
	return append([]Entry{}, l.recent[len(l.recent)-n:]...)
}

// Outbox is a phone's list of entries the hub hasn't confirmed yet.
type Outbox struct {
	path string
	mu   sync.Mutex
	Msgs []json.RawMessage `json:"msgs"`
}

// OpenOutbox loads a phone's outbox.
func OpenOutbox(path string) *Outbox {
	o := &Outbox{path: path}
	if b, err := os.ReadFile(path); err == nil {
		json.Unmarshal(b, o)
	}
	return o
}

// Add queues a message (order or result) until confirmed.
func (o *Outbox) Add(msg any) error {
	b, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.Msgs = append(o.Msgs, b)
	return o.save()
}

// Confirm drops messages the hub confirmed (by id).
func (o *Outbox) Confirm(ids map[string]bool) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	keep := o.Msgs[:0]
	for _, m := range o.Msgs {
		var x struct {
			T  string `json:"t"`
			ID string `json:"id"`
		}
		json.Unmarshal(m, &x)
		if !ids[x.T+":"+x.ID] {
			keep = append(keep, m)
		}
	}
	o.Msgs = keep
	return o.save()
}

func (o *Outbox) save() error {
	b, _ := json.Marshal(o)
	return os.WriteFile(o.path, b, 0o600)
}
