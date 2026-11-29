package hub

import (
	"context"
	"github.com/jose00735/koriot/core/netlog"
	"strings"
	"sync"
	"time"

	"github.com/jose00735/koriot/core/driver/tuya"
	"github.com/jose00735/koriot/core/store"
)

// Tuya devices announce themselves on the network every few seconds with
// their device ID, IP and protocol version. The hub listens for those when a
// Tuya device has no address yet, or stopped answering (the router may have
// given it a new IP), and saves what it hears into the config.

var discMu sync.Mutex // one listener at a time: the UDP ports can be bound once

func (h *Hub) discoverLoop() {
	defer h.wg.Done()
	t := time.NewTicker(90 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-h.ctx.Done():
			return
		case <-h.kick:
		case <-t.C:
		}
		if h.Role() != "leader" {
			continue
		}
		if ids := h.needAddress(); len(ids) > 0 {
			h.locate(ids)
		}
	}
}

// kickDiscovery asks the loop to look soon (after a device is added).
func (h *Hub) kickDiscovery() {
	select {
	case h.kick <- struct{}{}:
	default:
	}
}

// needAddress lists remote IDs of Tuya devices without an address or not connected.
func (h *Hub) needAddress() map[string]bool {
	cfg := h.store.Get()
	out := map[string]bool{}
	h.mu.RLock()
	defer h.mu.RUnlock()
	for _, d := range cfg.Devices {
		m := h.opts.Plugins[d.Plugin]
		if d.Disabled || m == nil || m.RouteDrivers()["local"] != "tuya-local" || d.RemoteID == "" {
			continue
		}
		rt := h.devs[d.ID]
		if d.Address == "" || (rt != nil && !rt.dev.Online && time.Since(rt.since) > time.Minute) {
			out[d.RemoteID] = true
		}
	}
	return out
}

func (h *Hub) locate(want map[string]bool) {
	found, err := h.listen(h.ctx)
	if err != nil {
		h.opts.Logf("network scan: %v", err)
		return
	}
	byID := map[string]tuya.Found{}
	for _, f := range found {
		if want[f.ID] {
			byID[f.ID] = f
		}
	}
	if len(byID) == 0 {
		return
	}
	_, err = h.UpdateConfig(0, "discovery", func(c *store.Config) error {
		for i, d := range c.Devices {
			f, ok := byID[d.RemoteID]
			if !ok {
				continue
			}
			if f.IP != "" && f.IP != d.Address {
				h.opts.Logf("%s found at %s", d.Name, f.IP)
				c.Devices[i].Address = f.IP
			}
			if v := strings.TrimSpace(f.Version); (v == "3.3" || v == "3.4" || v == "3.5") && v != d.Version {
				c.Devices[i].Version = v
			}
		}
		return nil
	})
	if err != nil {
		h.opts.Logf("could not save the addresses found: %v", err)
	}
}

func (h *Hub) listen(ctx context.Context) ([]tuya.Found, error) {
	discMu.Lock()
	defer discMu.Unlock()
	told := map[string]bool{}
	return tuya.DiscoverWith(ctx, 10*time.Second, func(from, local string, data []byte, f *tuya.Found) {
		info := "Tuya broadcast"
		if f != nil {
			info = "Tuya broadcast from " + f.ID + " (protocol " + f.Version + ")"
		}
		dev := h.deviceByRemote(f)
		h.net.AddPacket(netlog.Packet{Proto: "udp", Dir: "in", Local: local, Remote: from, Data: data, Info: info, Device: dev})
		if f != nil && !told[f.ID] {
			told[f.ID] = true
			name := ""
			if dev != "" {
				if d, ok := h.Device(dev); ok {
					name = d.Name
				}
			}
			h.net.AddTrace(netlog.Trace{Dir: "in", Layer: "discovery", Device: dev, Name: name,
				Title:  "heard " + f.ID + " at " + f.IP,
				Fields: map[string]any{"device_id": f.ID, "ip": f.IP, "protocol": f.Version, "product": f.ProductKey, "port": local}})
		}
	})
}

func (h *Hub) deviceByRemote(f *tuya.Found) string {
	if f == nil {
		return ""
	}
	for _, d := range h.store.Get().Devices {
		if d.RemoteID == f.ID {
			return d.ID
		}
	}
	return ""
}
