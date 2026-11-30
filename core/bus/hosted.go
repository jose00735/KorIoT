package bus

// Hosted devices: a phone near a device reaches it for the hub. A family
// member's phone in another house (or the owner's phone) runs the device's
// driver itself; the hub sends it raw writes over the bus and gets the
// device's raw state back, so for the hub a hosted device is just another
// device, reached through the "hosted" driver.
//
// Topics, under koriot/<home>/host/<host>/ (host = the phone's id):
//
//	config               hub → phone, retained: the devices it hosts (with their keys)
//	nearby               phone → hub, retained: what the phone sees (Wi-Fi, Bluetooth)
//	dev/<id>/write       hub → phone: {id, raw} or {id, refresh}
//	dev/<id>/done        phone → hub: {id, err}
//	dev/<id>/raw         phone → hub: the device's raw values
//	dev/<id>/online      phone → hub, retained: {online, err}
//
// Every payload is sealed with that phone's host key (AES-256-GCM), on the
// home network and through the cloud relays alike: a relay, or another
// phone, can't read the device keys or the orders.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/jose00735/koriot/core/verbose"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jose00735/koriot/core/driver"
	"github.com/jose00735/koriot/core/identity"
	"github.com/jose00735/koriot/core/model"
	"github.com/jose00735/koriot/core/plugin"
	"github.com/jose00735/koriot/core/store"
)

// HostMsg wraps every host payload.
type HostMsg struct {
	Origin string          `json:"o"` // "hub" or the host id
	Body   identity.Sealed `json:"b"`
}

// SealHost seals v for a host topic.
func SealHost(k identity.SiteKey, origin string, v any) ([]byte, error) {
	plain, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	s, err := k.Seal(plain)
	if err != nil {
		return nil, err
	}
	return json.Marshal(HostMsg{Origin: origin, Body: s})
}

// OpenHost opens a host payload into v; it returns the origin.
func OpenHost(k identity.SiteKey, payload []byte, v any) (string, error) {
	var m HostMsg
	if err := json.Unmarshal(payload, &m); err != nil {
		return "", err
	}
	p, err := k.Open(m.Body)
	if err != nil {
		return "", err
	}
	return m.Origin, json.Unmarshal(p, v)
}

// The messages.
type (
	HostConfig struct {
		Devices []store.DeviceConfig `json:"devices"`
		Time    int64                `json:"time"`
	}
	HostWrite struct {
		ID      string     `json:"id"`
		Raw     plugin.Raw `json:"raw,omitempty"`
		Refresh bool       `json:"refresh,omitempty"`
	}
	HostDone struct {
		ID  string `json:"id"`
		Err string `json:"err,omitempty"`
	}
	HostOnline struct {
		Online bool   `json:"online"`
		Err    string `json:"err,omitempty"`
	}
	// Nearby is what a phone reports it can reach.
	Nearby struct {
		Host   string           `json:"host"`
		Name   string           `json:"name"`             // the phone's name
		Person string           `json:"person,omitempty"` // filled by the hub
		Time   int64            `json:"time"`
		WiFi   []map[string]any `json:"wifi"` // Tuya devices found on its Wi-Fi
		BT     []map[string]any `json:"bt"`   // paired Bluetooth devices
		Hosted []string         `json:"hosted,omitempty"`
		Seen   int64            `json:"seen,omitempty"` // when the hub got it
		Net    model.WiFi       `json:"net"`            // the phone's Wi-Fi then
	}
	// Hosting is what a phone needs to host devices: its key and the relays.
	Hosting struct {
		Host   string           `json:"host"`
		Home   string           `json:"home"`
		Key    identity.SiteKey `json:"key"`
		Relays []Relay          `json:"relays,omitempty"`
		Port   int              `json:"port"`
		// Notes say why a relay was left out (no API key, the API failing).
		Notes []string `json:"notes,omitempty"`
	}
)

// ---- the hub side: the "hosted" driver ----

var (
	hmu    sync.Mutex
	active *HubBus
	hconns = map[string]*hostedConn{} // host + "/" + device
)

func init() { driver.Register(hostedDriver{}) }

type hostedDriver struct{}

func (hostedDriver) Name() string { return "hosted" }

func (hostedDriver) Open(ctx context.Context, t driver.Target, m *plugin.Manifest, cb driver.Callbacks) (driver.Conn, error) {
	if t.Host == "" {
		return nil, errors.New("hosted device without a host phone")
	}
	c := &hostedConn{host: t.Host, dev: t.DeviceID, cb: cb, waits: map[string]chan string{}}
	hmu.Lock()
	hconns[t.Host+"/"+t.DeviceID] = c
	b := active
	hmu.Unlock()
	if b == nil {
		c.online(false, errors.New("the hub's bus is off: turn on Hubs › Let Phones Connect so the phone can reach the device"))
	} else {
		go b.announce(t.Host)
	}
	return c, nil
}

