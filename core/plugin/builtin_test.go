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

func TestOZOMBulbPlugin(t *testing.T) {
	ms, errs := plugin.LoadFS(plugins.FS, "plugins")
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	m := ms["tuya-bulb-rgbcct"]
	// colour mode, as the bulb reported after "brightness 50%"
	colour := m.FromRaw(plugin.Raw{"20": true, "21": "colour", "22": 1000.0, "23": 0.0, "24": "00e303e801f6"})
	if colour["brightness"]["mode"] != "colour" || colour["brightness"]["level"] != 50.0 || colour["color"]["h"] != 227.0 {
		t.Fatalf("colour state %v", colour)
	}
	white := m.FromRaw(plugin.Raw{"20": true, "21": "white", "22": 505.0, "23": 1000.0, "24": "00e303e801f6"})
	if white["brightness"]["level"] != 50.0 || white["color_temp"]["kelvin"] != 6500.0 {
		t.Fatalf("white state %v", white)
	}
	scene := m.FromRaw(plugin.Raw{"21": "scene", "25": "030e0d0000000000000001f401f4"})
	if scene["light_effect"]["effect"] != "Leisure" {
		t.Fatalf("scene state %v", scene)
	}
	if st := m.FromRaw(plugin.Raw{"25": "0b0e0d0000000000000001f401f4"}); st["light_effect"]["effect"] != "custom" {
		t.Fatalf("custom scene %v", st)
	}
	for _, c := range []struct {
		name string
		st   model.State
		cmd  model.Command
		want plugin.Raw
	}{
		{"power", white, model.Command{Capability: "switch", Action: "set", Params: map[string]any{"on": false}}, plugin.Raw{"20": false}},
		{"warm white", white, model.Command{Capability: "color_temp", Action: "set", Params: map[string]any{"kelvin": 2700.0}}, plugin.Raw{"21": "white", "23": 0}},
		{"cold white", white, model.Command{Capability: "color_temp", Action: "set", Params: map[string]any{"kelvin": 6500.0}}, plugin.Raw{"21": "white", "23": 1000}},
		{"white brightness", white, model.Command{Capability: "brightness", Action: "set", Params: map[string]any{"level": 100.0}}, plugin.Raw{"22": 1000}},
		{"colour brightness", colour, model.Command{Capability: "brightness", Action: "set", Params: map[string]any{"level": 100.0}}, plugin.Raw{"24": "00e303e803e8"}},
		{"scene brightness", scene, model.Command{Capability: "brightness", Action: "set", Params: map[string]any{"level": 10.0}}, plugin.Raw{"21": "white", "22": 109}},
		{"green keeps level", colour, model.Command{Capability: "color", Action: "set", Params: map[string]any{"h": 130.0, "s": 100.0}}, plugin.Raw{"21": "colour", "24": "008203e801f6"}},
		{"scene", white, model.Command{Capability: "light_effect", Action: "set", Params: map[string]any{"effect": "Read"}}, plugin.Raw{"21": "scene", "25": "010e0d0000000000000003e801f4"}},
		{"countdown", white, model.Command{Capability: "countdown", Action: "set", Params: map[string]any{"seconds": 60.0}}, plugin.Raw{"26": 60}},
	} {
		raw, err := m.ToRaw(c.cmd, c.st)
		if err != nil || fmt.Sprint(raw) != fmt.Sprint(c.want) {
			t.Errorf("%s: got %v %v, want %v", c.name, raw, err, c.want)
		}
	}
}
