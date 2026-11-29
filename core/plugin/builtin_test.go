package plugin_test

import (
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
