// Package sim simulates devices so the hub, dashboards and automations can be
// built and tested without hardware. Simulated devices speak the same raw
// vocabulary as real ones (Tuya-style data point ids), so a plugin for a sim
// outlet looks like a plugin for a real one.
package sim

import (
	"context"
	"encoding/json"
	"math"
	"math/rand"
	"sync"
	"time"

	"github.com/jose00735/koriot/core/driver"
	"github.com/jose00735/koriot/core/netlog"
	"github.com/jose00735/koriot/core/plugin"
)

func init() { driver.Register(Driver{}) }

// Driver is the "sim" driver family.
type Driver struct{}

func (Driver) Name() string { return "sim" }

// Open starts a simulated device. Options["profile"] picks its behaviour:
// "outlet" (Tuya-style: 1 switch, 9 countdown s, 18 mA, 19 W x10, 20 V x10) or "bulb" (DPs 20-24).
// Options["load_w"] sets the outlet's load in watts (default 60).
func (Driver) Open(ctx context.Context, t driver.Target, m *plugin.Manifest, cb driver.Callbacks) (driver.Conn, error) {
	profile := t.Options["profile"]
	if profile == "" {
		profile = m.Options["profile"]
	}
	if profile == "" {
		profile = "outlet"
	}
	load := 60.0
	if v, ok := t.Options["load_w"]; ok {
		if f, err := parseFloat(v); err == nil {
			load = f
		}
	}
	c := &conn{cb: cb, profile: profile, load: load, raw: plugin.Raw{}, stop: make(chan struct{}),
		rnd: rand.New(rand.NewSource(int64(len(t.DeviceID))*7919 + time.Now().UnixNano()))}
	switch profile {
	case "bulb":
		c.raw["20"] = true
		c.raw["21"] = "white"
		c.raw["22"] = 800.0
		c.raw["23"] = 500.0
		c.raw["24"] = "00f003e803e8"
	default:
		c.raw["1"] = false
		c.raw["9"] = 0.0
		c.raw["18"] = 0.0
		c.raw["19"] = 0.0
		c.raw["20"] = 1200.0
	}
	go c.loop()
	cb.Online(true, nil)
	return c, nil
}

type conn struct {
	mu        sync.Mutex
	cb        driver.Callbacks
	profile   string
	load      float64
	raw       plugin.Raw
	countdown time.Time
	stop      chan struct{}
	once      sync.Once
	rnd       *rand.Rand
}

func (c *conn) Write(ctx context.Context, raw plugin.Raw) error {
	b, _ := json.Marshal(raw)
	c.cb.T(netlog.Trace{Dir: "out", Layer: "device", Title: "set " + string(b) + " (simulated)",
		Fields: map[string]any{"dps": map[string]any(raw), "transport": "simulator, nothing leaves this PC"}})
	c.mu.Lock()
	for k, v := range raw {
		c.raw[k] = v
	}
	if c.profile == "outlet" {
		if on, ok := raw["1"].(bool); ok && !on {
			c.raw["9"] = 0.0
			c.countdown = time.Time{}
		}
		if s, ok := toFloat(raw["9"]); ok {
			if s > 0 {
				c.countdown = time.Now().Add(time.Duration(s) * time.Second)
			} else {
				c.countdown = time.Time{}
			}
		}
		c.meter()
	}
	out := clone(c.raw)
	c.mu.Unlock()
	time.AfterFunc(120*time.Millisecond, func() { c.cb.Update(out) }) // like a real device answering
	return nil
}

func (c *conn) Refresh(ctx context.Context) error {
	c.mu.Lock()
	out := clone(c.raw)
	c.mu.Unlock()
	go c.cb.Update(out)
	return nil
}

func (c *conn) Close() error {
	c.once.Do(func() { close(c.stop) })
	return nil
}

// meter updates power readings: volts ~120 V, watts around the load with noise.
func (c *conn) meter() {
	on, _ := c.raw["1"].(bool)
	volts := 118 + c.rnd.Float64()*4
	watts := 0.0
	if on {
		watts = c.load * (0.92 + 0.16*c.rnd.Float64())
	} else {
		watts = 0.3 + 0.2*c.rnd.Float64() // standby draw
	}
	c.raw["20"] = math.Round(volts * 10)           // V x10
	c.raw["19"] = math.Round(watts * 10)           // W x10
	c.raw["18"] = math.Round(watts / volts * 1000) // mA
}

func (c *conn) loop() {
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-c.stop:
			return
		case <-tick.C:
			c.mu.Lock()
			if c.profile != "outlet" {
				c.mu.Unlock()
				continue
			}
			if !c.countdown.IsZero() {
				left := time.Until(c.countdown)
				if left <= 0 {
					c.raw["1"] = !(c.raw["1"].(bool))
					c.raw["9"] = 0.0
					c.countdown = time.Time{}
				} else {
					c.raw["9"] = math.Round(left.Seconds())
				}
			}
			c.meter()
			out := plugin.Raw{"1": c.raw["1"], "9": c.raw["9"], "18": c.raw["18"], "19": c.raw["19"], "20": c.raw["20"]}
			c.mu.Unlock()
			c.cb.Update(out)
		}
	}
}

func clone(r plugin.Raw) plugin.Raw {
	out := make(plugin.Raw, len(r))
	for k, v := range r {
		out[k] = v
	}
	return out
}

func toFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	}
	return 0, false
}

func parseFloat(s string) (float64, error) {
	var f float64
	_, err := fmtSscan(s, &f)
	return f, err
}
