package homeapp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"github.com/jose00735/koriot/core/verbose"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/jose00735/koriot/core/actlog"
	"github.com/jose00735/koriot/core/bus"
	"github.com/jose00735/koriot/core/model"
	"github.com/jose00735/koriot/core/plugin"
	"github.com/jose00735/koriot/core/wifinet"
)

// Direct control on a family phone (core/bus/direct.go): when the owner
// ticked "direct" for this person, the hub sends this phone the devices it
// may control itself. An order for one of them is carried out by the phone
// when it reaches the device (it is on the device's network); otherwise it
// goes to the hub as usual, where the person's relay setting applies.

type directState struct {
	mu     sync.Mutex
	list   bus.DirectList
	forHub string
	miss   map[string]time.Time // device → when this phone last failed to reach it
	ips    map[string]string    // Tuya id → IP seen on this phone's Wi-Fi
	outbox []bus.DirectDone     // reports the hub hasn't got yet
}

func (m *Manager) directPath(hub string) string {
	return filepath.Join(m.dir, "direct-"+safeName.ReplaceAllString(hub, "_")+".json")
}

// onDirect keeps the list the hub sent (with device keys: app-private file).
func (m *Manager) onDirect(hub string, l bus.DirectList) {
	d := &m.direct
	d.mu.Lock()
	d.list, d.forHub = l, hub
	d.mu.Unlock()
	data, _ := json.Marshal(l)
	os.WriteFile(m.directPath(hub), data, 0o600)
	if len(l.Devices) > 0 {
		m.log("info", fmt.Sprintf("this phone may control %d device(s) directly on their Wi-Fi", len(l.Devices)))
	}
}

func (m *Manager) directList(hub string) bus.DirectList {
	d := &m.direct
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.forHub != hub {
		d.list, d.forHub = bus.DirectList{}, hub
		if data, err := os.ReadFile(m.directPath(hub)); err == nil {
			json.Unmarshal(data, &d.list)
		}
	}
	return d.list
}

// seenTuya remembers where this phone saw Tuya devices on its Wi-Fi.
func (m *Manager) seenTuya(wifi []map[string]any) {
	d := &m.direct
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.ips == nil {
		d.ips = map[string]string{}
	}
	for _, f := range wifi {
		id, _ := f["gwId"].(string)
		ip, _ := f["ip"].(string)
		if id != "" && ip != "" {
			d.ips[id] = ip
		}
	}
}

// away answers the app: the device isn't reachable from here, so it can
// tell the person and ask whether to send the order through the hub.
func away(w http.ResponseWriter, dd bus.DirectDevice, cur model.WiFi, last *model.Seen, reason string) {
	out := map[string]any{"away": true, "reason": reason, "device_id": dd.Config.ID, "device_name": dd.Config.Name,
		"here": cur.Label(), "relay": dd.Relay}
	if last != nil {
		out["seen_on"], out["seen_at"], out["seen_by"] = last.Label(), last.At, last.By
	}
	writeJSON(w, out)
}

