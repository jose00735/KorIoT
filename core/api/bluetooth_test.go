package api

import (
	"testing"

	"github.com/jose00735/koriot/core/driver/samsungspp"
	"github.com/jose00735/koriot/core/plugin"
	"github.com/jose00735/koriot/core/store"
	"github.com/jose00735/koriot/plugins"
)

func TestBluetoothMatches(t *testing.T) {
	ms, errs := plugin.LoadFS(plugins.FS, "builtin")
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	var list []*plugin.Manifest
	for _, m := range ms {
		list = append(list, m)
	}
	ps := []samsungspp.Paired{{Name: "Galaxy Buds2", MAC: "00:11:22:33:44:66"}, {Name: "[AV] Samsung MX-T50", MAC: "00:11:22:33:44:55"}}
	got := BluetoothMatches(ps, list, []store.DeviceConfig{{ID: "spk", Address: "00:11:22:33:44:55"}})
	if got[0].Plugin != "samsung-mx-t50" || got[0].Configured != "spk" || got[1].Plugin != "" {
		t.Fatalf("%+v", got)
	}
}
