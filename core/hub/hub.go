// Package hub wires the core together: config, plugins, driver connections,
// device state, history, automations and events. The same hub runs on the PC,
// on the Raspberry Pi (korhub) and, later, on Android.
package hub

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jose00735/koriot/core/automation"
	"github.com/jose00735/koriot/core/driver"
	"github.com/jose00735/koriot/core/driver/tuya"
	"github.com/jose00735/koriot/core/energy"
	"github.com/jose00735/koriot/core/history"
	"github.com/jose00735/koriot/core/model"
	"github.com/jose00735/koriot/core/netlog"
	"github.com/jose00735/koriot/core/plugin"
	"github.com/jose00735/koriot/core/store"

	_ "github.com/jose00735/koriot/core/driver/ewelink" // drivers register themselves
	_ "github.com/jose00735/koriot/core/driver/samsungspp"
	_ "github.com/jose00735/koriot/core/driver/sim"
)

// Version of the core.
const Version = "0.19.0"

// Options configure a hub.
type Options struct {
	DataDir string                      // config.json and history/ live here
	Plugins map[string]*plugin.Manifest // loaded plugins
	ID      string                      // hub id
	Name    string                      // e.g. "This PC", "Raspberry Pi"
	Role    string                      // "leader" or "standby" (connections closed; a remote hub leads)
	Logf    func(format string, a ...any)
	// WiFi tells which network the hub is on (wifinet.Current); nil: unknown.
	WiFi func(ctx context.Context) (model.WiFi, error)
}

// Info describes a running hub.
type Info struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Version   string    `json:"version"`
	Role      string    `json:"role"`
	Platform  string    `json:"platform"`
	StartedAt time.Time `json:"started_at"`
	Drivers   []string  `json:"drivers"`
	// Net is the network the hub is on (Wi-Fi name and access point, subnet).
	Net *model.WiFi `json:"net,omitempty"`
}

type devRT struct {
	since   time.Time // when it was opened or last changed online state
	cfg     store.DeviceConfig
	m       *plugin.Manifest
	conn    driver.Conn
	dev     model.Device
	route   string
	lastErr string
	raw     plugin.Raw // every raw value the device has reported, merged
}

// Hub is a running home.
type Hub struct {
	net     *netlog.Log
	opts    Options
	info    Info
	store   *store.Store
	hist    *history.Recorder
	rules   *automation.Runner
	ctx     context.Context
	cancel  context.CancelFunc
	mu      sync.RWMutex
	devs    map[string]*devRT
	alerts  []model.Alert
	subs    map[int]chan model.Event
	nextSub int
	wg      sync.WaitGroup
	kick    chan struct{}
	book    *netBook   // where devices were seen
	here    model.WiFi // the network the hub is on
}

// New opens the hub's data directory.
func New(o Options) (*Hub, error) {
	if o.Logf == nil {
		o.Logf = func(string, ...any) {}
	}
	if o.Role == "" {
		o.Role = "leader"
	}
	st, err := store.Open(filepath.Join(o.DataDir, "config.json"))
	if err != nil {
		return nil, err
	}
	hr, err := history.New(filepath.Join(o.DataDir, "history"))
	if err != nil {
		return nil, err
	}
	h := &Hub{opts: o, store: st, hist: hr, devs: map[string]*devRT{}, subs: map[int]chan model.Event{}, kick: make(chan struct{}, 1), book: openBook(o.DataDir)}
	h.net = &netlog.Log{
		OnTrace: func(t netlog.Trace) {
			h.publish(model.Event{Type: model.EvTrace, DeviceID: t.Device, Time: t.Time, Data: t})
		},
		OnPacket: func(p netlog.Packet) {
			h.publish(model.Event{Type: model.EvPacket, DeviceID: p.Device, Time: p.Time, Data: p})
		},
	}
	h.info = Info{ID: o.ID, Name: o.Name, Version: Version, Role: o.Role, Platform: runtime.GOOS + "/" + runtime.GOARCH,
		StartedAt: time.Now().UTC(), Drivers: driver.Names()}
	h.rules = automation.New(env{h})
	return h, nil
}

