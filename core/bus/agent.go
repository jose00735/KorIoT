package bus

import (
	"context"
	"crypto/tls"
	"errors"
	"github.com/jose00735/koriot/core/verbose"
	"net"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/jose00735/koriot/core/driver"
	"github.com/jose00735/koriot/core/hub"
	"github.com/jose00735/koriot/core/model"
	"github.com/jose00735/koriot/core/netlog"
	"github.com/jose00735/koriot/core/plugin"
	"github.com/jose00735/koriot/core/store"
)

// Agent runs on a phone that hosts devices for a hub (see hosted.go): it
// reports what the phone can reach, opens the devices the hub gives it with
// their own drivers, sends their state to the hub and carries out the hub's
// orders. It talks to the hub's bus on the home network when it can, and
// through the cloud relays otherwise.
type Agent struct {
	Hosting Hosting
	LAN     string // the hub's bus on the home network (host:port), "" if unknown
	Token   string // login on that bus (the phone's own token)
	Name    string // this phone's name, for the owner
	Plugins map[string]*plugin.Manifest
	// Nearby returns what this phone can reach now: Tuya devices on its
	// Wi-Fi and paired Bluetooth devices.
	Nearby func(ctx context.Context) (wifi, bt []map[string]any)
	Logf   func(format string, a ...any)
	// OnDirect gets the devices this phone may control itself (see direct.go).
	OnDirect func(DirectList)
	// WiFi tells which network the phone is on (wifinet.Current).
	WiFi func(ctx context.Context) (model.WiFi, error)

	mu      sync.Mutex
	ctx     context.Context
	cancel  context.CancelFunc
	clients []*Client
	lan     *Client
	devs    map[string]*agentDev
	done    map[string]time.Time // write ids already carried out
	state   map[string]bool      // connected per client
}

type agentDev struct {
	cfg  store.DeviceConfig
	conn driver.Conn
}

func (a *Agent) logf(f string, x ...any) {
	if a.Logf != nil {
		a.Logf(f, x...)
	}
}

func (a *Agent) prefix() string { return "koriot/" + a.Hosting.Home + "/host/" + a.Hosting.Host + "/" }

// Start connects and keeps going until Stop.
func (a *Agent) Start() {
	a.ctx, a.cancel = context.WithCancel(context.Background())
	a.devs, a.done, a.state = map[string]*agentDev{}, map[string]time.Time{}, map[string]bool{}
	id := "host-" + a.Hosting.Host
	if a.LAN != "" {
		a.lan = &Client{Addr: a.LAN, ID: id, User: "host", Pass: a.Token}
		a.add(a.lan, "home network")
	}
	for _, r := range a.Hosting.Relays {
		c := &Client{Addr: strings.TrimPrefix(r.Addr, "tls://"), ID: id, User: r.User, Pass: r.Pass}
		if strings.HasPrefix(r.Addr, "tls://") {
			host, _, _ := net.SplitHostPort(c.Addr)
			c.Dial = func(addr string) (net.Conn, error) {
				return tls.DialWithDialer(&net.Dialer{Timeout: 10 * time.Second}, "tcp", addr, &tls.Config{ServerName: host})
			}
		}
		a.add(c, r.Addr)
	}
	go a.nearbyLoop()
}

func (a *Agent) add(c *Client, name string) {
	c.OnState = func(on bool, err error) {
		a.mu.Lock()
		was := a.state[name]
		a.state[name] = on
		a.mu.Unlock()
		if on && !was {
			a.logf("hosting: connected to the hub's bus (%s)", name)
			go func() { // a restarted hub has forgotten what this phone sees
				time.Sleep(time.Second)
				a.ReportNearby()
			}()
		}
	}
	c.Subscribe(a.prefix()+"config", a.onConfig)
	c.Subscribe(a.prefix()+"direct", a.onDirect)
	c.Subscribe(a.prefix()+"appkeys/res", a.onKeysRes)
	c.Subscribe(a.prefix()+"dev/+/write", a.onWrite)
	c.Start()
	a.mu.Lock()
	a.clients = append(a.clients, c)
	a.mu.Unlock()
}

// Connected reports whether any route to the hub is up.
func (a *Agent) Connected() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, c := range a.clients {
		if c.Connected() {
			return true
		}
	}
	return false
}

// Hosted lists the devices this phone reaches now.
func (a *Agent) Hosted() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]string, 0, len(a.devs))
	for id := range a.devs {
		out = append(out, id)
	}
	return out
}

// publish: the home network when connected there, else the relays.
func (a *Agent) publish(sub string, v any, retain bool) error {
	p, err := SealHost(a.Hosting.Key, a.Hosting.Host, v)
	if err != nil {
		return err
	}
	m := Message{Topic: a.prefix() + sub, Payload: p, Retain: retain}
	a.mu.Lock()
	lan := a.lan
	cs := append([]*Client(nil), a.clients...)
	a.mu.Unlock()
	if lan != nil && lan.Connected() {
		return lan.Publish(m)
	}
	var last error = errors.New("not connected to the hub")
	for _, c := range cs {
		if c != lan && c.Connected() {
			if last = c.Publish(m); last == nil {
				return nil
			}
		}
	}
	return last
}

func (a *Agent) onConfig(m Message) {
	var hc HostConfig
	if o, err := OpenHost(a.Hosting.Key, m.Payload, &hc); err != nil || o != "hub" {
		return
	}
	want := map[string]store.DeviceConfig{}
	for _, d := range hc.Devices {
		want[d.ID] = d
	}
	a.mu.Lock()
	var toClose []driver.Conn
	for id, d := range a.devs {
		if w, ok := want[id]; !ok || !reflect.DeepEqual(w, d.cfg) {
			toClose = append(toClose, d.conn)
			delete(a.devs, id)
		}
	}
	var toOpen []store.DeviceConfig
	for id, w := range want {
		if _, ok := a.devs[id]; !ok {
			toOpen = append(toOpen, w)
		}
	}
	a.mu.Unlock()
	for _, c := range toClose {
		if c != nil {
			c.Close()
		}
	}
	for _, d := range toOpen {
		a.open(d)
	}
}

