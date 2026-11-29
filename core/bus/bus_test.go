package bus

import (
	"encoding/json"
	"net"
	"path/filepath"
	"strconv"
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

func freePort(t *testing.T) int {
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func wait(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for i := 0; i < 100; i++ {
		if ok() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("timed out: " + what)
}

func TestHubBus(t *testing.T) {
	dir := t.TempDir()
	ms, _ := plugin.LoadFS(plugins.FS, "p")
	h, err := hub.New(hub.Options{DataDir: dir, Plugins: ms, ID: "hub-t", Name: "Test", Role: "leader"})
	if err != nil {
		t.Fatal(err)
	}
	h.Start()
	defer h.Stop()
	h.UpdateConfig(0, "t", func(c *store.Config) error {
		c.Devices = append(c.Devices, store.DeviceConfig{ID: "lamp", Name: "Lamp", Plugin: "sim-outlet"},
			store.DeviceConfig{ID: "heater", Name: "Heater", Plugin: "sim-outlet"})
		return nil
	})
	ps, _ := people.Open(dir)
	in, _ := ps.NewInvite("", "Ana", "member")
	ana, phone, err := ps.Join(in.Code, "Ana's phone", "")
	if err != nil {
		t.Fatal(err)
	}
	ps.Update(ana.ID, nil, nil, &[]grants.Grant{{Devices: []string{"lamp"}, Allow: []string{"switch.*"}}})
	log, _ := actlog.Open(filepath.Join(dir, "activity.jsonl"))
	g := &people.Guard{H: h, People: ps, Log: log}
	port := freePort(t)
	saveSettings(dir, Settings{Port: port})
	b := &HubBus{H: h, People: ps, Guard: g, Token: "ownertoken", Dir: dir}
	if err := b.Start(); err != nil {
		t.Fatal(err)
	}
	defer b.Stop()
	addr := "127.0.0.1:" + strconv.Itoa(port)

	// a wrong token is refused
	bad := &Client{Addr: addr, ID: "x", User: "x", Pass: "nope"}
	bad.Start()
	time.Sleep(300 * time.Millisecond)
	if bad.Connected() {
		t.Fatal("wrong token accepted")
	}
	bad.Close()

	// Ana's phone sees only the lamp, and turns it on over the bus
	got := map[string]bool{}
	results := make(chan map[string]any, 4)
	c := &Client{Addr: addr, ID: "ana", User: ana.ID, Pass: phone.Token}
	c.Subscribe("koriot/hub-t/dev/+/state", func(m Message) { got[m.Topic] = true })
	c.Subscribe("koriot/hub-t/dev/+/res", func(m Message) {
		var r map[string]any
		json.Unmarshal(m.Payload, &r)
		results <- r
	})
	c.Start()
	defer c.Close()
	wait(t, "connect", c.Connected)
	wait(t, "lamp state", func() bool { return got["koriot/hub-t/dev/lamp/state"] })
	if got["koriot/hub-t/dev/heater/state"] {
		t.Fatal("Ana sees the heater")
	}
	o, _ := json.Marshal(Order{ID: "1", Capability: "switch", Action: "set", Params: map[string]any{"on": true}})
	c.Publish(Message{Topic: "koriot/hub-t/dev/lamp/cmd", Payload: o})
	select {
	case r := <-results:
		if r["ok"] != true {
			t.Fatal(r)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no result")
	}
	wait(t, "lamp on", func() bool {
		for _, d := range h.Devices() {
			if d.ID == "lamp" {
				return d.State.Bool(model.CapSwitch, "on")
			}
		}
		return false
	})
	// the heater isn't hers: the broker drops the order
	c.Publish(Message{Topic: "koriot/hub-t/dev/heater/cmd", Payload: o})
	time.Sleep(300 * time.Millisecond)
	for _, d := range h.Devices() {
		if d.ID == "heater" && d.State.Bool(model.CapSwitch, "on") {
			t.Fatal("heater turned on")
		}
	}
	if es := log.Recent(10); len(es) < 2 || es[0].Order == nil || es[0].Order.User != ana.ID {
		t.Fatalf("activity log %+v", es)
	}

	// relay bridge: another broker plays the cloud relay; what reaches it is sealed
	cloud := NewBroker(nil)
	cport := freePort(t)
	cloud.Listen("127.0.0.1:" + strconv.Itoa(cport))
	defer cloud.Close()
	var seen []Message
	cloud.Subscribe("koriot/hub-t/#", func(m Message) { seen = append(seen, m) })
	if err := b.SetRelays([]Relay{{Addr: "127.0.0.1:" + strconv.Itoa(cport)}}); err != nil {
		t.Fatal(err)
	}
	wait(t, "relay connected", func() bool { return b.State().Relays[0].Connected })
	h.Command(t.Context(), model.Command{DeviceID: "lamp", Capability: "switch", Action: "set", Params: map[string]any{"on": false}})
	wait(t, "state reaches the relay", func() bool { return len(seen) > 0 })
	for _, m := range seen {
		var sm sealedMsg
		if json.Unmarshal(m.Payload, &sm) != nil || len(sm.Body.Box) == 0 {
			t.Fatalf("relay got clear text: %s", m.Payload)
		}
	}
	// an order through the relay, sealed, carrying the owner's token
	inner, _ := json.Marshal(Order{ID: "2", Capability: "switch", Action: "set", Params: map[string]any{"on": true}, Token: "ownertoken"})
	body, _ := b.SiteKey().Seal(inner)
	p, _ := json.Marshal(sealedMsg{Topic: "koriot/hub-t/dev/heater/cmd", Body: body, Origin: "phone"})
	cloud.Publish(Message{Topic: "koriot/hub-t/dev/heater/cmd", Payload: p})
	wait(t, "heater on via relay", func() bool {
		for _, d := range h.Devices() {
			if d.ID == "heater" {
				return d.State.Bool(model.CapSwitch, "on")
			}
		}
		return false
	})
}
