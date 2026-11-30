package bus

import (
	"context"
	"encoding/json"
	"github.com/jose00735/koriot/core/verbose"
	"time"

	"github.com/jose00735/koriot/core/actlog"
	"github.com/jose00735/koriot/core/grants"
	"github.com/jose00735/koriot/core/model"
	"github.com/jose00735/koriot/core/store"
)

// Direct control: a family phone whose permission has "direct" ticked
// controls those devices itself when it is on their network, like the vendor
// app, and reports each order to the hub for the activity log.
//
// The hub publishes, every few minutes and whenever people or devices change:
//   - to each family phone, on koriot/<home>/host/<phone>/direct (retained,
//     sealed with that phone's host key): the devices it may control
//     directly, with their local keys, the allowed actions and hours, and an
//     expiry;
//   - to the whole home, on koriot/<home>/direct (retained, sealed with the
//     home key on the relays): who may act directly on which devices, no keys.
//
// A phone acts directly only while its list is fresh. A person removed, or
// with "direct" unticked, gets an empty list at once.

// DirectValid is how long a phone may use its list without hearing from the
// hub again (direct control keeps working with the hub off for that long).
const DirectValid = 24 * time.Hour

const directEvery = 10 * time.Minute

type (
	// DirectDevice is one device a phone may control itself.
	DirectDevice struct {
		Config store.DeviceConfig `json:"config"` // with its local key
		Allow  []string           `json:"allow"`
		Hours  *grants.Hours      `json:"hours,omitempty"`
		// Relay: may the hub pass on this person's orders when the phone is away
		// (allow, ask, deny), so the phone can tell them before sending.
		Relay string `json:"relay"`
		// Networks: where the device was seen, so the phone knows at once
		// whether it is on the device's Wi-Fi.
		Networks []model.Seen `json:"networks,omitempty"`
	}
	// DirectList is what one phone may control itself.
	DirectList struct {
		User    string         `json:"user"`
		Devices []DirectDevice `json:"devices"`
		Time    int64          `json:"time"`
		Expires int64          `json:"expires"`
	}
	// DirectUser is one person in the home-wide list.
	DirectUser struct {
		User    string   `json:"user"`
		Name    string   `json:"name"`
		Phones  []string `json:"phones"`
		Devices []string `json:"devices"`
	}
	// DirectUsers is the home-wide list (no keys).
	DirectUsers struct {
		Users   []DirectUser `json:"users"`
		Time    int64        `json:"time"`
		Expires int64        `json:"expires"`
	}
	// DirectDone is a phone's report of an order it carried out itself.
	DirectDone struct {
		Order  actlog.Order  `json:"order"`
		Result actlog.Result `json:"result"`
		Net    model.WiFi    `json:"net"` // the phone's Wi-Fi when it did it
	}
)

// Grants for direct control.
func directDevices(p []grants.Grant, cfg store.Config) []DirectDevice {
	var out []DirectDevice
	seen := map[string]bool{}
	for _, g := range p {
		if !g.Direct || g.Quota != nil { // time limits are counted by the hub: those go through it
			continue
		}
		for _, d := range cfg.Devices {
			if d.Disabled || seen[d.ID] {
				continue
			}
			covered := false
			for _, id := range g.Devices {
				covered = covered || id == d.ID
			}
			for _, rm := range g.Rooms {
				covered = covered || (rm != "" && rm == d.Room)
			}
			if covered {
				seen[d.ID] = true
				out = append(out, DirectDevice{Config: d, Allow: g.Allow, Hours: g.Hours, Relay: g.RelayMode()})
			}
		}
	}
	return out
}

// publishDirect sends every phone its direct list and the home its users list.
func (b *HubBus) publishDirect() {
	if b.People == nil {
		return
	}
	cfg := b.H.Config()
	now := time.Now()
	exp := now.Add(DirectValid).Unix()
	all := DirectUsers{Users: []DirectUser{}, Time: now.Unix(), Expires: exp}
	sent := map[string]bool{}
	for _, p := range b.People.List() {
		if p.Role == "owner" {
			continue
		}
		ds := directDevices(p.Grants, cfg)
		if len(ds) == 0 {
			continue
		}
		for i := range ds {
			if d, ok := b.H.Device(ds[i].Config.ID); ok {
				ds[i].Networks = d.Networks
			}
		}
		u := DirectUser{User: p.ID, Name: p.Name}
		for _, d := range ds {
			u.Devices = append(u.Devices, d.Config.ID)
		}
		for _, ph := range p.Phones {
			u.Phones = append(u.Phones, ph.ID)
			b.toHost(ph.ID, "direct", DirectList{User: p.ID, Devices: ds, Time: now.Unix(), Expires: exp}, true)
			sent[ph.ID] = true
		}
		all.Users = append(all.Users, u)
	}
	// everyone else who ever got one: an empty list (they drop the keys)
	b.mu.Lock()
	var others []string
	for h := range b.set.HostKeys {
		if !sent[h] {
			others = append(others, h)
		}
	}
	b.mu.Unlock()
	for _, h := range others {
		b.toHost(h, "direct", DirectList{Devices: []DirectDevice{}, Time: now.Unix(), Expires: exp}, true)
	}
	data, _ := json.Marshal(all)
	b.broker.Publish(Message{Topic: b.prefix() + "direct", Payload: data, Retain: true, From: "hub"})
	verbose.Logf(verbose.Process, "direct lists sent: %d person(s) may control devices directly, %d other phone(s) got an empty list", len(all.Users), len(others))
}

func (b *HubBus) directLoop() {
	t := time.NewTicker(directEvery)
	defer t.Stop()
	b.publishDirect()
	for {
		select {
		case <-b.stop:
			return
		case <-t.C:
			b.publishDirect()
		}
	}
}

// onDirectDone logs what a phone did itself, if it was allowed to.
func (b *HubBus) onDirectDone(host string, d DirectDone) {
	if b.People == nil {
		return
	}
	var user string
	var gs []grants.Grant
	for _, p := range b.People.List() {
		for _, ph := range p.Phones {
			if ph.ID == host {
				user, gs = p.ID, p.Grants
			}
		}
	}
	if user == "" || d.Order.Device == "" {
		return
	}
	room := ""
	for _, dc := range b.H.Config().Devices {
		if dc.ID == d.Order.Device {
			room = dc.Room
		}
	}
	dec := grants.Check(gs, grants.Request{User: user, Device: d.Order.Device, Room: room, Capability: d.Order.Capability,
		Action: d.Order.Action, Time: time.Unix(d.Order.TS, 0), Direct: true}, nil)
	d.Order.User, d.Order.Peer, d.Order.Exec = user, host, "self"
	d.Result.By = host
	if d.Result.Route == "" {
		d.Result.Route = "direct-lan"
	}
	verbose.Logf(verbose.Process, "%s did %s.%s on %s directly (%s): %s", host, d.Order.Capability, d.Order.Action, d.Order.Device, d.Net.Label(), d.Result.Result)
	if !dec.OK {
		d.Result.Result = "reported by a phone not allowed to act directly: " + dec.Reason
	} else if d.Result.Result == "ok" {
		b.H.Saw(d.Order.Device, d.Net, host) // the device is on that phone's Wi-Fi
	}
	if b.Guard != nil && b.Guard.Log != nil {
		b.Guard.Log.AddOrder(d.Order)
		b.Guard.Log.AddResult(d.Result)
	}
	go func() { // the hub's view of the device catches up
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		b.H.Refresh(ctx, d.Order.Device)
	}()
	b.H.Emit(model.Event{Type: "activity", DeviceID: d.Order.Device, Time: time.Now()})
}
