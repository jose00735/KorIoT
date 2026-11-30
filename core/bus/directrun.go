package bus

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/jose00735/koriot/core/driver"
	"github.com/jose00735/koriot/core/grants"
	"github.com/jose00735/koriot/core/hub"
	"github.com/jose00735/koriot/core/model"
	"github.com/jose00735/koriot/core/netlog"
	"github.com/jose00735/koriot/core/plugin"
)

// ErrNotReachable: the device didn't answer this phone (not on its network).
var ErrNotReachable = errors.New("the device isn't reachable from this phone")

// DirectAllowed checks an order against what the hub allows this phone to
// do directly (actions and hours), the same check the hub makes.
func DirectAllowed(l DirectList, cmd model.Command, now time.Time) (DirectDevice, error) {
	if l.Expires != 0 && now.Unix() > l.Expires {
		return DirectDevice{}, errors.New("this phone hasn't heard from the hub for a day: its direct access waits until it does")
	}
	for _, d := range l.Devices {
		if d.Config.ID != cmd.DeviceID {
			continue
		}
		g := grants.Grant{User: l.User, Devices: []string{d.Config.ID}, Allow: d.Allow, Hours: d.Hours, Direct: true}
		dec := grants.Check([]grants.Grant{g}, grants.Request{User: l.User, Device: d.Config.ID, Capability: cmd.Capability,
			Action: cmd.Action, Time: now, Direct: true}, nil)
		if !dec.OK {
			return d, errors.New(dec.Reason)
		}
		return d, nil
	}
	return DirectDevice{}, errors.New("not a direct device for this phone")
}

// RunDirect carries out an order from this phone: it connects to the device
// with the device's own driver (as the vendor app does), reads its state,
// sends the order and disconnects. reach is how long the device has to answer.
func RunDirect(ctx context.Context, d DirectDevice, m *plugin.Manifest, cmd model.Command, reach time.Duration) (model.State, error) {
	if m == nil {
		return nil, fmt.Errorf("this phone's KorIoT has no plugin %s: update it", d.Config.Plugin)
	}
	_, family := hub.DriverFor(m)
	drv, err := driver.Get(family)
	if err != nil {
		return nil, err
	}
	var mu sync.Mutex
	raw := plugin.Raw{}
	got := make(chan struct{}, 8)
	online := make(chan error, 4)
	c := d.Config
	conn, err := drv.Open(ctx, driver.Target{DeviceID: c.ID, Address: c.Address, RemoteID: c.RemoteID, Key: c.Key,
		Version: c.Version, Options: c.Options}, m, driver.Callbacks{
		Update: func(r plugin.Raw) {
			mu.Lock()
			for k, v := range r {
				raw[k] = v
			}
			mu.Unlock()
			select {
			case got <- struct{}{}:
			default:
			}
		},
		Online: func(on bool, err error) {
			if on {
				err = nil
			} else if err == nil {
				return
			}
			select {
			case online <- err:
			default:
			}
		},
		Log:    func(string, ...any) {},
		Trace:  func(netlog.Trace) {},
		Packet: func(netlog.Packet) {},
	})
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrNotReachable, err)
	}
	defer conn.Close()
	t := time.NewTimer(reach)
	defer t.Stop()
	select {
	case err := <-online:
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrNotReachable, err)
		}
	case <-got: // some drivers report state before (or instead of) online
	case <-t.C:
		return nil, ErrNotReachable
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	// the current state, which some orders depend on (toggle, colour)
	conn.Refresh(ctx)
	wait := func(d time.Duration) {
		w := time.NewTimer(d)
		defer w.Stop()
		select {
		case <-got:
		case <-w.C:
		case <-ctx.Done():
		}
	}
	wait(1500 * time.Millisecond)
	mu.Lock()
	st := m.FromRaw(raw)
	mu.Unlock()
	out, err := m.ToRaw(cmd, st)
	if err != nil {
		return nil, err
	}
	if len(out) > 0 {
		if err := conn.Write(ctx, out); err != nil {
			return nil, err
		}
		wait(time.Second)
	}
	mu.Lock()
	defer mu.Unlock()
	return m.FromRaw(raw), nil
}
