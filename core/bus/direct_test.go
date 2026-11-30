package bus

import (
	"context"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/jose00735/koriot/core/actlog"
	"github.com/jose00735/koriot/core/grants"
	"github.com/jose00735/koriot/core/hub"
	"github.com/jose00735/koriot/core/model"
	"github.com/jose00735/koriot/core/people"
	"github.com/jose00735/koriot/core/plugin"
	"github.com/jose00735/koriot/core/store"
	"github.com/jose00735/koriot/plugins"
)

// A person with "direct" ticked gets the device (with its key) on their
// phone, the phone carries an order out itself and the hub logs it; unticked,
// the phone's list empties at once.
func TestDirectControl(t *testing.T) {
	dir := t.TempDir()
	ms, _ := plugin.LoadFS(plugins.FS, "p")
	h, err := hub.New(hub.Options{DataDir: dir, Plugins: ms, ID: "hub-h", Name: "Test", Role: "leader"})
	if err != nil {
		t.Fatal(err)
	}
	h.Start()
	defer h.Stop()
	h.UpdateConfig(0, "t", func(c *store.Config) error {
		c.Devices = append(c.Devices,
			store.DeviceConfig{ID: "ac", Name: "AC", Plugin: "sim-outlet", Key: "k-ac"},
			store.DeviceConfig{ID: "heater", Name: "Heater", Plugin: "sim-outlet", Key: "k-heat"})
		return nil
	})
	ps, _ := people.Open(dir)
	in, _ := ps.NewInvite("", "Ana", "member")
	ana, phone, _ := ps.Join(in.Code, "Ana's phone", "")
	gs := []grants.Grant{
		{Devices: []string{"ac"}, Allow: []string{"switch.*"}, Direct: true},
		{Devices: []string{"heater"}, Allow: []string{"switch.*"}, Direct: true, Quota: &grants.Quota{Per: "day", Minutes: 60}},
	}
	ps.Update(ana.ID, nil, nil, &gs)
	alog, _ := actlog.Open(filepath.Join(dir, "activity.jsonl"))
	port := freePort(t)
	saveSettings(dir, Settings{Port: port})
	b := &HubBus{H: h, People: ps, Guard: &people.Guard{H: h, People: ps, Log: alog}, Token: "ownertoken", Dir: dir}
	if err := b.Start(); err != nil {
		t.Fatal(err)
	}
	defer b.Stop()

	var mu sync.Mutex
	var got DirectList
	n := 0
	a := &Agent{Hosting: b.HostingFor(phone.ID), LAN: "127.0.0.1:" + strconv.Itoa(port), Token: phone.Token, Name: "Ana's phone", Plugins: ms,
		OnDirect: func(l DirectList) { mu.Lock(); got = l; n++; mu.Unlock() }}
	a.Start()
	defer a.Stop()
	list := func() DirectList { mu.Lock(); defer mu.Unlock(); return got }
	wait(t, "the direct list", func() bool { return len(list().Devices) > 0 })
	l := list()
	if len(l.Devices) != 1 || l.Devices[0].Config.ID != "ac" || l.Devices[0].Config.Key != "k-ac" || l.Expires <= time.Now().Unix() {
		t.Fatalf("list: %+v", l) // the heater has a time limit: through the hub only
	}

	cmd := model.Command{DeviceID: "ac", Capability: "switch", Action: "set", Params: map[string]any{"on": true}}
	dd, err := DirectAllowed(l, cmd, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DirectAllowed(l, model.Command{DeviceID: "ac", Capability: "color", Action: "set"}, time.Now()); err == nil {
		t.Fatal("an action not granted passed")
	}
	st, err := RunDirect(context.Background(), dd, ms["sim-outlet"], cmd, 2*time.Second)
	if err != nil || !st.Bool(model.CapSwitch, "on") {
		t.Fatalf("run: %v %v", st, err)
	}
	wait(t, "connected", a.Connected)
	if err := a.ReportDirect(DirectDone{Order: actlog.Order{Type: "cmd", ID: phone.ID + "/1", Device: "ac", Capability: "switch", Action: "set", TS: time.Now().Unix()},
		Result: actlog.Result{Type: "res", ID: phone.ID + "/1", Result: "ok", TS: time.Now().Unix()}}); err != nil {
		t.Fatal(err)
	}
	wait(t, "logged by the hub", func() bool {
		for _, e := range alog.Recent(20) {
			if e.Order != nil && e.Order.ID == phone.ID+"/1" && e.Order.Exec == "self" && e.Order.User == ana.ID {
				return true
			}
		}
		return false
	})

	// direct unticked: the list empties
	gs[0].Direct = false
	ps.Update(ana.ID, nil, nil, &gs)
	h.Notify(model.EvPeople)
	wait(t, "emptied", func() bool { return len(list().Devices) == 0 })
}
