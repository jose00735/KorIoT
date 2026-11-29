package labapp

import (
	"sync"
	"time"
)

// Event is pushed to the UI over Server-Sent Events.
type Event struct {
	T        string  `json:"t"` // log, stage, prompt, prompt_done, vm, capture, tags, toast
	Seq      int64   `json:"seq"`
	TS       float64 `json:"ts"`
	Stage    string  `json:"stage,omitempty"`
	Level    string  `json:"lvl,omitempty"` // info, cmd, out, err, ok, warn
	Msg      string  `json:"msg,omitempty"`
	Status   string  `json:"status,omitempty"`
	Progress float64 `json:"progress,omitempty"`
	Label    string  `json:"label,omitempty"`
	Data     any     `json:"data,omitempty"`
}

// Bus fans events out to subscribers and keeps a ring of recent log lines.
type Bus struct {
	mu   sync.Mutex
	seq  int64
	ring []Event
	subs map[chan Event]struct{}
}

const ringSize = 6000

func NewBus() *Bus { return &Bus{subs: map[chan Event]struct{}{}} }

func (b *Bus) Publish(e Event) {
	b.mu.Lock()
	b.seq++
	e.Seq = b.seq
	if e.TS == 0 {
		e.TS = float64(time.Now().UnixMilli()) / 1000
	}
	if e.T == "log" {
		b.ring = append(b.ring, e)
		if len(b.ring) > ringSize {
			b.ring = b.ring[len(b.ring)-ringSize:]
		}
	}
	subs := make([]chan Event, 0, len(b.subs))
	for c := range b.subs {
		subs = append(subs, c)
	}
	b.mu.Unlock()
	for _, c := range subs {
		select {
		case c <- e:
		default: // slow client: drop rather than block the lab
		}
	}
}

func (b *Bus) Subscribe() (chan Event, func()) {
	c := make(chan Event, 1024)
	b.mu.Lock()
	b.subs[c] = struct{}{}
	b.mu.Unlock()
	return c, func() {
		b.mu.Lock()
		delete(b.subs, c)
		b.mu.Unlock()
	}
}

// Logs returns the recent log ring (oldest first).
func (b *Bus) Logs() []Event {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]Event, len(b.ring))
	copy(out, b.ring)
	return out
}
