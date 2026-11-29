package actlog

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLogChainDedupeExpire(t *testing.T) {
	p := filepath.Join(t.TempDir(), "activity.jsonl")
	l, _ := Open(p)
	now := time.Now()
	o := Order{Type: "cmd", ID: "kp-a/1", Peer: "kp-a", User: "u-ana", TS: now.Unix(), Device: "ac", Capability: "switch", Action: "set", Exec: "self"}
	if ok, _ := l.AddOrder(o); !ok {
		t.Fatal("first add")
	}
	if ok, _ := l.AddOrder(o); ok {
		t.Fatal("duplicate from the relay kept")
	}
	l.AddResult(Result{Type: "res", ID: "kp-a/1", By: "kp-a", Route: "direct-lan", Result: "ok", TS: now.Unix()})
	o2 := o
	o2.ID, o2.TS = "kp-a/2", now.Add(-time.Minute).Unix()
	l.AddOrder(o2)
	if f := l.Expire(now, 10*time.Second); len(f) != 1 || f[0].ID != "kp-a/2" {
		t.Fatal(f)
	}
	l.Unreported("ac", "changed at the device or from the vendor app")
	if _, err := Open(p); err != nil {
		t.Fatal(err)
	}
	// edit a line: the chain breaks
	b, _ := os.ReadFile(p)
	os.WriteFile(p, []byte(strings.Replace(string(b), "u-ana", "u-bob", 1)), 0o600)
	if _, err := Open(p); err == nil {
		t.Fatal("edited log accepted")
	}
	ob := OpenOutbox(filepath.Join(t.TempDir(), "outbox.json"))
	ob.Add(o)
	ob.Add(Result{Type: "res", ID: "kp-a/1"})
	ob.Confirm(map[string]bool{"cmd:kp-a/1": true})
	if len(ob.Msgs) != 1 {
		t.Fatal(len(ob.Msgs))
	}
}
