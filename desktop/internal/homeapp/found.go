package homeapp

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/jose00735/koriot/core/plugin"
)

// FoundDevice is a device whose ID and key appeared in a capture: in the
// app's decrypted traffic (Frida) or its plain network replies. The key never
// leaves this PC except to the hub it is added to.
type FoundDevice struct {
	Vendor     string `json:"vendor"` // tuya, ewelink
	Name       string `json:"name"`
	RemoteID   string `json:"remote_id"`
	ProductID  string `json:"product_id,omitempty"`
	Category   string `json:"category,omitempty"`
	KeyLen     int    `json:"key_len"`
	Plugin     string `json:"plugin,omitempty"` // suggested plugin
	PluginName string `json:"plugin_name,omitempty"`
	InHome     string `json:"in_home,omitempty"` // KorIoT device id when already added
	KeyChanged bool   `json:"key_changed,omitempty"`
	Home       string `json:"home,omitempty"`    // vendor-cloud home it is in
	Online     *bool  `json:"online,omitempty"`  // as the vendor cloud sees it
	Gateway    bool   `json:"gateway,omitempty"` // behind a gateway (Bluetooth/Zigbee): no direct Wi-Fi control
	key        string
}

// ScanSession reads a capture folder for device IDs and keys.
func ScanSession(dir string) ([]FoundDevice, error) {
	devs := map[string]*FoundDevice{}
	cats := map[string]string{} // productId -> Tuya category
	visit := func(v any) { walkFound(v, devs, cats) }
	opened := false
	for _, name := range []string{"frida.jsonl", "flows.jsonl"} {
		f, err := os.Open(filepath.Join(dir, name))
		if err != nil {
			continue
		}
		opened = true
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 1<<20), 64<<20)
		for sc.Scan() {
			line := sc.Bytes()
			if !bytes.Contains(line, []byte("ocalKey")) && !bytes.Contains(line, []byte("devicekey")) && !bytes.Contains(line, []byte("standardConfig")) {
				continue // cheap filter: most lines carry no device data
			}
			var rec map[string]any
			if json.Unmarshal(line, &rec) != nil {
				continue
			}
			for _, k := range []string{"output_text", "input_text", "data"} { // Frida plaintext, WebSocket text
				if s, ok := rec[k].(string); ok {
					if j, ok := embeddedJSON(s); ok {
						visit(j)
					}
					// long replies are cut short in Frida's log: read categories from the raw text too
					for _, m := range catRe.FindAllStringSubmatch(s, -1) {
						cats[m[1]] = m[2]
					}
				}
			}
			for _, k := range []string{"resp", "req", "data"} { // recorder bodies: {"json":…} or {"text":…}
				if b, ok := rec[k].(map[string]any); ok {
					if j, ok := b["json"]; ok {
						visit(j)
					} else if s, ok := b["text"].(string); ok {
						if j, ok := embeddedJSON(s); ok {
							visit(j)
						}
					}
				}
			}
		}
		f.Close()
	}
	if !opened {
		return nil, errors.New("this capture has no Frida or network records")
	}
	out := make([]FoundDevice, 0, len(devs))
	for _, d := range devs {
		if d.Category == "" {
			d.Category = cats[d.ProductID]
		}
		out = append(out, *d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

var catRe = regexp.MustCompile(`"id":"([A-Za-z0-9]+)","standardConfig":\{"category":"([a-z0-9]+)"`)

func embeddedJSON(s string) (any, bool) {
	i := strings.IndexAny(s, "{[")
	if i < 0 {
		return nil, false
	}
	var v any
	if json.Unmarshal([]byte(s[i:]), &v) != nil {
		return nil, false
	}
	return v, true
}

func str(m map[string]any, k string) string {
	s, _ := m[k].(string)
	return s
}

func walkFound(v any, devs map[string]*FoundDevice, cats map[string]string) {
	switch x := v.(type) {
	case []any:
		for _, e := range x {
			walkFound(e, devs, cats)
		}
	case map[string]any:
		// Tuya device: devId + localKey
		if id, key := str(x, "devId"), str(x, "localKey"); id != "" && key != "" {
			d := devs[id]
			if d == nil {
				d = &FoundDevice{Vendor: "tuya", RemoteID: id}
				devs[id] = d
			}
			if n := str(x, "name"); n != "" {
				d.Name = n
			}
			if p := str(x, "productId"); p != "" {
				d.ProductID = p
			}
			if c := str(x, "category"); c != "" {
				d.Category = c
			}
			d.key, d.KeyLen = key, len(key)
		}
		// eWeLink device: deviceid + devicekey
		if id, key := str(x, "deviceid"), str(x, "devicekey"); id != "" && key != "" {
			d := devs[id]
			if d == nil {
				d = &FoundDevice{Vendor: "ewelink", RemoteID: id}
				devs[id] = d
			}
			if n := str(x, "name"); n != "" {
				d.Name = n
			}
			if p := str(x, "productModel"); p != "" {
				d.ProductID = p
			}
			d.key, d.KeyLen = key, len(key)
		}
		// Tuya product description: id + standardConfig.category
		if sc, ok := x["standardConfig"].(map[string]any); ok {
			if id, c := str(x, "id"), str(sc, "category"); id != "" && c != "" {
				cats[id] = c
			}
		}
		for _, e := range x {
			walkFound(e, devs, cats)
		}
	}
}

// suggest picks the plugin for a found device: by product ID, then category.
func suggest(d *FoundDevice, ms []*plugin.Manifest) *plugin.Manifest {
	has := func(m *plugin.Manifest, key, v string) bool {
		list, _ := m.Match[key].([]any)
		for _, x := range list {
			if fmt.Sprint(x) == v {
				return true
			}
		}
		return false
	}
	if d.Vendor == "ewelink" {
		for _, m := range ms {
			if strings.HasPrefix(m.RouteDrivers()["local"], "ewelink") && (has(m, "models", d.ProductID) || has(m, "ewelink_uiid", d.Category)) {
				return m
			}
		}
		return nil
	}
	if d.Vendor != "tuya" {
		return nil
	}
	for _, m := range ms {
		if m.RouteDrivers()["local"] == "tuya-local" && d.ProductID != "" && has(m, "product_ids", d.ProductID) {
			return m
		}
	}
	for _, m := range ms {
		if m.RouteDrivers()["local"] == "tuya-local" && d.Category != "" && has(m, "tuya_category", d.Category) {
			return m
		}
	}
	return nil
}

func (m *Manager) sessionDir(name string) (string, error) {
	if m.eng == nil || name == "" || filepath.Base(name) != name || strings.HasPrefix(name, ".") {
		return "", errors.New("unknown capture")
	}
	dir := filepath.Join(m.eng.Paths().Captures, name)
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return "", errors.New("unknown capture")
	}
	return dir, nil
}

// Found lists the devices in a capture, with a plugin suggestion and whether
// they are already in the home (from the active hub's view).
func (m *Manager) Found(session string) ([]FoundDevice, error) {
	dir, err := m.sessionDir(session)
	if err != nil {
		return nil, err
	}
	found, err := ScanSession(dir)
	if err != nil {
		return nil, err
	}
	m.markFound(found)
	return found, nil
}

// markFound adds plugin suggestions and whether each device is already in the
// home (from the active hub's view).
func (m *Manager) markFound(found []FoundDevice) {
	ms := m.Local.Plugins()
	var cfg struct {
		Devices []struct {
			ID       string `json:"id"`
			RemoteID string `json:"remote_id"`
			Key      string `json:"key"`
		} `json:"devices"`
	}
	m.homeCall("GET", "/config?secrets=1", nil, &cfg)
	for i := range found {
		d := &found[i]
		if p := suggest(d, ms); p != nil {
			d.Plugin, d.PluginName = p.ID, p.Name
		}
		if d.Gateway {
			d.Plugin, d.PluginName = "", ""
		}
		for _, c := range cfg.Devices {
			if c.RemoteID == d.RemoteID {
				d.InHome, d.KeyChanged = c.ID, c.Key != d.key
			}
		}
	}
}

// AddFound adds a found device to the home (or updates its key).
func (m *Manager) AddFound(session, remoteID, name, room, pluginID string) (string, error) {
	dir, err := m.sessionDir(session)
	if err != nil {
		return "", err
	}
	found, err := ScanSession(dir)
	if err != nil {
		return "", err
	}
	var d *FoundDevice
	for i := range found {
		if found[i].RemoteID == remoteID {
			d = &found[i]
		}
	}
	if d == nil {
		return "", errors.New("that device is not in this capture")
	}
	return m.addFound(d, name, room, pluginID)
}

// addFound adds a device to the home, or updates the key of the one already there.
func (m *Manager) addFound(d *FoundDevice, name, room, pluginID string) (string, error) {
	one := []FoundDevice{*d}
	m.markFound(one)
	if one[0].InHome != "" {
		body, _ := json.Marshal(map[string]string{"key": d.key})
		if err := m.homeCall("PATCH", "/devices/"+one[0].InHome, body, nil); err != nil {
			return "", err
		}
		return one[0].InHome, nil
	}
	if d.Gateway {
		return "", errors.New("this device sits behind a gateway (Bluetooth/Zigbee): KorIoT can't control it directly yet")
	}
	if pluginID == "" {
		return "", errors.New("choose the device type")
	}
	if strings.TrimSpace(name) == "" {
		name = d.Name
	}
	body, _ := json.Marshal(map[string]any{"name": name, "room": room, "plugin": pluginID, "remote_id": d.RemoteID, "key": d.key})
	var out struct{ ID string }
	if err := m.homeCall("POST", "/devices", body, &out); err != nil {
		return "", err
	}
	return out.ID, nil
}

// homeCall calls the active hub's API (this PC or the paired one) in-process.
func (m *Manager) homeCall(method, path string, body []byte, out any) error {
	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, req)
	if rec.Code >= 300 {
		var e struct{ Error string }
		json.Unmarshal(rec.Body.Bytes(), &e)
		if e.Error == "" {
			e.Error = http.StatusText(rec.Code)
		}
		return errors.New(e.Error)
	}
	if out != nil {
		return json.Unmarshal(rec.Body.Bytes(), out)
	}
	return nil
}
