package hub

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jose00735/koriot/core/model"
)

// Where devices were seen: the Wi-Fi (name and access point) and subnet of
// the hub or the phone that reached each one. Phones use it to tell at once
// whether they are on a device's network before trying it.

// EvNetworks: a device was seen on a network not listed before.
const EvNetworks = "networks"

type netBook struct {
	path string
	mu   sync.Mutex
	devs map[string][]model.Seen
}

func openBook(dir string) *netBook {
	b := &netBook{path: filepath.Join(dir, "networks.json"), devs: map[string][]model.Seen{}}
	if data, err := os.ReadFile(b.path); err == nil {
		json.Unmarshal(data, &b.devs)
	}
	return b
}

func sameNet(a, b model.WiFi) bool {
	if a.SSID != "" || b.SSID != "" {
		return a.SSID == b.SSID && strings.EqualFold(a.BSSID, b.BSSID)
	}
	return a.Subnet == b.Subnet && a.Cellular == b.Cellular
}

// saw records a sighting; true when it is news (a network not listed).
func (b *netBook) saw(id string, w model.WiFi, by string, at time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	ls := b.devs[id]
	news, save := true, true
	for i := range ls {
		if sameNet(ls[i].WiFi, w) {
			news = false
			save = at.Unix()-ls[i].At > 600 // keep the file quiet: every 10 minutes at most
			if w.Subnet != "" {
				ls[i].Subnet = w.Subnet
			}
			ls[i].By, ls[i].At = by, at.Unix()
		}
	}
	if news {
		ls = append(ls, model.Seen{WiFi: w, By: by, At: at.Unix()})
	}
	sort.Slice(ls, func(i, j int) bool { return ls[i].At > ls[j].At })
	if len(ls) > 6 {
		ls = ls[:6]
	}
	b.devs[id] = ls
	if save {
		data, _ := json.MarshalIndent(b.devs, "", " ")
		os.WriteFile(b.path, data, 0o600)
	}
	return news
}

func (b *netBook) of(id string) []model.Seen {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]model.Seen(nil), b.devs[id]...)
}

// Saw records that a device was reached from a network (by the hub, or by
// the phone "by"). Phones call it through the bus.
func (h *Hub) Saw(device string, w model.WiFi, by string) {
	if !w.Known() || w.Cellular && !w.OnWiFi {
		return
	}
	if h.book.saw(device, w, by, time.Now()) {
		h.publishDevice(device)
		h.publish(model.Event{Type: EvNetworks, DeviceID: device, Time: time.Now()})
	}
}

// Here is the network this hub is on (zero when unknown).
func (h *Hub) Here() model.WiFi {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.here
}

// netLoop keeps the hub's own network up to date, and notes the devices
// it reaches on its own network there.
func (h *Hub) netLoop() {
	defer h.wg.Done()
	if h.opts.WiFi == nil {
		return
	}
	t := time.NewTicker(5 * time.Minute)
	defer t.Stop()
	for {
		ctx, cancel := context.WithTimeout(h.ctx, 10*time.Second)
		w, err := h.opts.WiFi(ctx)
		cancel()
		if err == nil && w.Known() {
			h.mu.Lock()
			changed := h.here != w
			h.here = w
			h.info.Net = &w
			var local []string
			for id, rt := range h.devs {
				if rt.dev.Online && rt.route == "local" {
					local = append(local, id)
				}
			}
			h.mu.Unlock()
			for _, id := range local {
				h.Saw(id, w, "hub")
			}
			if changed {
				h.opts.Logf("this hub is on %s", w.Label())
			}
		}
		select {
		case <-h.ctx.Done():
			return
		case <-t.C:
		}
	}
}
