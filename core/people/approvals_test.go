package people

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/jose00735/koriot/core/actlog"
	"github.com/jose00735/koriot/core/grants"
	"github.com/jose00735/koriot/core/hub"
	"github.com/jose00735/koriot/core/model"
	"github.com/jose00735/koriot/core/plugin"
	"github.com/jose00735/koriot/core/store"
	"github.com/jose00735/koriot/plugins"
)

// The relay setting of a person's permission: never, ask the owner each
// time, or always.
func TestRelayModes(t *testing.T) {
	dir := t.TempDir()
	ms, _ := plugin.LoadFS(plugins.FS, "p")
	h, err := hub.New(hub.Options{DataDir: dir, Plugins: ms, ID: "hub-h", Name: "Test", Role: "leader"})
	if err != nil {
		t.Fatal(err)
	}
	h.Start()
	defer h.Stop()
	h.UpdateConfig(0, "t", func(c *store.Config) error {
		c.Devices = append(c.Devices, store.DeviceConfig{ID: "ac", Name: "AC", Plugin: "sim-outlet"})
		return nil
	})
	on := func() bool { d, _ := h.Device("ac"); return d.State.Bool(model.CapSwitch, "on") }
	for i := 0; i < 50 && !func() bool { d, _ := h.Device("ac"); return d.Online }(); i++ {
		time.Sleep(50 * time.Millisecond)
	}
	ps, _ := Open(dir)
	in, _ := ps.NewInvite("", "Ana", "tenant")
	ana, phone, _ := ps.Join(in.Code, "Ana's phone", "")
	log, _ := actlog.Open(filepath.Join(dir, "activity.jsonl"))
	g := &Guard{H: h, People: ps, Log: log}
	set := func(mode string) Who {
		gs := []grants.Grant{{Devices: []string{"ac"}, Allow: []string{"switch.*"}, Relay: mode}}
		ps.Update(ana.ID, nil, nil, &gs)
		w, _ := ps.ByToken(phone.Token)
		return w
	}
	turn := func(w Who, v bool) error {
		return g.Command(context.Background(), w, model.Command{DeviceID: "ac", Capability: "switch", Action: "set", Params: map[string]any{"on": v}}, "hub-lan")
	}

	if err := turn(set("deny"), true); err == nil || on() {
		t.Fatalf("never: %v", err)
	}

	err = turn(set("ask"), true)
	var p *Pending
	if !errors.As(err, &p) || on() {
		t.Fatalf("ask: %v", err)
	}
	if len(g.Approvals()) != 1 {
		t.Fatal("not waiting")
	}
	if a, err := g.Decide(p.Approval.ID, true); err != nil || a.Status != "allowed" || a.Result != "" {
		t.Fatalf("allow: %+v %v", a, err)
	}
	for i := 0; i < 40 && !on(); i++ {
		time.Sleep(50 * time.Millisecond)
	}
	if !on() {
		t.Fatal("allowed but not on")
	}
	if _, err := g.Decide(p.Approval.ID, true); err == nil {
		t.Fatal("answered twice")
	}
	errors.As(turn(set("ask"), false), &p)
	if a, _ := g.Decide(p.Approval.ID, false); a.Status != "denied" || !on() {
		t.Fatalf("deny: %+v", a)
	}

	if err := turn(set(""), false); err != nil { // grants made before relay modes: allowed
		t.Fatal(err)
	}
}
