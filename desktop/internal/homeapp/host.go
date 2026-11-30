package homeapp

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jose00735/koriot/core/api"
	"github.com/jose00735/koriot/core/bus"
	"github.com/jose00735/koriot/core/driver/samsungspp"
	"github.com/jose00735/koriot/core/plugin"
)

// The phone side of hosted devices (core/bus/hosted.go): while this phone
// works through another hub (as a family member, or the owner's phone paired
// with the PC), it reports the devices near it and reaches the ones the hub
// gives it — at home over the hub's bus, away through the cloud relays.

func (m *Manager) hostLoop() {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	m.hostStep()
	for {
		select {
		case <-m.stop:
			return
		case <-t.C:
			m.hostStep()
		}
	}
}

func (m *Manager) hostStep() {
	m.hostMu.Lock()
	defer m.hostMu.Unlock()
	ds := m.snapshot()
	var rem Remote
	found := false
	for _, r := range ds.Remotes {
		if r.ID == ds.Active {
			rem, found = r, true
		}
	}
	m.mu.Lock()
	cur, curFor := m.agent, m.agentFor
	m.mu.Unlock()
	if !found {
		if cur != nil {
			m.stopAgent()
		}
		return
	}
	if cur != nil && curFor == rem.ID {
		return
	}
	if cur != nil {
		m.stopAgent()
	}
	hostID := rem.PhoneID
	if !rem.Member || hostID == "" {
		hostID = ds.LocalID // the owner's phone hosts under its own hub id
	}
	path := filepath.Join(m.dir, "hosting-"+safeName.ReplaceAllString(rem.ID, "_")+".json")
	var hs bus.Hosting
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	err := remoteCall(ctx, rem, "GET", "/hosting?host="+hostID, nil, &hs)
	cancel()
	if err == nil {
		data, _ := json.Marshal(hs)
		os.WriteFile(path, data, 0o600)
	} else if data, rerr := os.ReadFile(path); rerr == nil { // away from home: what we got last time
		json.Unmarshal(data, &hs)
	} else {
		return
	}
	if len(hs.Key.Key) == 0 {
		return
	}
	lan := ""
	if h, _, err := net.SplitHostPort(rem.Addr); err == nil && hs.Port > 0 {
		lan = net.JoinHostPort(h, fmt.Sprint(hs.Port))
	}
	ps := map[string]*plugin.Manifest{}
	for _, p := range m.Local.Plugins() {
		ps[p.ID] = p
	}
	a := &bus.Agent{Hosting: hs, LAN: lan, Token: rem.Token, Name: m.phoneName(), Plugins: ps, Nearby: m.nearby,
		Logf: func(f string, x ...any) { m.log("info", fmt.Sprintf(f, x...)) }}
	a.Start()
	m.mu.Lock()
	m.agent, m.agentFor = a, rem.ID
	m.mu.Unlock()
	m.log("info", "this phone reports its nearby devices to "+rem.Name)
}

func (m *Manager) stopAgent() {
	m.mu.Lock()
	a := m.agent
	m.agent, m.agentFor = nil, ""
	m.mu.Unlock()
	if a != nil {
		a.Stop()
	}
}

// phoneName is how the owner sees this phone: "Ana's phone".
func (m *Manager) phoneName() string {
	var s Setup
	if data, err := os.ReadFile(m.setupPath()); err == nil {
		json.Unmarshal(data, &s)
	}
	if n := strings.TrimSpace(s.Name); n != "" {
		return n + "'s phone"
	}
	return "A family phone"
}

// nearby is what this phone can reach: Tuya devices on its Wi-Fi and its
// paired Bluetooth devices (with the plugin that drives each, when known).
func (m *Manager) nearby(ctx context.Context) (wifi, bt []map[string]any) {
	if fs, err := m.Local.Discover(ctx); err == nil {
		for _, f := range fs {
			var x map[string]any
			b, _ := json.Marshal(f)
			json.Unmarshal(b, &x)
			wifi = append(wifi, x)
		}
	}
	if ps, err := samsungspp.PairedDevices(ctx); err == nil {
		for _, d := range api.BluetoothMatches(ps, m.Local.Plugins(), nil) {
			bt = append(bt, map[string]any{"name": d.Name, "mac": d.MAC, "plugin": d.Plugin, "plugin_name": d.PluginName})
		}
	}
	return wifi, bt
}

// HostingState is shown in a family member's Settings.
func (m *Manager) HostingState() map[string]any {
	m.mu.Lock()
	a := m.agent
	m.mu.Unlock()
	if a == nil {
		return map[string]any{"running": false}
	}
	return map[string]any{"running": true, "connected": a.Connected(), "hosted": a.Hosted()}
}