type hostedConn struct {
	host, dev string
	cb        driver.Callbacks
	on        bool
	mu        sync.Mutex
	waits     map[string]chan string
	seq       int
}

func (c *hostedConn) online(on bool, err error) {
	c.mu.Lock()
	c.on = on
	c.mu.Unlock()
	if c.cb.Online != nil {
		c.cb.Online(on, err)
	}
}

func (c *hostedConn) send(w HostWrite) error {
	hmu.Lock()
	b := active
	hmu.Unlock()
	if b == nil {
		return errors.New("the hub's bus is off: turn on Hubs › Let Phones Connect")
	}
	return b.toHost(c.host, "dev/"+c.dev+"/write", w, false)
}

func (c *hostedConn) Write(ctx context.Context, raw plugin.Raw) error {
	c.mu.Lock()
	c.seq++
	id := fmt.Sprintf("w%d-%d", time.Now().UnixNano()%1e9, c.seq)
	ch := make(chan string, 1)
	c.waits[id] = ch
	c.mu.Unlock()
	defer func() { c.mu.Lock(); delete(c.waits, id); c.mu.Unlock() }()
	if err := c.send(HostWrite{ID: id, Raw: raw}); err != nil {
		return err
	}
	select {
	case e := <-ch:
		if e != "" {
			return errors.New(e)
		}
		return nil
	case <-time.After(15 * time.Second):
		return errors.New("the phone that reaches this device didn't answer: is it on, with KorIoT open and internet?")
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *hostedConn) Refresh(ctx context.Context) error {
	return c.send(HostWrite{ID: "r", Refresh: true})
}

func (c *hostedConn) Close() error {
	hmu.Lock()
	if hconns[c.host+"/"+c.dev] == c {
		delete(hconns, c.host+"/"+c.dev)
	}
	b := active
	hmu.Unlock()
	if b != nil {
		go b.announce(c.host)
	}
	return nil
}

// ---- the hub's bus: keys, config, nearby reports ----

func (b *HubBus) hostPrefix(host string) string { return b.prefix() + "host/" + host + "/" }

// HostKey returns (making it on first use) the key of a host.
func (b *HubBus) HostKey(host string) identity.SiteKey {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.set.HostKeys == nil {
		b.set.HostKeys = map[string]identity.SiteKey{}
	}
	k, ok := b.set.HostKeys[host]
	if !ok {
		k = identity.NewSiteKey("host-" + host)
		b.set.HostKeys[host] = k
		saveSettings(b.Dir, b.set)
	}
	return k
}

// HostingFor is what a phone gets to host devices (key, relays).
func (b *HubBus) HostingFor(host string) Hosting {
	k := b.HostKey(host)
	b.mu.Lock()
	defer b.mu.Unlock()
	return Hosting{Host: host, Home: b.home, Key: k, Relays: append([]Relay(nil), b.set.Relays...), Port: b.set.Port}
}

func (b *HubBus) toHost(host, sub string, v any, retain bool) error {
	p, err := SealHost(b.HostKey(host), "hub", v)
	if err != nil {
		return err
	}
	b.broker.Publish(Message{Topic: b.hostPrefix(host) + sub, Payload: p, Retain: retain, From: "hub"})
	return nil
}

// announce publishes a host's config: the devices it reaches, with keys.
func (b *HubBus) announce(host string) {
	var ds []store.DeviceConfig
	for _, d := range b.H.Config().Devices {
		if d.Host == host && !d.Disabled {
			ds = append(ds, d)
		}
	}
	b.toHost(host, "config", HostConfig{Devices: ds, Time: time.Now().Unix()}, true)
}

func (b *HubBus) startHosting() {
	hmu.Lock()
	active = b
	hmu.Unlock()
	b.broker.Subscribe(b.prefix()+"host/+/#", b.onHost)
	b.announceAll()
	go b.watchHosts()
}

// watchHosts marks a phone's devices offline when the phone has been silent
// for 3 minutes (it says it's alive every minute).
func (b *HubBus) watchHosts() {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-b.stop:
			return
		case <-t.C:
		}
		hmu.Lock()
		conns := make([]*hostedConn, 0, len(hconns))
		for _, c := range hconns {
			conns = append(conns, c)
		}
		hmu.Unlock()
		for _, c := range conns {
			b.mu.Lock()
			seen := b.hostSeen[c.host]
			b.mu.Unlock()
			c.mu.Lock()
			on := c.on
			c.mu.Unlock()
			if on && time.Since(seen) > 3*time.Minute {
				c.online(false, fmt.Errorf("the phone that reaches this device hasn't been heard from since %s", seen.Format("15:04")))
			}
		}
	}
}

