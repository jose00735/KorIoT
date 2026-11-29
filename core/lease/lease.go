// Package lease decides which hub leads the home. The active hub renews a
// signed lease every 30 s (valid 90 s); a standby takes over when it lapses,
// with a higher epoch; a hub with higher priority that comes back catches up
// and then asks for the lease. The epoch fences out a hub that wakes up
// believing it still leads.
package lease

import (
	"sort"
	"time"
)

const (
	Renew = 30 * time.Second
	Valid = 90 * time.Second
	// a returning higher-priority hub waits this long, healthy, before asking
	Settle = 2 * time.Minute
)

// Lease is the signed record of who leads.
type Lease struct {
	Type    string `json:"t"` // "lease"
	Holder  string `json:"holder"`
	Epoch   uint64 `json:"epoch"`
	Expires int64  `json:"expires"`
	Handoff string `json:"handoff,omitempty"` // set when handing over to this peer
}

// Hub is one hub in the home's config.
type Hub struct {
	Peer     string `json:"peer"`
	Name     string `json:"name"`
	Category string `json:"category"` // main, standby
	Priority int    `json:"priority"`
}

// Action is what a hub should do now.
type Action string

const (
	Follow   Action = "follow"   // someone else leads: stay passive
	Lead     Action = "lead"     // keep leading: renew
	TakeOver Action = "takeover" // the lease lapsed: lead with epoch+1
	CatchUp  Action = "catchup"  // higher priority, back: sync first, then ask
	Ask      Action = "ask"      // caught up and settled: ask the holder to hand over
	HandOver Action = "handover" // leading, but someone better is ready: hand over
	StepDown Action = "stepdown" // leading with an old epoch: stop now
)

// State is what a hub knows when it decides.
type State struct {
	Me       string
	Hubs     []Hub
	Current  *Lease // newest valid-looking lease seen (LAN or relay), nil if none
	Now      time.Time
	Leading  bool      // I am running as active hub
	MyEpoch  uint64    // the epoch I lead with
	CaughtUp bool      // I've synced log/history/state from the holder
	Healthy  time.Time // since when I've been up and connected
	Ready    []string  // peers that told me they are caught up and asking
}

func (s State) prio(peer string) int {
	for _, h := range s.Hubs {
		if h.Peer == peer {
			return h.Priority
		}
	}
	return -1
}

// Best is the hub that should lead among those alive.
func Best(hubs []Hub, alive func(string) bool) string {
	hs := append([]Hub{}, hubs...)
	sort.SliceStable(hs, func(i, j int) bool { return hs[i].Priority > hs[j].Priority })
	for _, h := range hs {
		if alive == nil || alive(h.Peer) {
			return h.Peer
		}
	}
	return ""
}

// Decide is the whole leadership rule, as a pure function.
func Decide(s State) Action {
	me := s.prio(s.Me)
	if me < 0 {
		return Follow // not a hub
	}
	cur := s.Current
	valid := cur != nil && s.Now.Unix() <= cur.Expires
	if s.Leading {
		if cur != nil && cur.Holder != s.Me && cur.Epoch > s.MyEpoch {
			return StepDown
		}
		for _, p := range s.Ready {
			if s.prio(p) > me {
				return HandOver
			}
		}
		return Lead
	}
	if !valid {
		// lapsed: the best standby alive takes over (others wait a little longer,
		// so two standbys don't jump together)
		return TakeOver
	}
	if cur.Handoff == s.Me {
		return TakeOver
	}
	if me > s.prio(cur.Holder) {
		if !s.CaughtUp {
			return CatchUp
		}
		if !s.Healthy.IsZero() && s.Now.Sub(s.Healthy) >= Settle {
			return Ask
		}
		return CatchUp
	}
	return Follow
}

// TakeOverDelay staggers standbys by priority: the best waits least.
func TakeOverDelay(hubs []Hub, me string) time.Duration {
	hs := append([]Hub{}, hubs...)
	sort.SliceStable(hs, func(i, j int) bool { return hs[i].Priority > hs[j].Priority })
	for i, h := range hs {
		if h.Peer == me {
			return time.Duration(i) * 10 * time.Second
		}
	}
	return time.Minute
}

// Next is the lease a leader publishes.
func Next(me string, epoch uint64, now time.Time) Lease {
	return Lease{Type: "lease", Holder: me, Epoch: epoch, Expires: now.Add(Valid).Unix()}
}

// Newer picks the lease to believe: the higher epoch wins, then the later expiry.
func Newer(a, b *Lease) *Lease {
	switch {
	case a == nil:
		return b
	case b == nil:
		return a
	case b.Epoch > a.Epoch, b.Epoch == a.Epoch && b.Expires > a.Expires:
		return b
	}
	return a
}
