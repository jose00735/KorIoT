package bus

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jose00735/koriot/core/hub"
	"github.com/jose00735/koriot/core/identity"
	"github.com/jose00735/koriot/core/model"
	"github.com/jose00735/koriot/core/people"
)

// Topics (home = the hub id):
//
//	koriot/<home>/hub/status          retained: {id, name, version, online}
//	koriot/<home>/dev/<id>/state      retained: the device (capabilities, state, online)
//	koriot/<home>/dev/<id>/cmd        an order: {id, capability, action, params[, token when via a relay]}
//	koriot/<home>/dev/<id>/res        its result: {id, ok, error, by}
//
// On the home network the broker checks every login (the owner's hub token,
// or a family phone's own token) and limits each phone to the devices
// shared with it. Through a cloud relay every payload is sealed with the
// home's site key, so the relay only sees topic names and sizes.

// Relay is a free cloud MQTT broker the hub bridges to.
type Relay struct {
	Addr string `json:"addr"` // host:port; "tls://host:8883" for TLS
	User string `json:"user,omitempty"`
	Pass string `json:"pass,omitempty"`
	// API lets the hub make a login per family phone on this relay (EMQX).
	// Without it family phones don't get this relay at all.
	API *RelayAPI `json:"api,omitempty"`
}

// Settings are kept in bus.json in the hub's data folder.
type Settings struct {
	Port   int              `json:"port"`
	Site   identity.SiteKey `json:"site_key"`
	Relays []Relay          `json:"relays,omitempty"`
	// HostKeys seal what goes to and from each phone that hosts devices.
	HostKeys map[string]identity.SiteKey `json:"host_keys,omitempty"`
	// PhoneLogins are the relay logins the hub made for each family phone
	// (by host id), one per relay that has an API.
	PhoneLogins map[string][]Relay `json:"phone_logins,omitempty"`
}

// HubBus is the bus of one hub.
type HubBus struct {
	H      *hub.Hub
	People *people.Store
	Guard  *people.Guard
	Token  string // the owner's hub token
	Dir    string
	// AppKeys gives vendor app keys to the owner's devices (see appkeys.go).
	AppKeys func(vendor string) (json.RawMessage, error)

	mu       sync.Mutex
	set      Settings
	broker   *Broker
	relays   []*Client
	stop     chan struct{}
	home     string
	relayOK  map[string]bool
	bridged  bool
	nearby   map[string]Nearby
	hostSeen map[string]time.Time
	apiErr   map[string]string // relay addr → what its API last said ("" ok)
	ensured  map[string]bool   // host + relay: phone login made or checked since start
	apiMu    sync.Mutex        // one round of API work at a time
}

// LoadSettings reads (or creates) bus.json.
func LoadSettings(dir string) Settings {
	var s Settings
	if b, err := os.ReadFile(filepath.Join(dir, "bus.json")); err == nil {
		json.Unmarshal(b, &s)
	}
	if s.Port == 0 {
		s.Port = 1883
	}
	if len(s.Site.Key) != 32 {
		s.Site = identity.NewSiteKey("site-" + time.Now().Format("20060102"))
		saveSettings(dir, s)
	}
	return s
}

func saveSettings(dir string, s Settings) error {
	b, _ := json.MarshalIndent(s, "", " ")
	return os.WriteFile(filepath.Join(dir, "bus.json"), b, 0o600)
}

func (b *HubBus) prefix() string { return "koriot/" + b.home + "/" }

// Start runs the broker on the home network and the relay bridges.
func (b *HubBus) Start() error {
	b.home = b.H.Info().ID
	b.set = LoadSettings(b.Dir)
	b.stop = make(chan struct{})
	b.relayOK = map[string]bool{}
	b.apiErr, b.ensured = map[string]string{}, map[string]bool{}
	b.broker = NewBroker(b.login)
	if err := b.broker.Listen(net.JoinHostPort("", itoa(b.set.Port))); err != nil {
		return err
	}
	b.broker.Subscribe(b.prefix()+"dev/+/cmd", b.onCmd)
	info := b.H.Info()
	st, _ := json.Marshal(map[string]any{"id": info.ID, "name": info.Name, "version": info.Version, "online": true})
	b.broker.Publish(Message{Topic: b.prefix() + "hub/status", Payload: st, Retain: true})
	for _, d := range b.H.Devices() {
		b.publishDevice(d)
	}
	go b.watch()
	b.startHosting()
	b.startRelays()
	go b.apiSetup()
	go b.directLoop()
	return nil
}

