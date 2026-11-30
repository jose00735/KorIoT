// Package driver defines how the hub talks to devices. A driver family
// (tuya-local, sim, ...) opens one Conn per device; the plugin manifest maps
// capability commands to the raw values the Conn writes and reports.
package driver

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/jose00735/koriot/core/netlog"
	"github.com/jose00735/koriot/core/plugin"
)

// Target is everything a driver needs to reach one device. Secrets (Key) come
// from the hub's config, never from plugins.
type Target struct {
	DeviceID string            // KorIoT device id
	Address  string            // IP or host; empty means "discover"
	RemoteID string            // vendor device id (Tuya devId, eWeLink deviceid)
	Key      string            // Tuya localKey, eWeLink devicekey
	Version  string            // protocol version, e.g. "3.3", "3.4", "3.5"
	Options  map[string]string // driver specific
	Host     string            // the phone that reaches the device (driver "hosted")
}

// Conn is an open connection to one device.
type Conn interface {
	// Write sends raw values (Tuya DPs, eWeLink params...).
	Write(ctx context.Context, raw plugin.Raw) error
	// Refresh asks the device for its full state; it arrives through the update callback.
	Refresh(ctx context.Context) error
	Close() error
}

// Callbacks deliver what a connection learns.
type Callbacks struct {
	Update func(raw plugin.Raw) // partial or full raw state
	Online func(online bool, err error)
	Log    func(format string, a ...any)
	// Trace and Packet, when set, receive a readable account of each
	// instruction and the bytes on the wire (the hub's console).
	Trace  func(t netlog.Trace)
	Packet func(p netlog.Packet)
	// Hourly, when set, receives energy history the device keeps itself
	// (a POWR3 keeps about six months of hourly kWh).
	Hourly func(h HourlyEnergy)
}

// HourlyEnergy is kWh per hour, newest first: KWh[i] is the hour that
// starts at Newest minus i hours (KWh[0] is the hour in progress).
type HourlyEnergy struct {
	Newest time.Time
	KWh    []float64
}

// T sends a trace if anyone listens.
func (cb Callbacks) T(t netlog.Trace) {
	if cb.Trace != nil {
		cb.Trace(t)
	}
}

// P sends a packet if anyone listens.
func (cb Callbacks) P(p netlog.Packet) {
	if cb.Packet != nil {
		cb.Packet(p)
	}
}

// Driver opens connections.
type Driver interface {
	Name() string
	Open(ctx context.Context, t Target, m *plugin.Manifest, cb Callbacks) (Conn, error)
}

var (
	mu       sync.RWMutex
	registry = map[string]Driver{}
)

// Register makes a driver available by name. Drivers register in init().
func Register(d Driver) {
	mu.Lock()
	defer mu.Unlock()
	registry[d.Name()] = d
}

// Get returns a registered driver.
func Get(name string) (Driver, error) {
	mu.RLock()
	defer mu.RUnlock()
	d, ok := registry[name]
	if !ok {
		return nil, fmt.Errorf("no driver %q in this build", name)
	}
	return d, nil
}

// Names lists registered drivers.
func Names() []string {
	mu.RLock()
	defer mu.RUnlock()
	out := make([]string, 0, len(registry))
	for n := range registry {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}