func (a *Agent) open(d store.DeviceConfig) {
	m := a.Plugins[d.Plugin]
	fail := func(err error) {
		a.publish("dev/"+d.ID+"/online", HostOnline{Online: false, Err: err.Error()}, true)
	}
	if m == nil {
		fail(errors.New("this phone's KorIoT has no plugin " + d.Plugin + ": update it"))
		return
	}
	_, family := hub.DriverFor(m)
	drv, err := driver.Get(family)
	if err != nil {
		fail(err)
		return
	}
	id := d.ID
	conn, err := drv.Open(a.ctx, driver.Target{DeviceID: id, Address: d.Address, RemoteID: d.RemoteID, Key: d.Key,
		Version: d.Version, Options: d.Options}, m, driver.Callbacks{
		Update: func(raw plugin.Raw) { a.publish("dev/"+id+"/raw", raw, false) },
		Online: func(on bool, err error) {
			e := ""
			if err != nil {
				e = err.Error()
			}
			a.publish("dev/"+id+"/online", HostOnline{Online: on, Err: e}, true)
		},
		Log:    func(f string, x ...any) { a.logf(d.Name+": "+f, x...) },
		Trace:  func(netlog.Trace) {},
		Packet: func(netlog.Packet) {},
	})
	if err != nil {
		fail(err)
		return
	}
	a.mu.Lock()
	a.devs[id] = &agentDev{cfg: d, conn: conn}
	a.mu.Unlock()
	a.logf("hosting: reaching %s for the hub", d.Name)
}

func (a *Agent) onWrite(m Message) {
	var w HostWrite
	if o, err := OpenHost(a.Hosting.Key, m.Payload, &w); err != nil || o != "hub" {
		return
	}
	parts := strings.Split(strings.TrimPrefix(m.Topic, a.prefix()), "/")
	if len(parts) != 3 {
		return
	}
	id := parts[1]
	a.mu.Lock()
	d := a.devs[id]
	dup := false
	if w.ID != "" && !w.Refresh { // the same order may come by the home network and a relay
		_, dup = a.done[w.ID]
		a.done[w.ID] = time.Now()
		for k, t := range a.done {
			if time.Since(t) > 2*time.Minute {
				delete(a.done, k)
			}
		}
	}
	a.mu.Unlock()
	if dup {
		return
	}
	if d == nil {
		a.publish("dev/"+id+"/done", HostDone{ID: w.ID, Err: "this phone doesn't reach that device (yet)"}, false)
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(a.ctx, 12*time.Second)
		defer cancel()
		if w.Refresh {
			d.conn.Refresh(ctx)
			return
		}
		e := ""
		if err := d.conn.Write(ctx, w.Raw); err != nil {
			e = err.Error()
		}
		a.publish("dev/"+id+"/done", HostDone{ID: w.ID, Err: e}, false)
	}()
}

// ReportNearby sends what the phone can reach now.
func (a *Agent) ReportNearby() {
	n := Nearby{Host: a.Hosting.Host, Name: a.Name, Time: time.Now().Unix(), WiFi: []map[string]any{}, BT: []map[string]any{}, Hosted: a.Hosted()}
	if a.Nearby != nil {
		ctx, cancel := context.WithTimeout(a.ctx, 30*time.Second)
		w, b := a.Nearby(ctx)
		cancel()
		if w != nil {
			n.WiFi = w
		}
		if b != nil {
			n.BT = b
		}
	}
	if a.WiFi != nil {
		ctx, cancel := context.WithTimeout(a.ctx, 5*time.Second)
		n.Net, _ = a.WiFi(ctx)
		cancel()
	}
	a.publish("nearby", n, true)
}

func (a *Agent) nearbyLoop() {
	select {
	case <-a.ctx.Done():
		return
	case <-time.After(3 * time.Second):
	}
	last := time.Time{}
	for {
		if a.Connected() {
			if time.Since(last) > 5*time.Minute {
				a.ReportNearby()
				last = time.Now()
			} else {
				a.publish("alive", map[string]int64{"time": time.Now().Unix()}, false)
			}
		}
		select {
		case <-a.ctx.Done():
			return
		case <-time.After(time.Minute):
		}
	}
}

// Stop closes the devices and the connections.
func (a *Agent) Stop() {
	if a.cancel == nil {
		return
	}
	a.cancel()
	a.mu.Lock()
	cs, ds := a.clients, a.devs
	a.clients, a.devs = nil, map[string]*agentDev{}
	a.mu.Unlock()
	for _, d := range ds {
		d.conn.Close()
	}
	for _, c := range cs {
		c.Close()
	}
}

func (a *Agent) onDirect(m Message) {
	var l DirectList
	if o, err := OpenHost(a.Hosting.Key, m.Payload, &l); err != nil || o != "hub" {
		verbose.Warnf(verbose.Process, "a direct list arrived that this phone can't open (%v)", err)
		return
	}
	verbose.Logf(verbose.Process, "direct list from the hub: %d device(s), relay modes and networks included", len(l.Devices))
	if a.OnDirect != nil {
		a.OnDirect(l)
	}
}

// ReportDirect tells the hub about an order this phone carried out itself.
func (a *Agent) ReportDirect(d DirectDone) error { return a.publish("direct/done", d, false) }