// Start opens every device and starts the background loops.
func (h *Hub) Start() {
	h.ctx, h.cancel = context.WithCancel(context.Background())
	h.reconcile()
	h.wg.Add(3)
	go h.loop()
	go h.discoverLoop()
	go h.netLoop()
	h.hist.Prune(time.Now())
	h.kickDiscovery()
}

// Stop closes devices and writes pending history.
func (h *Hub) Stop() {
	if h.cancel != nil {
		h.cancel()
	}
	h.wg.Wait()
	h.mu.Lock()
	for _, d := range h.devs {
		if d.conn != nil {
			d.conn.Close()
		}
	}
	h.devs = map[string]*devRT{}
	h.mu.Unlock()
	h.hist.Tick(time.Now())
	if err := h.hist.Flush(); err != nil {
		h.opts.Logf("history: %v", err)
	}
}

func (h *Hub) loop() {
	defer h.wg.Done()
	rules := time.NewTicker(15 * time.Second)
	minute := time.NewTicker(time.Minute)
	flush := time.NewTicker(5 * time.Minute)
	daily := time.NewTicker(24 * time.Hour)
	defer rules.Stop()
	defer minute.Stop()
	defer flush.Stop()
	defer daily.Stop()
	for {
		select {
		case <-h.ctx.Done():
			return
		case now := <-rules.C:
			if h.Role() == "leader" {
				h.rules.Tick(h.ctx, now)
			}
		case now := <-minute.C:
			h.hist.Tick(now)
		case <-flush.C:
			if err := h.hist.Flush(); err != nil {
				h.opts.Logf("history: %v", err)
			}
		case now := <-daily.C:
			h.hist.Prune(now)
		}
	}
}

// Info returns the hub description.
func (h *Hub) Info() Info {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.info
}

// Role is "leader" or "standby".
func (h *Hub) Role() string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.info.Role
}

// SetRole switches between leading (devices connected) and standby (a remote
// hub leads; this one keeps its config but closes its connections).
func (h *Hub) SetRole(role string) {
	h.mu.Lock()
	h.info.Role = role
	h.mu.Unlock()
	h.reconcile()
	h.publish(model.Event{Type: "hub.role", Time: time.Now(), Data: role})
}

// Config returns the configuration.
func (h *Hub) Config() store.Config { return h.store.Get() }

// UpdateConfig applies fn on top of version base (0 = no check) and reconnects devices that changed.
func (h *Hub) UpdateConfig(base int64, by string, fn func(*store.Config) error) (store.Config, error) {
	c, err := h.store.Update(base, by, func(c *store.Config) error {
		for _, d := range c.Devices {
			if _, ok := h.opts.Plugins[d.Plugin]; !ok {
				return fmt.Errorf("device %q: no plugin %q in this hub", d.Name, d.Plugin)
			}
		}
		return fn(c)
	})
	if err != nil {
		return c, err
	}
	h.reconcile()
	h.kickDiscovery()
	h.publish(model.Event{Type: "config", Time: time.Now(), Data: c.Version})
	return c, nil
}

// ReplaceConfig installs a whole config (deploy from the PC, mirroring a leader).
func (h *Hub) ReplaceConfig(c store.Config, by string) (store.Config, error) {
	cur := h.store.Get()
	keepKeys(&c, cur)
	out, err := h.store.Replace(c, by)
	if err != nil {
		return out, err
	}
	h.reconcile()
	h.publish(model.Event{Type: "config", Time: time.Now(), Data: out.Version})
	return out, nil
}

// keepKeys restores keys a client sent back masked.
func keepKeys(c *store.Config, cur store.Config) {
	for i, d := range c.Devices {
		if d.Key == "••••" {
			if old, ok := cur.Device(d.ID); ok {
				c.Devices[i].Key = old.Key
			} else {
				c.Devices[i].Key = ""
			}
		}
	}
}

