// Package ewelink drives Sonoff/eWeLink devices (first target: the POWR3
// power meter switch, uiid 190) over the LAN and the eWeLink cloud at the
// same time, like the official app:
//
//   - LAN: the device announces itself over mDNS (_ewelink._tcp) with its
//     state AES-encrypted in TXT records (key = MD5(devicekey)); commands are
//     POSTs to http://<ip>:8081/zeroconf/<command>.
//   - Cloud: the account's websocket. Live watts/volts/amps only flow after
//     {"uiActive": 60} (60 s of readings every ~2 s); the app re-sends it
//     every 50 s while its screen is open.
//   - History: {"getHoursKwh": {"start": a, "end": b}} returns hoursKwhData,
//     3 characters per hour, newest first: hex digit (kWh) + 2 decimal digits
//     (hundredths). The POWR3 keeps 4536 hours (189 days).
//
// The device's devicekey (and, for the cloud route, the account session)
// arrive in Target.Key: either the bare devicekey or JSON
// {"devicekey": "...", "session": {...}}.
package ewelink

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	ck "github.com/jose00735/koriot/core/cloud/ewelink"
	"github.com/jose00735/koriot/core/driver"
	"github.com/jose00735/koriot/core/netlog"
	"github.com/jose00735/koriot/core/plugin"
)

func init() {
	driver.Register(Driver{name: "ewelink-lan"})
	driver.Register(Driver{name: "ewelink-cloud"})
}

// Driver opens eWeLink devices. Both names behave the same (LAN first,
// cloud when there is a session); the name only records the preferred route.
type Driver struct{ name string }

func (d Driver) Name() string { return d.name }

// Key is what Target.Key carries.
type Key struct {
	DeviceKey string      `json:"devicekey"`
	Owner     string      `json:"owner,omitempty"` // device owner's apikey (shared devices)
	Session   *ck.Session `json:"session,omitempty"`
}

// ParseKey reads Target.Key.
func ParseKey(s string) Key {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "{") {
		var k Key
		if json.Unmarshal([]byte(s), &k) == nil {
			return k
		}
	}
	return Key{DeviceKey: s}
}

// String encodes a Key for the hub config.
func (k Key) String() string {
	b, _ := json.Marshal(k)
	return string(b)
}

// DecodeHours turns hoursKwhData into kWh per hour (newest first).
func DecodeHours(s string) []float64 {
	out := make([]float64, 0, len(s)/3)
	for i := 0; i+3 <= len(s); i += 3 {
		whole, err1 := strconv.ParseInt(s[i:i+1], 16, 64)
		frac, err2 := strconv.Atoi(s[i+1 : i+3])
		if err1 != nil || err2 != nil {
			out = append(out, 0)
			continue
		}
		out = append(out, float64(whole)+float64(frac)/100)
	}
	return out
}

// HistoryHours is how many hours the POWR3 keeps.
const HistoryHours = 4536

type conn struct {
	t       driver.Target
	cb      driver.Callbacks
	key     Key
	outlet  int
	sock    *ck.Socket
	ctx     context.Context
	cancel  context.CancelFunc
	mu      sync.Mutex
	host    string // LAN address once known
	lanSeen time.Time
	lanOK   bool
	cloudOn bool // device online according to the cloud
	live    time.Duration
	kick    chan struct{}
	unsub   []func()
	fullAt  time.Time // last full history pull
}

func (d Driver) Open(ctx context.Context, t driver.Target, m *plugin.Manifest, cb driver.Callbacks) (driver.Conn, error) {
	k := ParseKey(t.Key)
	if t.RemoteID == "" {
		return nil, errors.New("this eWeLink device has no device id (add it from the eWeLink account)")
	}
	if k.DeviceKey == "" && k.Session == nil {
		return nil, errors.New("this eWeLink device has no devicekey (sign in to eWeLink to read it)")
	}
	c := &conn{t: t, cb: cb, key: k, host: t.Address, kick: make(chan struct{}, 1), live: 5 * time.Minute}
	if v := firstNonEmpty(t.Options["outlet"], m.Options["outlet"]); v != "" {
		c.outlet, _ = strconv.Atoi(v)
	}
	if v := firstNonEmpty(t.Options["live_every"], m.Options["live_every"]); v != "" {
		if s, err := strconv.Atoi(v); err == nil && s >= 50 {
			c.live = time.Duration(s) * time.Second
		}
	}
	if c.host != "" && !strings.Contains(c.host, ":") {
		c.host += ":8081"
	}
	c.ctx, c.cancel = context.WithCancel(context.Background())
	if k.DeviceKey != "" {
		c.unsub = append(c.unsub, mdns.subscribe(t.RemoteID, c.onAnnounce))
	}
	if k.Session != nil && k.Session.AT != "" {
		c.sock = ck.Shared(*k.Session, func(tr netlog.Trace) { cb.T(tr) })
		c.unsub = append(c.unsub, c.sock.Subscribe(t.RemoteID, c.onCloud))
	}
	go c.loop()
	return c, nil
}