// Stop closes everything.
func (b *HubBus) Stop() {
	if b.stop == nil {
		return
	}
	close(b.stop)
	b.stopHosting()
	b.broker.Close()
	b.mu.Lock()
	for _, c := range b.relays {
		c.Close()
	}
	b.mu.Unlock()
}

// Info is what the Hubs screen shows.
type Info struct {
	Port    int          `json:"port"`
	Clients int          `json:"clients"`
	Relays  []RelayState `json:"relays"`
	SiteKID string       `json:"site_kid"`
}

// RelayState is one relay's connection.
type RelayState struct {
	Addr      string    `json:"addr"`
	User      string    `json:"user,omitempty"`
	Connected bool      `json:"connected"`
	API       *APIState `json:"api,omitempty"`
}

// APIState is how a relay's API is doing (never the secret).
type APIState struct {
	URL    string `json:"url"`
	AppID  string `json:"app_id"`
	OK     bool   `json:"ok"`
	Error  string `json:"error,omitempty"`
	Phones int    `json:"phones"` // family phones with their own login there
}

// State reports the bus for the UI.
func (b *HubBus) State() Info {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := Info{Port: b.set.Port, SiteKID: b.set.Site.ID, Relays: []RelayState{}}
	if b.broker != nil {
		out.Clients = b.broker.Clients()
	}
	for _, r := range b.set.Relays {
		rs := RelayState{Addr: r.Addr, User: r.User, Connected: b.relayOK[r.Addr]}
		if r.API != nil {
			e, checked := b.apiErr[r.Addr]
			st := &APIState{URL: r.API.URL, AppID: r.API.AppID, OK: checked && e == "", Error: e}
			for _, ls := range b.set.PhoneLogins {
				for _, l := range ls {
					if l.Addr == r.Addr {
						st.Phones++
					}
				}
			}
			rs.API = st
		}
		out.Relays = append(out.Relays, rs)
	}
	return out
}

// SetRelays replaces the relay list and reconnects.
func (b *HubBus) SetRelays(rs []Relay) error {
	b.mu.Lock()
	for _, c := range b.relays {
		c.Close()
	}
	b.relays = nil
	// an empty password or API secret keeps the one already saved (the UI
	// never gets them back)
	for i := range rs {
		if rs[i].API != nil {
			rs[i].API.URL = NormalizeAPI(rs[i].API.URL)
			rs[i].API.AppID = strings.TrimSpace(rs[i].API.AppID)
			rs[i].API.Rotated = false
			if rs[i].API.URL == "" && rs[i].API.AppID == "" {
				rs[i].API = nil
			}
		}
		for _, old := range b.set.Relays {
			if old.Addr != rs[i].Addr {
				continue
			}
			if rs[i].Pass == "" && old.User == rs[i].User {
				rs[i].Pass = old.Pass
			}
			if rs[i].API != nil && old.API != nil && rs[i].API.AppID == old.API.AppID && rs[i].API.URL == old.API.URL {
				if rs[i].API.Secret == "" {
					rs[i].API.Secret = old.API.Secret
				}
				rs[i].API.Rotated = old.API.Rotated && rs[i].Pass == old.Pass
			}
		}
	}
	// relays that went away (or lost their API): their phone logins go too
	var gone []Relay
	for _, old := range b.set.Relays {
		keep := false
		for _, r := range rs {
			if r.Addr == old.Addr && r.API != nil {
				keep = true
			}
		}
		if !keep && old.API != nil {
			gone = append(gone, old)
		}
	}
	b.set.Relays = rs
	for _, g := range gone {
		b.dropRelayLogins(g)
	}
	err := saveSettings(b.Dir, b.set)
	b.mu.Unlock()
	b.startRelays()
	go b.apiSetup()
	return err
}