// MergeMaskedKeys is keepKeys for API callers editing a redacted config.
func (h *Hub) MergeMaskedKeys(c *store.Config) { keepKeys(c, h.store.Get()) }

// reconcile opens, closes and reopens connections to match the config and role.
func (h *Hub) reconcile() {
	if h.ctx == nil { // not started yet
		return
	}
	cfg := h.store.Get()
	want := map[string]store.DeviceConfig{}
	if h.Role() == "leader" {
		for _, d := range cfg.Devices {
			if !d.Disabled {
				want[d.ID] = d
			}
		}
	}
	h.mu.Lock()
	var toOpen []store.DeviceConfig
	for id, rt := range h.devs {
		w, ok := want[id]
		if !ok || !sameConn(w, rt.cfg) {
			if rt.conn != nil {
				rt.conn.Close()
			}
			delete(h.devs, id)
			if ok {
				toOpen = append(toOpen, w)
			}
			continue
		}
		rt.cfg = w // name/room changes need no reconnect
		rt.dev.Name, rt.dev.Room = w.Name, w.Room
	}
	for id, w := range want {
		if _, ok := h.devs[id]; !ok && !contains(toOpen, id) {
			toOpen = append(toOpen, w)
		}
	}
	h.mu.Unlock()
	for _, d := range toOpen {
		h.open(d)
	}
}

func contains(list []store.DeviceConfig, id string) bool {
	for _, d := range list {
		if d.ID == id {
			return true
		}
	}
	return false
}

func sameConn(a, b store.DeviceConfig) bool {
	if a.Plugin != b.Plugin || a.Address != b.Address || a.RemoteID != b.RemoteID || a.Key != b.Key || a.Version != b.Version || a.Host != b.Host || len(a.Options) != len(b.Options) {
		return false
	}
	for k, v := range a.Options {
		if b.Options[k] != v {
			return false
		}
	}
	return true
}

// DriverFor picks the route and driver a plugin is reached by: its local
// route when it has one, else the first route it lists.
func DriverFor(m *plugin.Manifest) (route, family string) {
	routes := m.RouteDrivers()
	route, family = "local", routes["local"]
	if family == "" {
		for _, r := range plugin.Routes {
			if routes[r] != "" {
				return r, routes[r]
			}
		}
	}
	return route, family
}

func (h *Hub) open(dc store.DeviceConfig) {
	m := h.opts.Plugins[dc.Plugin]
	rt := &devRT{cfg: dc, m: m, since: time.Now()}
	rt.dev = model.Device{ID: dc.ID, Name: dc.Name, Room: dc.Room, Plugin: dc.Plugin, State: model.State{}, Meta: map[string]string{}}
	if m == nil {
		rt.lastErr = "no plugin " + dc.Plugin
		h.mu.Lock()
		h.devs[dc.ID] = rt
		h.mu.Unlock()
		return
	}
	rt.dev.Kind, rt.dev.Driver, rt.dev.Capabilities = m.Kind, m.Driver, m.CapabilityTypes()
	rt.dev.Demo = m.Driver == "sim"
	route, family := DriverFor(m)
	if dc.Host != "" { // a phone near the device reaches it; orders go over the bus
		route, family = "host", "hosted"
		rt.dev.Meta["host"] = dc.Host
	}
	rt.route = route
	rt.dev.Meta["route"] = route
	h.mu.Lock()
	h.devs[dc.ID] = rt
	h.mu.Unlock()
	drv, err := driver.Get(family)
	if err != nil {
		h.setErr(dc.ID, err.Error())
		return
	}
	id := dc.ID
	conn, err := drv.Open(h.ctx, driver.Target{DeviceID: id, Address: dc.Address, RemoteID: dc.RemoteID, Key: dc.Key,
		Version: dc.Version, Options: dc.Options, Host: dc.Host}, m, driver.Callbacks{
		Update: func(raw plugin.Raw) { h.onRaw(id, rt, raw) },
		Online: func(on bool, err error) { h.onOnline(id, rt, on, err) },
		Log:    func(f string, a ...any) { h.opts.Logf("%s: %s", dc.Name, fmt.Sprintf(f, a...)) },
		Trace: func(t netlog.Trace) {
			t.Device, t.Name = id, dc.Name
			h.net.AddTrace(t)
		},
		Packet: func(p netlog.Packet) {
			p.Device = id
			h.net.AddPacket(p)
		},
		Hourly: func(he driver.HourlyEnergy) {
			if err := h.hist.SetHours(id, he.Newest, he.KWh); err != nil {
				h.opts.Logf("%s: energy history: %v", dc.Name, err)
			}
		},
	})
	if err != nil {
		h.setErr(dc.ID, err.Error())
		return
	}
	h.mu.Lock()
	if h.devs[id] == rt {
		rt.conn = conn
	} else {
		conn.Close() // replaced meanwhile
	}
	h.mu.Unlock()
}

