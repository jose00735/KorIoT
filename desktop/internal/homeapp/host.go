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
	"github.com/jose00735/koriot/core/wifinet"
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
	hostID := rem.PhoneID
	if !rem.Member || hostID == "" {
		hostID = ds.LocalID // the owner's phone hosts under its own hub id
	}
	path := filepath.Join(m.dir, "hosting-"+safeName.ReplaceAllString(rem.ID, "_")+".json")
	fetch := func() (bus.Hosting, []byte, error) {
		var hs bus.Hosting
		// a family phone's first call can take a few seconds: the hub makes its relay logins
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		err := remoteCall(ctx, rem, "GET", "/hosting?host="+hostID, nil, &hs)
		data, _ := json.Marshal(bus.Hosting{Host: hs.Host, Home: hs.Home, Key: hs.Key, Relays: hs.Relays, Port: hs.Port})
		return hs, data, err
	}
	if cur != nil && curFor == rem.ID {
		m.flushDirect() // reports of direct orders made while the hub was away
		// running: every few minutes ask the hub again, and start over when
		// the relays, their logins, the bus port or the key changed
		m.mu.Lock()
		due := time.Since(m.hostAt) >= 5*time.Minute
		m.mu.Unlock()
		if !due {
			return
		}
		hs, data, err := fetch()
		m.mu.Lock()
		m.hostAt = time.Now()
		same := string(data) == string(m.hostHave)
		m.mu.Unlock()
		if err != nil || same {
			return
		}
		os.WriteFile(path, data, 0o600)
		m.stopAgent()
		m.startAgent(rem, hs, data)
		m.log("info", "the hub's relays changed: this phone reconnected with the new ones")
		return
	}
	if cur != nil {
		m.stopAgent()
	}
	hs, data, err := fetch()
	if err == nil {
		os.WriteFile(path, data, 0o600)
	} else if saved, rerr := os.ReadFile(path); rerr == nil { // away from home: what we got last time
		json.Unmarshal(saved, &hs)
		data = saved
	} else {
		return
	}
	for _, n := range hs.Notes {
		m.log("warn", "relay: "+n)
	}
	if m.startAgent(rem, hs, data) {
		m.log("info", "this phone reports its nearby devices to "+rem.Name)
	}
}

func (m *Manager) startAgent(rem Remote, hs bus.Hosting, have []byte) bool {
	if len(hs.Key.Key) == 0 {
		return false
	}
	lan := ""
	if h, _, err := net.SplitHostPort(rem.Addr); err == nil && hs.Port > 0 {
		lan = net.JoinHostPort(h, fmt.Sprint(hs.Port))
	}
	ps := map[string]*plugin.Manifest{}
	for _, p := range m.Local.Plugins() {
		ps[p.ID] = p
	}
	hubID := rem.ID
	a := &bus.Agent{Hosting: hs, LAN: lan, Token: rem.Token, Name: m.phoneName(), Plugins: ps, Nearby: m.nearby,
		Logf:     func(f string, x ...any) { m.log("info", fmt.Sprintf(f, x...)) },
		OnDirect: func(l bus.DirectList) { m.onDirect(hubID, l); m.flushDirect() },
		WiFi:     wifinet.Current}
	a.Start()
	m.mu.Lock()
	m.agent, m.agentFor = a, rem.ID
	m.hostAt, m.hostHave = time.Now(), have
	m.mu.Unlock()
	return true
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
		m.seenTuya(wifi)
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
