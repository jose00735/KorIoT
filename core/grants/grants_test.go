package grants

import (
	"testing"
	"time"
)

func TestCheckAndQuota(t *testing.T) {
	loc := time.FixedZone("COT", -5*3600)
	q := &Quota{Per: "day", Minutes: 180}
	g := Grant{Type: "grant", ID: "g1", User: "u-ana", Devices: []string{"ac"}, Allow: []string{"switch.*"},
		Hours: &Hours{From: "06:00", To: "23:30"}, Quota: q, Direct: true, Serial: 7,
		Expires: time.Date(2026, 12, 6, 0, 0, 0, 0, loc).Unix()}
	g.Limits.MaxOnMin = 240
	at := time.Date(2026, 11, 30, 20, 0, 0, 0, loc)
	req := Request{User: "u-ana", Device: "ac", Capability: "switch", Action: "set", Time: at, Direct: true}
	d := Check([]Grant{g}, req, nil)
	if !d.OK || d.Quota == nil {
		t.Fatal(d.Reason)
	}
	if d := Check([]Grant{g}, Request{User: "u-ana", Device: "ac", Capability: "climate", Action: "set", Time: at}, nil); d.OK {
		t.Fatal("action not granted")
	}
	late := req
	late.Time = time.Date(2026, 11, 30, 23, 45, 0, 0, loc)
	if d := Check([]Grant{g}, late, nil); d.OK {
		t.Fatal("outside hours")
	}
	if d := Check([]Grant{g}, req, func(s int64) bool { return s == 7 }); d.OK {
		t.Fatal("revoked grant")
	}
	l := NewLedger()
	l.TurnedOn("ac", "u-ana", at)
	l.TurnedOff("ac", at.Add(100*time.Minute), func(string) *Quota { return q })
	if left := l.Remaining(q, "ac", "u-ana", at.Add(2*time.Hour)); left != 80*time.Minute {
		t.Fatal(left)
	}
	// a run in progress counts
	l.TurnedOn("ac", "u-ana", at.Add(3*time.Hour))
	if left := l.Remaining(q, "ac", "u-ana", at.Add(3*time.Hour+30*time.Minute)); left != 50*time.Minute {
		t.Fatal(left)
	}
	if c := Countdown(d, 50*time.Minute); c != 50 {
		t.Fatal(c)
	}
	// the wall switch spends nobody's allowance
	l2 := NewLedger()
	l2.TurnedOn("ac", "", at)
	l2.TurnedOff("ac", at.Add(time.Hour), func(string) *Quota { return q })
	if left := l2.Remaining(q, "ac", "u-ana", at.Add(2*time.Hour)); left != 3*time.Hour {
		t.Fatal(left)
	}
	// a new day resets; a run across midnight is split
	l3 := NewLedger()
	l3.TurnedOn("ac", "u-ana", time.Date(2026, 11, 30, 23, 0, 0, 0, loc))
	l3.TurnedOff("ac", time.Date(2026, 12, 1, 1, 0, 0, 0, loc), func(string) *Quota { return q })
	if left := l3.Remaining(q, "ac", "u-ana", time.Date(2026, 12, 1, 9, 0, 0, 0, loc)); left != 120*time.Minute {
		t.Fatal(left)
	}
	if Describe(q, 80*time.Minute) != "1 h 20 min left today" {
		t.Fatal(Describe(q, 80*time.Minute))
	}
	b := Budget{Type: "budget", User: "u-ana", Device: "ac", Remaining: 50, Until: at.Add(5 * time.Minute).Unix()}
	if b.Usable("u-ana", "ac", at) != nil || b.Usable("u-ana", "ac", at.Add(10*time.Minute)) == nil {
		t.Fatal("budget validity")
	}
}