func (h *Hub) setErr(id, msg string) {
	h.mu.Lock()
	rt := h.devs[id]
	if rt != nil {
		rt.lastErr = msg
		rt.dev.Online = false
	}
	h.mu.Unlock()
	if rt != nil {
		h.opts.Logf("%s: %s", rt.cfg.Name, msg)
		h.publishDevice(id)
	}
}

func (h *Hub) onOnline(id string, rt *devRT, on bool, err error) {
	h.mu.Lock()
	if h.devs[id] != rt {
		h.mu.Unlock()
		return
	}
	if rt.dev.Online != on {
		rt.since = time.Now()
	}
	rt.dev.Online = on
	if err != nil {
		rt.lastErr = err.Error()
	} else if on {
		rt.lastErr = ""
	}
	here, local := h.here, rt.route == "local"
	h.mu.Unlock()
	if on && local && here.Known() && h.book.saw(id, here, "hub", time.Now()) { // reached on the hub's own network
		h.publish(model.Event{Type: EvNetworks, DeviceID: id, Time: time.Now()})
	}
	h.publishDevice(id)
}

func (h *Hub) onRaw(id string, rt *devRT, raw plugin.Raw) {
	st := rt.m.FromRaw(raw) // what this report changed (history, rules)
	now := time.Now()
	h.mu.Lock()
	if h.devs[id] != rt {
		h.mu.Unlock()
		return
	}
	// some capabilities depend on several raw values (a light's brightness is
	// in its white or its colour value, by mode): map the merged raw state
	if rt.raw == nil {
		rt.raw = plugin.Raw{}
	}
	for k, v := range raw {
		rt.raw[k] = v
	}
	full := rt.m.FromRaw(rt.raw)
	wasOn := rt.dev.State.Bool(model.CapSwitch, "on")
	rt.dev.State.Merge(full)
	rt.dev.Online = true
	rt.lastErr = ""
	rt.dev.UpdatedAt = now
	isOn := rt.dev.State.Bool(model.CapSwitch, "on")
	if isOn && (!wasOn || rt.dev.OnSince == nil) {
		t := now
		rt.dev.OnSince = &t
	} else if !isOn {
		rt.dev.OnSince = nil
	}
	dev := rt.dev
	dev.State = rt.dev.State.Clone()
	h.mu.Unlock()
	if w, ok := st.Float(model.CapPowerMeter, "watts"); ok {
		v, _ := dev.State.Float(model.CapPowerMeter, "volts")
		a, _ := dev.State.Float(model.CapPowerMeter, "amps")
		h.hist.Add(id, now, w, v, a)
	} else if _, has := st[model.CapSwitch]; has && dev.Has(model.CapPowerMeter) && !isOn {
		h.hist.Add(id, now, 0, 0, 0)
	}
	if isOn && !wasOn && h.Role() == "leader" {
		go h.rules.TurnedOn(h.ctx, dev)
	}
	h.publishDevice(id)
}