// announceAll publishes every host's config again.
func (b *HubBus) announceAll() {
	hmu.Lock()
	conns := make([]*hostedConn, 0, len(hconns))
	for _, c := range hconns {
		conns = append(conns, c)
	}
	hmu.Unlock()
	hosts := map[string]bool{}
	for _, d := range b.H.Config().Devices {
		if d.Host != "" {
			hosts[d.Host] = true
		}
	}
	for _, c := range conns {
		hosts[c.host] = true
	}
	for h := range hosts {
		b.announce(h)
	}
}

func (b *HubBus) stopHosting() {
	hmu.Lock()
	if active == b {
		active = nil
	}
	conns := make([]*hostedConn, 0, len(hconns))
	for _, c := range hconns {
		conns = append(conns, c)
	}
	hmu.Unlock()
	for _, c := range conns {
		c.online(false, errors.New("the hub's bus stopped"))
	}
}

// onHost takes what the phones publish.
func (b *HubBus) onHost(m Message) {
	rest := strings.TrimPrefix(m.Topic, b.prefix()+"host/")
	parts := strings.Split(rest, "/")
	if len(parts) < 2 {
		return
	}
	host := parts[0]
	b.mu.Lock()
	k, known := b.set.HostKeys[host]
	b.mu.Unlock()
	if !known {
		return
	}
	var probe HostMsg
	if json.Unmarshal(m.Payload, &probe) != nil || probe.Origin != host {
		return // the hub's own messages to the phone
	}
	b.mu.Lock()
	if b.hostSeen == nil {
		b.hostSeen = map[string]time.Time{}
	}
	b.hostSeen[host] = time.Now()
	b.mu.Unlock()
	if len(parts) == 2 && parts[1] == "alive" {
		return
	}
	switch {
	case len(parts) == 3 && parts[1] == "appkeys" && parts[2] == "req":
		var q keysReq
		if o, err := OpenHost(k, m.Payload, &q); err == nil && o == host {
			go b.onKeysReq(host, q)
		}
	case len(parts) == 3 && parts[1] == "direct" && parts[2] == "done":
		var d DirectDone
		if o, err := OpenHost(k, m.Payload, &d); err == nil && o == host {
			b.onDirectDone(host, d)
		}
	case len(parts) == 2 && parts[1] == "nearby":
		var n Nearby
		if o, err := OpenHost(k, m.Payload, &n); err != nil || o != host {
			return
		}
		n.Host, n.Seen = host, time.Now().Unix()
		b.mu.Lock()
		if b.nearby == nil {
			b.nearby = map[string]Nearby{}
		}
		b.nearby[host] = n
		b.mu.Unlock()
		verbose.Logf(verbose.Process, "%s reports %d Wi-Fi and %d Bluetooth device(s) nearby, on %s", host, len(n.WiFi), len(n.BT), n.Net.Label())
		if n.Net.Known() { // the configured devices it found are on the phone's Wi-Fi
			for _, f := range n.WiFi {
				gw, _ := f["gwId"].(string)
				for _, dc := range b.H.Config().Devices {
					if gw != "" && dc.RemoteID == gw {
						b.H.Saw(dc.ID, n.Net, host)
					}
				}
			}
		}
	case len(parts) == 4 && parts[1] == "dev":
		hmu.Lock()
		c := hconns[host+"/"+parts[2]]
		hmu.Unlock()
		if c == nil {
			return
		}
		switch parts[3] {
		case "raw":
			var raw plugin.Raw
			if o, err := OpenHost(k, m.Payload, &raw); err == nil && o == host && c.cb.Update != nil {
				c.cb.Update(raw)
			}
		case "online":
			var on HostOnline
			if o, err := OpenHost(k, m.Payload, &on); err == nil && o == host {
				var e error
				if on.Err != "" {
					e = errors.New(on.Err)
				}
				c.online(on.Online, e)
			}
		case "done":
			var d HostDone
			if o, err := OpenHost(k, m.Payload, &d); err == nil && o == host {
				c.mu.Lock()
				ch := c.waits[d.ID]
				c.mu.Unlock()
				if ch != nil {
					select {
					case ch <- d.Err:
					default:
					}
				}
			}
		}
	}
}

// NearbyReports lists what each phone last reported, newest first.
func (b *HubBus) NearbyReports() []Nearby {
	b.mu.Lock()
	out := make([]Nearby, 0, len(b.nearby))
	for _, n := range b.nearby {
		out = append(out, n)
	}
	b.mu.Unlock()
	sort.Slice(out, func(i, j int) bool { return out[i].Seen > out[j].Seen })
	return out
}

// hostTopic tells whether a topic belongs to a host (its own messages pass
// the relay bridge sealed with the host key, not the site key).
func (b *HubBus) hostTopic(t string) bool { return strings.HasPrefix(t, b.prefix()+"host/") }