// SiteKey is shared with the home's phones (sealing through relays).
func (b *HubBus) SiteKey() identity.SiteKey { return b.set.Site }

func itoa(n int) string { return strconv.Itoa(n) }

// login: the owner (hub token) may do anything in this home; a family phone
// reads its shared devices and the hub status, and orders its shared devices.
func (b *HubBus) login(user, pass string) (string, bool, func(string) bool, func(string) bool) {
	inHome := func(t string) bool { return strings.HasPrefix(t, b.prefix()) }
	if pass == b.Token && b.Token != "" {
		return "owner", true, inHome, inHome
	}
	if b.People == nil {
		return "", false, nil, nil
	}
	who, ok := b.People.ByToken(pass)
	if !ok {
		return "", false, nil, nil
	}
	devOf := func(t string) (string, string) {
		rest := strings.TrimPrefix(t, b.prefix()+"dev/")
		if rest == t {
			return "", ""
		}
		parts := strings.SplitN(rest, "/", 2)
		if len(parts) != 2 {
			return "", ""
		}
		return parts[0], parts[1]
	}
	// a phone hosting devices reads and writes its own host topics
	ownHost := func(t string) bool {
		return who.Phone != nil && who.Phone.ID != "" && strings.HasPrefix(t, b.hostPrefix(who.Phone.ID))
	}
	read := func(t string) bool {
		if t == b.prefix()+"hub/status" || t == b.prefix()+"direct" || ownHost(t) {
			return true
		}
		d, kind := devOf(t)
		return d != "" && (kind == "state" || kind == "res") && b.Guard.Visible(who, d)
	}
	write := func(t string) bool {
		if ownHost(t) {
			return true
		}
		d, kind := devOf(t)
		return d != "" && kind == "cmd" && b.Guard.Visible(who, d)
	}
	return "tok:" + pass, true, read, write
}

// Order is what a cmd message carries.
type Order struct {
	ID         string         `json:"id"`
	Capability string         `json:"capability"`
	Action     string         `json:"action"`
	Params     map[string]any `json:"params,omitempty"`
	Token      string         `json:"token,omitempty"` // only through a relay (sealed)
}