// Devices lists every configured device with its live state.
func (h *Hub) Devices() []model.Device {
	cfg := h.store.Get()
	h.mu.RLock()
	defer h.mu.RUnlock()
	out := make([]model.Device, 0, len(cfg.Devices))
	for _, dc := range cfg.Devices {
		if rt, ok := h.devs[dc.ID]; ok {
			out = append(out, h.snapshot(rt))
			continue
		}
		d := model.Device{ID: dc.ID, Name: dc.Name, Room: dc.Room, Plugin: dc.Plugin, State: model.State{}, Meta: map[string]string{}}
		if m := h.opts.Plugins[dc.Plugin]; m != nil {
			d.Kind, d.Driver, d.Capabilities, d.Demo = m.Kind, m.Driver, m.CapabilityTypes(), m.Driver == "sim"
		}
		d.Networks = h.book.of(dc.ID)
		if dc.Disabled {
			d.Meta["error"] = "disabled"
		} else if h.info.Role != "leader" {
			d.Meta["error"] = "standby: another hub controls this home"
		}
		out = append(out, d)
	}
	return out
}

func (h *Hub) snapshot(rt *devRT) model.Device {
	d := rt.dev
	d.State = rt.dev.State.Clone()
	d.Meta = map[string]string{}
	for k, v := range rt.dev.Meta {
		d.Meta[k] = v
	}
	if rt.lastErr != "" {
		d.Meta["error"] = rt.lastErr
	}
	d.Networks = h.book.of(d.ID)
	return d
}

// Device returns one device.
func (h *Hub) Device(id string) (model.Device, bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	rt, ok := h.devs[id]
	if !ok {
		return model.Device{}, false
	}
	return h.snapshot(rt), true
}

// Command sends a capability command to a device.
func (h *Hub) Command(ctx context.Context, cmd model.Command) error {
	if h.Role() != "leader" {
		return errors.New("this hub is on standby: send commands to the hub that controls the home")
	}
	h.mu.RLock()
	rt, ok := h.devs[cmd.DeviceID]
	var conn driver.Conn
	var st model.State
	if ok {
		conn, st = rt.conn, rt.dev.State.Clone()
	}
	h.mu.RUnlock()
	if !ok {
		return fmt.Errorf("unknown device %q", cmd.DeviceID)
	}
	if rt.m == nil {
		return errors.New(rt.lastErr)
	}
	if conn == nil {
		if rt.lastErr != "" {
			return errors.New(rt.lastErr)
		}
		return errors.New("the device is not connected yet")
	}
	raw, err := rt.m.ToRaw(cmd, st)
	ct := netlog.Trace{Dir: "out", Layer: "command", Device: cmd.DeviceID, Name: rt.cfg.Name,
		Title:  cmd.Capability + "." + cmd.Action + " " + compactJSON(cmd.Params),
		Fields: map[string]any{"plugin": rt.m.ID, "capability": cmd.Capability, "action": cmd.Action, "params": cmd.Params, "raw": raw}}
	if err != nil {
		ct.Err = err.Error()
		h.net.AddTrace(ct)
		return err
	}
	ct.Title += " → " + compactJSON(raw)
	h.net.AddTrace(ct)
	if len(raw) == 0 {
		return nil
	}
	if err := conn.Write(ctx, raw); err != nil {
		return err
	}
	h.publish(model.Event{Type: "command", DeviceID: cmd.DeviceID, Time: time.Now(), Data: cmd})
	return nil
}

// Refresh asks a device for its full state.
func (h *Hub) Refresh(ctx context.Context, id string) error {
	h.mu.RLock()
	rt, ok := h.devs[id]
	h.mu.RUnlock()
	if !ok || rt.conn == nil {
		return errors.New("the device is not connected")
	}
	return rt.conn.Refresh(ctx)
}

// Energy summarises a device's power history over the last span.
type Energy struct {
	history.Summary
	Cost     float64 `json:"cost"`
	Currency string  `json:"currency"`
}