func firstNonEmpty(a ...string) string {
	for _, s := range a {
		if s != "" {
			return s
		}
	}
	return ""
}

func (c *conn) owner() string {
	if c.key.Owner != "" {
		return c.key.Owner
	}
	if c.key.Session != nil {
		return c.key.Session.APIKey
	}
	return ""
}

// flatten turns eWeLink params into the plugin's flat raw keys.
func (c *conn) flatten(p map[string]any) plugin.Raw {
	raw := plugin.Raw{}
	pick := func(list any, field string) (any, bool) {
		arr, _ := list.([]any)
		for _, x := range arr {
			o, _ := x.(map[string]any)
			if o == nil {
				continue
			}
			if out, _ := o["outlet"].(float64); int(out) == c.outlet {
				v, ok := o[field]
				return v, ok
			}
		}
		return nil, false
	}
	for k, v := range p {
		switch k {
		case "switches":
			if s, ok := pick(v, "switch"); ok {
				raw["switch"] = s
			}
		case "configure":
			if s, ok := pick(v, "startup"); ok {
				raw["startup"] = s
			}
		case "pulses":
			if s, ok := pick(v, "pulse"); ok {
				raw["pulse"] = s
			}
			if s, ok := pick(v, "width"); ok {
				raw["pulseWidth"] = s
			}
		default:
			switch v.(type) {
			case string, float64, bool:
				raw[k] = v
			}
		}
	}
	return raw
}

// expand turns raw writes into eWeLink params.
func (c *conn) expand(raw plugin.Raw) map[string]any {
	p := map[string]any{}
	for k, v := range raw {
		switch k {
		case "switch":
			p["switches"] = []any{map[string]any{"switch": v, "outlet": c.outlet}}
			p["operSide"] = 1
		case "startup":
			p["configure"] = []any{map[string]any{"startup": v, "outlet": c.outlet}}
		default:
			p[k] = v
		}
	}
	return p
}

func (c *conn) onAnnounce(a Announce) {
	params, err := a.Params(c.key.DeviceKey)
	c.mu.Lock()
	if a.Host != "" {
		c.host = a.Host
	}
	c.lanSeen = time.Now()
	c.lanOK = err == nil
	c.mu.Unlock()
	if err != nil {
		c.cb.T(netlog.Trace{Dir: "in", Layer: "device", Title: "LAN announcement I can't read", Err: err.Error()})
		return
	}
	c.cb.T(netlog.Trace{Dir: "in", Layer: "device", Title: "LAN state", Fields: map[string]any{"host": a.Host, "params": params}})
	c.online()
	if len(params) > 0 {
		c.cb.Update(c.flatten(params))
	}
}

func (c *conn) onCloud(params map[string]any, on *bool) {
	if on != nil { // the socket went up/down, or the cloud says the device did
		c.mu.Lock()
		c.cloudOn = *on
		c.mu.Unlock()
		c.online()
		if *on {
			c.poke()
		}
		return
	}
	if params == nil {
		return
	}
	c.mu.Lock()
	c.cloudOn = true
	c.mu.Unlock()
	c.cb.T(netlog.Trace{Dir: "in", Layer: "cloud", Name: "eWeLink", Title: "device update", Fields: map[string]any{"params": ck.Mask(any(params))}})
	c.online()
	c.cb.Update(c.flatten(params))
}

func (c *conn) online() {
	c.mu.Lock()
	lan := c.lanOK && time.Since(c.lanSeen) < 3*time.Minute
	cloud := c.sock != nil && c.sock.Online() && c.cloudOn
	c.mu.Unlock()
	if c.cb.Online != nil {
		var err error
		if !lan && !cloud {
			err = errors.New("not heard on the LAN or through the eWeLink cloud")
		}
		c.cb.Online(lan || cloud, err)
	}
}

func (c *conn) lanHost() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.key.DeviceKey == "" {
		return ""
	}
	return c.host
}

