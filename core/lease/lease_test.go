package lease

import (
	"testing"
	"time"
)

func TestDecide(t *testing.T) {
	hubs := []Hub{{Peer: "pc", Category: "main", Priority: 100}, {Peer: "phone", Category: "standby", Priority: 50}}
	now := time.Now()
	pcLease := Next("pc", 5, now)
	// PC leads, phone follows
	if a := Decide(State{Me: "phone", Hubs: hubs, Current: &pcLease, Now: now}); a != Follow {
		t.Fatal(a)
	}
	// the PC goes off: the lease lapses, the phone takes over
	if a := Decide(State{Me: "phone", Hubs: hubs, Current: &pcLease, Now: now.Add(2 * Valid)}); a != TakeOver {
		t.Fatal(a)
	}
	phoneLease := Next("phone", 6, now.Add(2*Valid))
	// the PC comes back: catch up first, then ask once settled
	st := State{Me: "pc", Hubs: hubs, Current: &phoneLease, Now: now.Add(2 * Valid)}
	if a := Decide(st); a != CatchUp {
		t.Fatal(a)
	}
	st.CaughtUp, st.Healthy = true, now.Add(2*Valid).Add(-3*time.Minute)
	if a := Decide(st); a != Ask {
		t.Fatal(a)
	}
	// the phone hands over when the PC is ready
	if a := Decide(State{Me: "phone", Hubs: hubs, Current: &phoneLease, Now: now, Leading: true, MyEpoch: 6, Ready: []string{"pc"}}); a != HandOver {
		t.Fatal(a)
	}
	// a hub that wakes up leading an old epoch steps down
	if a := Decide(State{Me: "pc", Hubs: hubs, Current: &phoneLease, Now: now, Leading: true, MyEpoch: 5}); a != StepDown {
		t.Fatal(a)
	}
	if Newer(&pcLease, &phoneLease) != &phoneLease {
		t.Fatal("higher epoch wins")
	}
	if TakeOverDelay(hubs, "pc") >= TakeOverDelay(hubs, "phone") {
		t.Fatal("best hub should wait least")
	}
}
