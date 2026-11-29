package labapp

import "strings"

// App is a vendor app the Lab knows by name, so its package doesn't have to
// be typed in.
type App struct {
	Name    string `json:"name"`
	Package string `json:"package"`
	Devices string `json:"devices"` // what it controls in this home
	Kind    string `json:"kind"`    // default device kind for captures
}

// KnownApps are the vendor apps of this home's devices.
var KnownApps = []App{
	{Name: "VTA+", Package: "com.smart.vta", Devices: "smart plugs", Kind: "outlet"},
	{Name: "OZOM 2.0", Package: "com.roc_connect.rocapp.smarthome.ozom", Devices: "RGB bulbs", Kind: "light"},
	{Name: "eWeLink", Package: "com.coolkit", Devices: "Sonoff", Kind: "outlet"},
}

// appHint names the known apps for prompts: "VTA+ is com.smart.vta, …".
func appHint() string {
	var parts []string
	for _, a := range KnownApps {
		parts = append(parts, a.Name+" is "+a.Package)
	}
	return strings.Join(parts, ", ")
}

// knownFirst orders pkgs with the known apps (and def) first.
func knownFirst(pkgs []string, def string) []string {
	have := map[string]bool{}
	for _, p := range pkgs {
		have[p] = true
	}
	var out []string
	seen := map[string]bool{}
	add := func(p string) {
		if p != "" && !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	add(def)
	for _, a := range KnownApps {
		if have[a.Package] {
			add(a.Package)
		}
	}
	for _, p := range pkgs {
		add(p)
	}
	return out
}