// send delivers params by LAN when possible, else by the cloud. Live
// readings (uiActive) go through the cloud first: that's the route known to
// make the POWR3 report every ~2 s.
func (c *conn) send(ctx context.Context, cmd string, params map[string]any) (map[string]any, error) {
	if cmd == "uiActive" && c.sock != nil && c.sock.Online() {
		if r, err := c.sock.Update(ctx, c.t.RemoteID, c.owner(), params); err == nil {
			cfg, _ := r["config"].(map[string]any)
			return cfg, nil
		}
	}
	var lanErr error
	if h := c.lanHost(); h != "" {
		c.cb.T(netlog.Trace{Dir: "out", Layer: "device", Title: "LAN " + cmd, Fields: map[string]any{"host": h, "params": params}})
		r, err := lanPost(ctx, h, c.t.RemoteID, c.key.DeviceKey, cmd, params)
		if err == nil {
			c.mu.Lock()
			c.lanOK, c.lanSeen = true, time.Now()
			c.mu.Unlock()
			return r, nil
		}
		lanErr = err
		c.cb.T(netlog.Trace{Dir: "in", Layer: "device", Title: "LAN " + cmd + " failed", Err: err.Error()})
	}
	if c.sock != nil {
		r, err := c.sock.Update(ctx, c.t.RemoteID, c.owner(), params)
		if err != nil {
			return nil, err
		}
		if cfg, ok := r["config"].(map[string]any); ok {
			return cfg, nil
		}
		return nil, nil
	}
	if lanErr != nil {
		return nil, lanErr
	}
	return nil, errors.New("the device hasn't been seen on the LAN yet and there's no eWeLink session")
}

func (c *conn) Write(ctx context.Context, raw plugin.Raw) error {
	p := c.expand(raw)
	cmd := "switches"
	if _, ok := p["switches"]; !ok {
		for k := range p {
			cmd = k
			break
		}
	}
	_, err := c.send(ctx, cmd, p)
	if err == nil {
		// the device confirms by reporting; report our change right away
		c.cb.Update(raw)
	}
	return err
}

// Refresh asks for a minute of live readings now.
func (c *conn) Refresh(ctx context.Context) error {
	c.poke()
	return nil
}

func (c *conn) poke() {
	select {
	case c.kick <- struct{}{}:
	default:
	}
}

func (c *conn) Close() error {
	c.cancel()
	for _, u := range c.unsub {
		u()
	}
	return nil
}

func (c *conn) loop() {
	nextLive := time.Now()
	nextHist := time.Now().Add(5 * time.Second)
	nextState := time.Now()
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-c.ctx.Done():
			return
		case <-c.kick:
			nextLive = time.Now()
		case <-t.C:
		}
		now := time.Now()
		if !now.Before(nextState) {
			nextState = now.Add(10 * time.Minute)
			c.fullState()
		}
		if !now.Before(nextLive) {
			nextLive = now.Add(c.live)
			ctx, cancel := context.WithTimeout(c.ctx, 20*time.Second)
			// uiActive starts a minute of readings every ~2 s (LAN or cloud)
			if _, err := c.send(ctx, "uiActive", map[string]any{"uiActive": 60}); err != nil {
				c.cb.T(netlog.Trace{Dir: "note", Layer: "device", Title: "live readings not available", Err: err.Error()})
			}
			cancel()
			c.online()
		}
		if !now.Before(nextHist) && c.cb.Hourly != nil {
			full := time.Since(c.fullAt) > 24*time.Hour
			if err := c.history(full); err != nil {
				nextHist = now.Add(10 * time.Minute)
			} else {
				if full {
					c.fullAt = now
				}
				nextHist = now.Truncate(time.Hour).Add(time.Hour + 2*time.Minute)
			}
		}
	}
}

// fullState reads the complete state from the cloud (switch, thresholds...).
func (c *conn) fullState() {
	if c.sock == nil || c.key.Session == nil {
		return
	}
	ctx, cancel := context.WithTimeout(c.ctx, 20*time.Second)
	defer cancel()
	cl := &ck.Client{S: *c.key.Session, Trace: c.cb.Trace}
	d, err := cl.Device(ctx, c.t.RemoteID)
	if err != nil {
		return
	}
	c.mu.Lock()
	c.cloudOn = d.Online
	c.mu.Unlock()
	c.online()
	if len(d.Params) > 0 {
		c.cb.Update(c.flatten(d.Params))
	}
}

// history pulls the device's hourly kWh (all of it once a day, else 2 days).
func (c *conn) history(full bool) error {
	end := 47
	if full {
		end = HistoryHours - 1
	}
	newest := time.Now().Truncate(time.Hour)
	var all []float64
	for start := 0; start <= end; start += 744 {
		e := start + 743
		if e > end {
			e = end
		}
		ctx, cancel := context.WithTimeout(c.ctx, 20*time.Second)
		r, err := c.send(ctx, "getHoursKwh", map[string]any{"getHoursKwh": map[string]any{"start": start, "end": e}})
		cancel()
		if err != nil {
			c.cb.T(netlog.Trace{Dir: "note", Layer: "device", Title: "energy history not available", Err: err.Error()})
			return err
		}
		s, _ := r["hoursKwhData"].(string)
		if s == "" {
			return errors.New("no hoursKwhData in the answer")
		}
		h := DecodeHours(s)
		all = append(all, h...)
		if len(h) < e-start+1 {
			break
		}
	}
	c.cb.T(netlog.Trace{Dir: "in", Layer: "device", Title: fmt.Sprintf("energy history: %d hours", len(all))})
	c.cb.Hourly(driver.HourlyEnergy{Newest: newest, KWh: all})
	return nil
}
