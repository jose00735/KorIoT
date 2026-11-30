package bus

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/jose00735/koriot/core/hub"
	"github.com/jose00735/koriot/core/model"
	"github.com/jose00735/koriot/core/people"
	"github.com/jose00735/koriot/core/plugin"
	"github.com/jose00735/koriot/core/store"
	"github.com/jose00735/koriot/plugins"
)

// A family member's phone hosts a device for the hub: the hub orders it,
// the phone carries the order out with the device's own driver and sends
// the state back, first on the home network, then through a relay only.
func TestHostedDevice(t *testing.T) {
	dir := t.TempDir()
	ms, _ := plugin.LoadFS(plugins.FS, "p")
	h, err := hub.New(hub.Options{DataDir: dir, Plugins: ms, ID: "hub-h", Name: "Test", Role: "leader"})
	if err != nil {
		t.Fatal(err)
	}
	h.Start()
	defer h.Stop()
	ps, _ := people.Open(dir)
	in, _ := ps.NewInvite("", "Ana", "tenant")
	_, phone, err := ps.Join(in.Code, "Ana's phone", "")
	if err != nil {
		t.Fatal(err)
	}
	port := freePort(t)
	saveSettings(dir, Settings{Port: port})
	b := &HubBus{H: h, People: ps, Guard: &people.Guard{H: h, People: ps}, Token: "ownertoken", Dir: dir}
	if err := b.Start(); err != nil {
		t.Fatal(err)
	}
	defer b.Stop()

	// the outlet in Ana's room, reached by her phone
	h.UpdateConfig(0, "t", func(c *store.Config) error {
		c.Devices = append(c.Devices, store.DeviceConfig{ID: "ac", Name: "AC", Plugin: "sim-outlet", Host: phone.ID})
		return nil
	})
	dev := func() model.Device {
		for _, d := range h.Devices() {
			if d.ID == "ac" {
				return d
			}
		}
		return model.Device{}
	}
	if dev().Meta["route"] != "host" {
		t.Fatalf("route %v", dev().Meta)
	}

	a := &Agent{Hosting: b.HostingFor(phone.ID), LAN: "127.0.0.1:" + strconv.Itoa(port), Token: phone.Token, Name: "Ana's phone", Plugins: ms,
		Nearby: func(context.Context) ([]map[string]any, []map[string]any) {
			return nil, []map[string]any{{"name": "[AV] Samsung MX-T50", "mac": "00:11:22:33:44:55"}}
		}}
	a.Start()
	defer a.Stop()
	wait(t, "the phone opens the device", func() bool { return len(a.Hosted()) == 1 })
	wait(t, "online through the phone", func() bool { return dev().Online })
	if err := h.Command(context.Background(), model.Command{DeviceID: "ac", Capability: "switch", Action: "set", Params: map[string]any{"on": true}}); err != nil {
		t.Fatal(err)
	}
	wait(t, "on, reported back", func() bool { return dev().State.Bool(model.CapSwitch, "on") })
	wait(t, "nearby report", func() bool {
		ns := b.NearbyReports()
		return len(ns) == 1 && len(ns[0].BT) == 1 && ns[0].Name == "Ana's phone"
	})

	// another family phone can't listen to Ana's host topics
	in2, _ := ps.NewInvite("", "Luis", "tenant")
	_, p2, _ := ps.Join(in2.Code, "Luis's phone", "")
	spy := &Client{Addr: "127.0.0.1:" + strconv.Itoa(port), ID: "spy", User: "x", Pass: p2.Token}
	heard := false
	spy.Subscribe("koriot/hub-h/host/"+phone.ID+"/#", func(Message) { heard = true })
	spy.Start()
	defer spy.Close()
	wait(t, "spy connects", spy.Connected)
	h.Command(context.Background(), model.Command{DeviceID: "ac", Capability: "switch", Action: "set", Params: map[string]any{"on": false}})
	time.Sleep(400 * time.Millisecond)
	if heard {
		t.Fatal("another phone read Ana's host topics")
	}

	// away from home: only the relay
	a.Stop()
	cloud := NewBroker(nil)
	cport := freePort(t)
	cloud.Listen("127.0.0.1:" + strconv.Itoa(cport))
	defer cloud.Close()
	if err := b.SetRelays([]Relay{{Addr: "127.0.0.1:" + strconv.Itoa(cport)}}); err != nil {
		t.Fatal(err)
	}
	wait(t, "relay connected", func() bool { return b.State().Relays[0].Connected })
	away := &Agent{Hosting: b.HostingFor(phone.ID), Token: phone.Token, Name: "Ana's phone", Plugins: ms}
	away.Start()
	defer away.Stop()
	wait(t, "opened through the relay", func() bool { return len(away.Hosted()) == 1 })
	if err := h.Command(context.Background(), model.Command{DeviceID: "ac", Capability: "switch", Action: "set", Params: map[string]any{"on": true}}); err != nil {
		t.Fatal(err)
	}
	wait(t, "on through the relay", func() bool { return dev().State.Bool(model.CapSwitch, "on") })

	// the owner takes the device back: the phone closes it
	h.UpdateConfig(0, "t", func(c *store.Config) error { c.Devices[0].Host = ""; return nil })
	wait(t, "the phone lets it go", func() bool { return len(away.Hosted()) == 0 })
}
