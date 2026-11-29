package plugin_test

import (
	"fmt"
	"testing"

	"github.com/jose00735/koriot/core/model"
	"github.com/jose00735/koriot/core/plugin"
	"github.com/jose00735/koriot/plugins"
)

func TestBuiltinPlugins(t *testing.T) {
	ms, errs := plugin.LoadFS(plugins.FS, "plugins")
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	if len(ms) < 4 {
		t.Fatalf("only %d plugins", len(ms))
	}
	o := ms["tuya-outlet-metering"]
	st := o.FromRaw(plugin.Raw{"1": true, "19": 412.0, "20": 1203.0, "18": 345.0, "9": 0.0})
	if !st.Bool("switch", "on") {
		t.Fatal("switch")
	}
	if w, _ := st.Float("power_meter", "watts"); w != 41.2 {
		t.Fatalf("watts %v", w)
	}
	if a, _ := st.Float("power_meter", "amps"); a != 0.345 {
		t.Fatalf("amps %v", a)
	}
	raw, err := o.ToRaw(model.Command{Capability: "switch", Action: "toggle"}, st)
	if err != nil || raw["1"] != false {
		t.Fatalf("toggle %v %v", raw, err)
	}
	b := ms["tuya-bulb-rgbcct"]
	raw, err = b.ToRaw(model.Command{Capability: "color", Action: "set", Params: map[string]any{"h": 120.0, "s": 100.0, "v": 50.0}}, nil)
	if err != nil || raw["24"] != "007803e801f4" || raw["21"] != "colour" {
		t.Fatalf("colour %v %v", raw, err)
	}
}

func TestVTAOutletPlugin(t *testing.T) {
	ms, errs := plugin.LoadFS(plugins.FS, "plugins")
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	m := ms["tuya-outlet"]
	// state as captured from the pump outlet
	st := m.FromRaw(plugin.Raw{"1": false, "9": 0.0, "38": "memory", "40": "relay", "41": false})
	if st.Bool("switch", "on") || st["power_on_state"]["state"] != "last" || st["indicator"]["mode"] != "relay" {
		t.Fatalf("state %v", st)
	}
	for _, c := range []struct {
		cmd  model.Command
		want plugin.Raw
	}{
		{model.Command{Capability: "switch", Action: "set", Params: map[string]any{"on": true}}, plugin.Raw{"1": true}},
		{model.Command{Capability: "countdown", Action: "set", Params: map[string]any{"seconds": 60.0}}, plugin.Raw{"9": 60}},
		{model.Command{Capability: "power_on_state", Action: "set", Params: map[string]any{"state": "off"}}, plugin.Raw{"38": "off"}},
		{model.Command{Capability: "indicator", Action: "set", Params: map[string]any{"mode": "off"}}, plugin.Raw{"40": "none"}},
		{model.Command{Capability: "child_lock", Action: "set", Params: map[string]any{"on": true}}, plugin.Raw{"41": true}},
	} {
		raw, err := m.ToRaw(c.cmd, st)
		if err != nil || fmt.Sprint(raw) != fmt.Sprint(c.want) {
			t.Errorf("%s: got %v %v, want %v", c.cmd.Capability, raw, err, c.want)
		}
	}
}