// tryDirect handles a /command body for a direct device: it carries it out
// itself when the phone is on the device's network, or tells the app the
// device is elsewhere (the app then asks before sending it through the hub).
// False: not a direct device (or not allowed now): send it to the hub.
func (m *Manager) tryDirect(w http.ResponseWriter, rem Remote, body []byte) bool {
	var cmd model.Command
	var via struct {
		Via string `json:"via"`
	}
	if json.Unmarshal(body, &cmd) != nil || cmd.DeviceID == "" {
		return false
	}
	if json.Unmarshal(body, &via); via.Via == "hub" { // the person chose to send it through the hub
		return false
	}
	l := m.directList(rem.ID)
	dd, err := bus.DirectAllowed(l, cmd, time.Now())
	if err != nil {
		verbose.Logf(verbose.Process, "%s.%s on %s: through the hub (%v)", cmd.Capability, cmd.Action, cmd.DeviceID, err)
		return false
	}
	wctx, wcancel := context.WithTimeout(context.Background(), 4*time.Second)
	cur, _ := wifinet.Current(wctx)
	wcancel()
	d := &m.direct
	d.mu.Lock()
	missed := !d.miss[cmd.DeviceID].IsZero() && time.Since(d.miss[cmd.DeviceID]) < time.Minute
	if ip := d.ips[dd.Config.RemoteID]; ip != "" {
		dd.Config.Address = ip // where it is on this Wi-Fi (another house has other addresses)
	}
	d.mu.Unlock()
	// on its Wi-Fi? The networks it was seen on say it at once.
	verdict, last := wifinet.Place(dd.Networks, cur, dd.Config.Address)
	seenOn := []string{}
	for _, n := range dd.Networks {
		seenOn = append(seenOn, n.Label()+" "+n.BSSID)
	}
	verbose.Logf(verbose.Process, "%s.%s on %s: this phone is on %s %s (%s); the device was seen on %v at %s → %s (relay %s)",
		cmd.Capability, cmd.Action, dd.Config.Name, cur.Label(), cur.BSSID, cur.Subnet, seenOn, dd.Config.Address, verdict, dd.Relay)
	if verdict == wifinet.Away {
		away(w, dd, cur, last, "elsewhere")
		return true
	}
	if missed { // it didn't answer here a moment ago: don't wait again
		away(w, dd, cur, last, "no_answer")
		return true
	}
	var man *plugin.Manifest
	for _, p := range m.Local.Plugins() {
		if p.ID == dd.Config.Plugin {
			man = p
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	start := time.Now()
	st, err := bus.RunDirect(ctx, dd, man, cmd, 2500*time.Millisecond)
	if err != nil {
		d.mu.Lock()
		if d.miss == nil {
			d.miss = map[string]time.Time{}
		}
		d.miss[cmd.DeviceID] = time.Now()
		d.mu.Unlock()
		m.log("info", fmt.Sprintf("%s didn't answer on %s: %v", dd.Config.Name, cur.Label(), err))
		away(w, dd, cur, last, "no_answer")
		return true
	}
	d.mu.Lock()
	delete(d.miss, cmd.DeviceID)
	d.mu.Unlock()
	order := actlog.Order{Type: "cmd", ID: fmt.Sprintf("%s/%d", rem.PhoneID, start.UnixNano()), Peer: rem.PhoneID, TS: start.Unix(),
		Device: cmd.DeviceID, Capability: cmd.Capability, Action: cmd.Action, Params: cmd.Params, Exec: "self"}
	res := actlog.Result{Type: "res", ID: order.ID, By: rem.PhoneID, Route: "direct-lan", Result: "ok", State: flatState(st), TS: time.Now().Unix()}
	m.reportDirect(bus.DirectDone{Order: order, Result: res, Net: cur})
	writeJSON(w, map[string]any{"ok": true, "route": "direct", "state": st})
	return true
}

func flatState(st model.State) map[string]any {
	out := map[string]any{}
	for k, v := range st {
		out[k] = v
	}
	return out
}

// reportDirect sends a report now, or keeps it until the hub is reachable.
func (m *Manager) reportDirect(r bus.DirectDone) {
	d := &m.direct
	d.mu.Lock()
	d.outbox = append(d.outbox, r)
	if len(d.outbox) > 500 {
		d.outbox = d.outbox[len(d.outbox)-500:]
	}
	d.mu.Unlock()
	m.flushDirect()
}

func (m *Manager) flushDirect() {
	m.mu.Lock()
	a := m.agent
	m.mu.Unlock()
	if a == nil || !a.Connected() {
		return
	}
	d := &m.direct
	d.mu.Lock()
	out := d.outbox
	d.outbox = nil
	d.mu.Unlock()
	var keep []bus.DirectDone
	for _, r := range out {
		if err := a.ReportDirect(r); err != nil {
			keep = append(keep, r)
		}
	}
	if len(keep) > 0 {
		d.mu.Lock()
		d.outbox = append(keep, d.outbox...)
		d.mu.Unlock()
	}
}

// directCommand wraps the hub proxy: family phones try their direct devices first.
func (m *Manager) directCommand(w http.ResponseWriter, r *http.Request, rem Remote) bool {
	if r.Method != http.MethodPost || r.URL.Path != "/command" || !rem.Member {
		return false
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		return false
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	r.ContentLength = int64(len(body))
	if m.tryDirect(w, rem, body) {
		return true
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	return false
}