// Energy returns history for one device (or "all" for the whole home).
func (h *Hub) Energy(id string, span time.Duration, buckets int) Energy {
	to := time.Now()
	from := to.Add(-span)
	cfg := h.store.Get()
	var pts []history.Point
	if id == "all" {
		sum := map[int64]*history.Point{}
		for _, d := range cfg.Devices {
			for _, p := range h.hist.Range(d.ID, from, to) {
				x := sum[p.T]
				if x == nil {
					x = &history.Point{T: p.T}
					sum[p.T] = x
				}
				x.Watts += p.Watts
				x.Max += p.Max
			}
		}
		for _, p := range sum {
			pts = append(pts, *p)
		}
		sort.Slice(pts, func(i, j int) bool { return pts[i].T < pts[j].T })
	} else {
		pts = h.hist.Range(id, from, to)
	}
	s := history.Summarize(pts, from, to, buckets)
	return Energy{Summary: s, Cost: float64(int64(s.KWh*cfg.Home.Tariff*100+0.5)) / 100, Currency: cfg.Home.Currency}
}

// Insights analyses a device's energy (or "all" for the whole home): the
// device's own hourly memory when it has one, else what the hub recorded.
func (h *Hub) Insights(id string) energy.Insights {
	now := time.Now()
	cfg := h.store.Get()
	hoursOf := func(dev string) (map[int64]float64, string) {
		if h.hist.HasHours(dev) {
			hrs := h.hist.Hours(dev, now.Add(-400*24*time.Hour), now.Add(time.Hour))
			// the hour in progress: the device's figure lags; prefer recorded minutes when larger
			cur := now.Truncate(time.Hour).Unix()
			if m := history.HoursFromMinutes(h.hist.Range(dev, now.Truncate(time.Hour), now)); m[cur] > hrs[cur] {
				hrs[cur] = m[cur]
			}
			return hrs, "device"
		}
		return history.HoursFromMinutes(h.hist.Range(dev, now.Add(-history.Retention), now)), "recorded"
	}
	in := energy.Input{Now: now, Loc: time.Local, Tariff: cfg.Home.Tariff, Currency: cfg.Home.Currency}
	if id == "all" {
		in.Hours = map[int64]float64{}
		src := "recorded"
		for _, d := range cfg.Devices {
			hrs, s := hoursOf(d.ID)
			if s == "device" {
				src = "device"
			}
			for t, v := range hrs {
				in.Hours[t] += v
			}
		}
		in.Source = src
	} else {
		in.Hours, in.Source = hoursOf(id)
		in.Minutes = h.hist.Range(id, now.Add(-14*24*time.Hour), now)
	}
	return energy.Analyze(in)
}

// Rules is for the automation runner.
func (h *Hub) Rules() []store.Rule { return h.store.Get().Rules }

// Alerts lists recent alerts, newest first.
func (h *Hub) Alerts() []model.Alert {
	h.mu.RLock()
	defer h.mu.RUnlock()
	out := make([]model.Alert, len(h.alerts))
	for i, a := range h.alerts {
		out[len(h.alerts)-1-i] = a
	}
	return out
}

// RaiseAlert records and publishes an alert.
func (h *Hub) RaiseAlert(a model.Alert) {
	h.mu.Lock()
	h.alerts = append(h.alerts, a)
	if len(h.alerts) > 50 {
		h.alerts = h.alerts[len(h.alerts)-50:]
	}
	h.mu.Unlock()
	h.publish(model.Event{Type: model.EvAlert, DeviceID: a.DeviceID, Time: time.Now(), Data: a})
}

// DismissAlerts clears alerts.
func (h *Hub) DismissAlerts() {
	h.mu.Lock()
	h.alerts = nil
	h.mu.Unlock()
	h.publish(model.Event{Type: model.EvAlert, Time: time.Now()})
}

