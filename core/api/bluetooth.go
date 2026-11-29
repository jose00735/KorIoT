package api

import (
	"fmt"
	"sort"
	"strings"

	"github.com/jose00735/koriot/core/driver/samsungspp"
	"github.com/jose00735/koriot/core/plugin"
	"github.com/jose00735/koriot/core/store"
)

// BTDevice is a paired Bluetooth device and what KorIoT can do with it.
type BTDevice struct {
	samsungspp.Paired
	Plugin     string `json:"plugin,omitempty"`     // a plugin that drives it
	PluginName string `json:"plugin_name,omitempty"`
	Configured string `json:"configured,omitempty"` // the KorIoT device already using it
}

// BluetoothMatches pairs each paired device with the plugin that drives it
// (by the names in the plugin's match.bt_names and match.models), compatible
// ones first.
func BluetoothMatches(ps []samsungspp.Paired, ms []*plugin.Manifest, devs []store.DeviceConfig) []BTDevice {
	out := make([]BTDevice, 0, len(ps))
	for _, p := range ps {
		d := BTDevice{Paired: p}
		name := strings.ToLower(p.Name)
	plugins:
		for _, m := range ms {
			if m.Routes["ble"] == "" && m.Driver != "samsung-spp" {
				continue
			}
			for _, key := range []string{"bt_names", "models"} {
				list, _ := m.Match[key].([]any)
				for _, x := range list {
					n := strings.ToLower(fmt.Sprint(x))
					if n != "" && (strings.Contains(name, n) || strings.Contains(n, name) && name != "") {
						d.Plugin, d.PluginName = m.ID, m.Name
						break plugins
					}
				}
			}
		}
		for _, c := range devs {
			if strings.EqualFold(c.Address, p.MAC) {
				d.Configured = c.ID
			}
		}
		out = append(out, d)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Plugin != "" && out[j].Plugin == "" })
	return out
}
