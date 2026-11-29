package hub_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jose00735/koriot/core/api"
	"github.com/jose00735/koriot/core/hub"
	"github.com/jose00735/koriot/core/plugin"
	"github.com/jose00735/koriot/plugins"
)

func TestHubThroughAPI(t *testing.T) {
	ms, errs := plugin.LoadFS(plugins.FS, "p")
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	h, err := hub.New(hub.Options{DataDir: t.TempDir(), Plugins: ms, ID: "hub-test", Name: "Test"})
	if err != nil {
		t.Fatal(err)
	}
	h.Start()
	defer h.Stop()
	ts := httptest.NewServer((&api.Server{H: h, Token: "secret"}).Handler())
	defer ts.Close()
	call := func(method, path string, body any, out any) int {
		var rd *bytes.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rd = bytes.NewReader(b)
		} else {
			rd = bytes.NewReader(nil)
		}
		req, _ := http.NewRequest(method, ts.URL+path, rd)
		req.Header.Set("Authorization", "Bearer secret")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if out != nil {
			json.NewDecoder(res.Body).Decode(out)
		}
		return res.StatusCode
	}
	if code := call("GET", "/state", nil, nil); code != 200 {
		t.Fatalf("state %d", code)
	}
	req, _ := http.NewRequest("GET", ts.URL+"/state", nil)
	if res, _ := http.DefaultClient.Do(req); res.StatusCode != 401 {
		t.Fatalf("no token: %d", res.StatusCode)
	}
	var added struct{ ID string }
	if code := call("POST", "/devices", map[string]any{"name": "Desk lamp plug", "room": "Bedroom", "plugin": "sim-outlet", "options": map[string]string{"load_w": "40"}}, &added); code != 200 || added.ID != "desk-lamp-plug" {
		t.Fatalf("add %d %v", code, added)
	}
	if code := call("POST", "/rules", map[string]any{"name": "Lamp limit", "enabled": true, "kind": "max_on", "device_id": added.ID, "minutes": 30}, nil); code != 200 {
		t.Fatalf("rule %d", code)
	}
	if code := call("POST", "/command", map[string]any{"device_id": added.ID, "capability": "switch", "action": "set", "params": map[string]any{"on": true}}, nil); code != 200 {
		t.Fatalf("command %d", code)
	}
	var netv struct {
		Traces []struct{ Layer, Title, Device string }
	}
	call("GET", "/net", nil, &netv)
	var cmdT, devT bool
	for _, x := range netv.Traces {
		cmdT = cmdT || (x.Layer == "command" && strings.Contains(x.Title, `switch.set {"on":true} → {"1":true}`))
		devT = devT || (x.Layer == "device" && strings.Contains(x.Title, `set {"1":true}`))
	}
	if !cmdT || !devT {
		t.Fatalf("console traces %+v", netv.Traces)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		var st api.State
		call("GET", "/state", nil, &st)
		d := st.Devices[0]
		cd, _ := d.State.Float("countdown", "seconds")
		if d.State.Bool("switch", "on") && cd == 1800 {
			w, _ := d.State.Float("power_meter", "watts")
			if w < 30 || w > 50 {
				t.Fatalf("watts %v", w)
			}
			break // on, and the max on-time was written into the device's own countdown
		}
		if time.Now().After(deadline) {
			t.Fatalf("device state %+v", d.State)
		}
		time.Sleep(100 * time.Millisecond)
	}
	var e hub.Energy
	call("GET", "/energy/"+added.ID+"?range=1h", nil, &e)
	if e.Minutes == 0 || e.Currency != "COP" {
		t.Fatalf("energy %+v", e)
	}
	var cfg map[string]any
	call("GET", "/config", nil, &cfg)
	if cfg["version"].(float64) < 3 {
		t.Fatalf("config version %v", cfg["version"])
	}
}