// Plugins lists the loaded plugins.
func (h *Hub) Plugins() []*plugin.Manifest {
	out := make([]*plugin.Manifest, 0, len(h.opts.Plugins))
	for _, m := range h.opts.Plugins {
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Found is a device heard on the network.
type Found struct {
	tuya.Found
	Configured string `json:"configured,omitempty"` // KorIoT device id if already added
}

// Discover listens for Tuya devices on the local network.
func (h *Hub) Discover(ctx context.Context) ([]Found, error) {
	fs, err := h.listen(ctx)
	if err != nil {
		return nil, err
	}
	cfg := h.store.Get()
	out := make([]Found, 0, len(fs))
	for _, f := range fs {
		x := Found{Found: f}
		for _, d := range cfg.Devices {
			if d.RemoteID == f.ID {
				x.Configured = d.ID
			}
		}
		out = append(out, x)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].IP < out[j].IP })
	return out, nil
}

// Subscribe returns a stream of events; call the returned func to stop.
func (h *Hub) Subscribe() (<-chan model.Event, func()) {
	ch := make(chan model.Event, 128)
	h.mu.Lock()
	id := h.nextSub
	h.nextSub++
	h.subs[id] = ch
	h.mu.Unlock()
	return ch, func() {
		h.mu.Lock()
		if c, ok := h.subs[id]; ok {
			delete(h.subs, id)
			close(c)
		}
		h.mu.Unlock()
	}
}

func (h *Hub) publish(e model.Event) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for _, ch := range h.subs {
		select {
		case ch <- e:
		default: // slow reader: drop, it will resync from /state
		}
	}
}

// Notify tells every open stream that something outside the hub changed
// (people and their permissions): screens reload what they show.
func (h *Hub) Notify(typ string) {
	h.publish(model.Event{Type: typ, Time: time.Now()})
}

// Emit publishes an event made outside the hub (approvals).
func (h *Hub) Emit(e model.Event) { h.publish(e) }

func (h *Hub) publishDevice(id string) {
	if d, ok := h.Device(id); ok {
		h.publish(model.Event{Type: model.EvDeviceState, DeviceID: id, Time: time.Now(), Data: d})
	}
}

// NewID makes a short random id.
func NewID(prefix string) string {
	b := make([]byte, 5)
	rand.Read(b)
	return prefix + hex.EncodeToString(b)
}

// Slug makes a readable id from a name.
func Slug(name string) string {
	var b strings.Builder
	dash := false
	plain := map[rune]rune{'á': 'a', 'à': 'a', 'â': 'a', 'ä': 'a', 'ã': 'a', 'é': 'e', 'è': 'e', 'ê': 'e', 'ë': 'e',
		'í': 'i', 'ì': 'i', 'î': 'i', 'ï': 'i', 'ó': 'o', 'ò': 'o', 'ô': 'o', 'ö': 'o', 'õ': 'o',
		'ú': 'u', 'ù': 'u', 'û': 'u', 'ü': 'u', 'ñ': 'n', 'ç': 'c'}
	for _, r := range strings.ToLower(name) {
		if p, ok := plain[r]; ok { // "Lámpara" → "lampara", "Baño" → "bano"
			r = p
		}
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			dash = false
		case !dash && b.Len() > 0:
			b.WriteByte('-')
			dash = true
		}
	}
	return strings.Trim(b.String(), "-")
}

type env struct{ h *Hub }

func (e env) Rules() []store.Rule                                { return e.h.Rules() }
func (e env) Device(id string) (model.Device, bool)              { return e.h.Device(id) }
func (e env) Command(ctx context.Context, c model.Command) error { return e.h.Command(ctx, c) }
func (e env) Alert(a model.Alert)                                { e.h.RaiseAlert(a) }
func (e env) Logf(f string, a ...any)                            { e.h.opts.Logf(f, a...) }

func compactJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(b)
}

// Net is the hub's trace and packet log.
func (h *Hub) Net() *netlog.Log { return h.net }