func (b *HubBus) onCmd(m Message) {
	parts := strings.Split(strings.TrimPrefix(m.Topic, b.prefix()), "/")
	if len(parts) != 3 {
		return
	}
	dev := parts[1]
	var o Order
	if json.Unmarshal(m.Payload, &o) != nil {
		return
	}
	var who people.Who
	route := "bus-lan"
	switch {
	case m.From == "owner" || m.From == "hub":
	case strings.HasPrefix(m.From, "tok:"):
		w, ok := b.People.ByToken(strings.TrimPrefix(m.From, "tok:"))
		if !ok {
			return
		}
		who = w
	case m.From == "relay":
		route = "bus-relay"
		if o.Token == b.Token && b.Token != "" {
			break
		}
		w, ok := b.People.ByToken(o.Token)
		if !ok {
			return
		}
		who = w
	default:
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := model.Command{DeviceID: dev, Capability: o.Capability, Action: o.Action, Params: o.Params, Source: "bus"}
	var err error
	if b.Guard != nil {
		err = b.Guard.Command(ctx, who, cmd, route)
	} else {
		err = b.H.Command(ctx, cmd)
	}
	res := map[string]any{"id": o.ID, "ok": err == nil, "by": b.home}
	if err != nil {
		res["error"] = err.Error()
	}
	p, _ := json.Marshal(res)
	b.broker.Publish(Message{Topic: b.prefix() + "dev/" + dev + "/res", Payload: p})
}

func (b *HubBus) publishDevice(d model.Device) {
	p, _ := json.Marshal(d)
	b.broker.Publish(Message{Topic: b.prefix() + "dev/" + d.ID + "/state", Payload: p, Retain: true})
}

func (b *HubBus) watch() {
	ch, cancel := b.H.Subscribe()
	defer cancel()
	for {
		select {
		case <-b.stop:
			return
		case e, ok := <-ch:
			if !ok {
				return
			}
			if e.Type == model.EvPeople || e.Type == "config" || e.Type == hub.EvNetworks { // who may act directly, with which keys, seen where
				b.publishDirect()
				continue
			}
			if e.Type != model.EvDeviceState {
				continue
			}
			if d, ok := e.Data.(model.Device); ok {
				b.publishDevice(d)
			}
		}
	}
}

// ---- the bridge to the cloud relays ----

type sealedMsg struct {
	Topic  string          `json:"t"`
	Body   identity.Sealed `json:"b"`
	Retain bool            `json:"r,omitempty"`
	Origin string          `json:"o"`
}

func (b *HubBus) startRelays() {
	b.mu.Lock()
	rs := append([]Relay{}, b.set.Relays...)
	b.mu.Unlock()
	for _, r := range rs {
		r := r
		c := &Client{Addr: strings.TrimPrefix(r.Addr, "tls://"), ID: b.home + "-bridge", User: r.User, Pass: r.Pass}
		if strings.HasPrefix(r.Addr, "tls://") {
			host, _, _ := net.SplitHostPort(c.Addr)
			c.Dial = func(a string) (net.Conn, error) {
				return tls.DialWithDialer(&net.Dialer{Timeout: 10 * time.Second}, "tcp", a, &tls.Config{ServerName: host})
			}
		}
		c.OnState = func(on bool, _ error) {
			b.mu.Lock()
			was := b.relayOK[r.Addr]
			b.relayOK[r.Addr] = on
			b.mu.Unlock()
			if on && !was { // a (re)connected relay gets what phones away from home need
				go b.announceAll()
				go b.publishDirect()
			}
		}
		// relay → home: open, drop our own echoes, deliver locally
		c.Subscribe(b.prefix()+"#", func(m Message) {
			if b.hostTopic(m.Topic) { // a phone's own messages: sealed with its host key, delivered as they are
				var hm HostMsg
				if json.Unmarshal(m.Payload, &hm) != nil || hm.Origin == "hub" {
					return
				}
				b.broker.Publish(Message{Topic: m.Topic, Payload: m.Payload, Retain: m.Retain, From: "relay"})
				return
			}
			var sm sealedMsg
			if json.Unmarshal(m.Payload, &sm) != nil || sm.Origin == b.home {
				return
			}
			p, err := b.set.Site.Open(sm.Body)
			if err != nil {
				return
			}
			b.broker.Publish(Message{Topic: sm.Topic, Payload: p, Retain: sm.Retain, From: "relay"})
		})
		c.Start()
		b.mu.Lock()
		b.relays = append(b.relays, c)
		b.mu.Unlock()
	}
	b.mu.Lock()
	first := len(rs) > 0 && !b.bridged
	if first {
		b.bridged = true
	}
	b.mu.Unlock()
	if first {
		// home → relays: everything the hub publishes, sealed (not what came from a relay)
		b.broker.Subscribe(b.prefix()+"#", func(m Message) {
			if m.From == "relay" || strings.HasSuffix(m.Topic, "/cmd") {
				return
			}
			if b.hostTopic(m.Topic) { // already sealed for that phone
				b.mu.Lock()
				cs := append([]*Client{}, b.relays...)
				b.mu.Unlock()
				for _, c := range cs {
					c.Publish(Message{Topic: m.Topic, Payload: m.Payload, Retain: m.Retain})
				}
				return
			}
			body, err := b.set.Site.Seal(m.Payload)
			if err != nil {
				return
			}
			p, _ := json.Marshal(sealedMsg{Topic: m.Topic, Body: body, Retain: m.Retain, Origin: b.home})
			b.mu.Lock()
			cs := append([]*Client{}, b.relays...)
			b.mu.Unlock()
			for _, c := range cs {
				c.Publish(Message{Topic: m.Topic, Payload: p, Retain: m.Retain})
			}
		})
	}
}
