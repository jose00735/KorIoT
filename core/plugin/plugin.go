// Package plugin loads declarative device plugins (plugins/<id>/plugin.json)
// and maps capability commands to raw driver values and back.
package plugin

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/jose00735/koriot/core/model"
)

const SchemaV1 = "koriot.plugin/v1"

// Binding ties one capability field to one raw driver value.
type Binding struct {
	Key       string         `json:"key"`
	Kind      string         `json:"kind"` // bool, int, string, enum, tuya_hsv_hex, rgb_hex, bytes_hex
	RawMin    *float64       `json:"raw_min,omitempty"`
	RawMax    *float64       `json:"raw_max,omitempty"`
	Scale     float64        `json:"scale,omitempty"` // capability = raw * scale
	KelvinMin float64        `json:"kelvin_min,omitempty"`
	KelvinMax float64        `json:"kelvin_max,omitempty"`
	Map       map[string]any `json:"map,omitempty"` // capability value -> raw value
	Service   string         `json:"service,omitempty"`
	Write     string         `json:"write,omitempty"`  // bytes_hex template for commands
	Notify    string         `json:"notify,omitempty"` // bytes_hex template for state
	Unit      string         `json:"unit,omitempty"`
	// tuya_light_level: brightness lives in Key (white mode, raw_min..raw_max)
	// or in the V of the colour data at ColourKey, depending on ModeKey.
	ModeKey   string `json:"mode_key,omitempty"`
	ColourKey string `json:"colour_key,omitempty"`
}

// RawValue is an extra raw write that accompanies a capability (e.g. Tuya work_mode).
type RawValue struct {
	Key   string `json:"key"`
	Value any    `json:"value"`
}

// CapabilitySpec binds one capability.
type CapabilitySpec struct {
	Type     string              `json:"type"`
	Bind     *Binding            `json:"bind,omitempty"`
	Fields   map[string]*Binding `json:"fields,omitempty"`
	Requires []RawValue          `json:"requires,omitempty"`
	Native   bool                `json:"native,omitempty"`
	Effects  []string            `json:"effects,omitempty"` // for light_effect: names the device knows
}

// Manifest is plugin.json.
type Manifest struct {
	Schema       string            `json:"schema"`
	ID           string            `json:"id"`
	Name         string            `json:"name"`
	Version      string            `json:"version"`
	Vendors      []string          `json:"vendors,omitempty"`
	Driver       string            `json:"driver"`
	Routes       map[string]string `json:"routes,omitempty"` // route -> driver family (local, ble, cloud)
	Kind         string            `json:"kind"`
	Match        map[string]any    `json:"match,omitempty"`
	Capabilities []CapabilitySpec  `json:"capabilities"`
	Provenance   map[string]string `json:"provenance,omitempty"`
	Options      map[string]string `json:"options,omitempty"` // driver options, e.g. tuya protocol version
	Notes        string            `json:"notes,omitempty"`
	Dir          string            `json:"-"`
}

var idRe = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

var drivers = map[string]bool{"tuya-local": true, "tuya-ble": true, "tuya-cloud": true,
	"ewelink-lan": true, "ewelink-cloud": true, "ble-gatt": true, "mqtt": true,
	"http": true, "ir": true, "sim": true, "samsung-spp": true}

// Route names, in the order the hub tries them at home.
var Routes = []string{"local", "ble", "cloud"}

var kinds = map[string]bool{"light": true, "outlet": true, "meter": true, "speaker": true, "climate": true,
	"tv": true, "sensor": true, "other": true}

var bindKinds = map[string]bool{"tuya_light_level": true, "bool": true, "int": true, "string": true, "enum": true,
	"tuya_hsv_hex": true, "bytes_hex": true, "rgb_hex": true}

// Validate checks a manifest for structural mistakes.
func (m *Manifest) Validate() error {
	var errs []string
	if m.Schema != SchemaV1 {
		errs = append(errs, fmt.Sprintf("schema must be %q", SchemaV1))
	}
	if !idRe.MatchString(m.ID) {
		errs = append(errs, "id must be kebab-case")
	}
	if m.Dir != "" && filepath.Base(m.Dir) != m.ID {
		errs = append(errs, fmt.Sprintf("folder %q must match id %q", filepath.Base(m.Dir), m.ID))
	}
	if !drivers[m.Driver] {
		errs = append(errs, fmt.Sprintf("unknown driver %q", m.Driver))
	}
	for r, d := range m.Routes {
		if r != "local" && r != "ble" && r != "cloud" {
			errs = append(errs, fmt.Sprintf("unknown route %q (local, ble, cloud)", r))
		}
		if !drivers[d] {
			errs = append(errs, fmt.Sprintf("route %s: unknown driver %q", r, d))
		}
	}
	if !kinds[m.Kind] {
		errs = append(errs, fmt.Sprintf("unknown kind %q", m.Kind))
	}
	if len(m.Capabilities) == 0 {
		errs = append(errs, "at least one capability is required")
	}
	for i, c := range m.Capabilities {
		if !model.KnownCapabilities[c.Type] {
			errs = append(errs, fmt.Sprintf("capabilities[%d]: unknown type %q", i, c.Type))
		}
		if c.Bind == nil && len(c.Fields) == 0 && !c.Native {
			errs = append(errs, fmt.Sprintf("capabilities[%d] (%s): needs bind or fields", i, c.Type))
		}
		check := func(name string, b *Binding) {
			if b == nil {
				return
			}
			if !bindKinds[b.Kind] {
				errs = append(errs, fmt.Sprintf("%s: unknown bind kind %q", name, b.Kind))
			}
			if b.Key == "" {
				errs = append(errs, fmt.Sprintf("%s: key is required", name))
			}
			if b.Kind == "bytes_hex" && b.Write == "" && b.Notify == "" {
				errs = append(errs, fmt.Sprintf("%s: bytes_hex needs write or notify", name))
			}
		}
		check(fmt.Sprintf("capabilities[%d].bind", i), c.Bind)
		for f, b := range c.Fields {
			check(fmt.Sprintf("capabilities[%d].fields.%s", i, f), b)
		}
	}
	if len(errs) > 0 {
		return errors.New(m.ID + ": " + strings.Join(errs, "; "))
	}
	return nil
}

// Parse reads a manifest from JSON bytes.
func Parse(data []byte, dir string) (*Manifest, error) {
	var m Manifest
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		return nil, fmt.Errorf("%s: %w", dir, err)
	}
	m.Dir = dir
	if err := m.Validate(); err != nil {
		return nil, err
	}
	return &m, nil
}

// LoadDir loads every <root>/<id>/plugin.json. Invalid plugins are returned as errors, not fatal.
func LoadDir(root string) (map[string]*Manifest, []error) {
	return LoadFS(os.DirFS(root), root)
}

// LoadFS is LoadDir over any fs.FS (embedded plugins on Android/desktop).
func LoadFS(fsys fs.FS, label string) (map[string]*Manifest, []error) {
	out := map[string]*Manifest{}
	var errs []error
	matches, _ := fs.Glob(fsys, "*/plugin.json")
	sort.Strings(matches)
	for _, p := range matches {
		data, err := fs.ReadFile(fsys, p)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		m, err := Parse(data, filepath.Join(label, filepath.Dir(p)))
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if _, dup := out[m.ID]; dup {
			errs = append(errs, fmt.Errorf("duplicate plugin id %q", m.ID))
			continue
		}
		out[m.ID] = m
	}
	return out, errs
}

// RouteDrivers returns route -> driver family, defaulting to {"local": Driver}.
func (m *Manifest) RouteDrivers() map[string]string {
	if len(m.Routes) == 0 {
		return map[string]string{"local": m.Driver}
	}
	return m.Routes
}

// CapabilityTypes lists the capability types the plugin exposes.
func (m *Manifest) CapabilityTypes() []string {
	out := make([]string, 0, len(m.Capabilities))
	for _, c := range m.Capabilities {
		out = append(out, c.Type)
	}
	return out
}

// Spec returns the spec for a capability type.
func (m *Manifest) Spec(capability string) *CapabilitySpec {
	for i := range m.Capabilities {
		if m.Capabilities[i].Type == capability {
			return &m.Capabilities[i]
		}
	}
	return nil
}

// defaultField is the capability field a single `bind` maps to.
func defaultField(capability string) string {
	switch capability {
	case model.CapSwitch, model.CapChildLock:
		return "on"
	case model.CapBrightness, model.CapVolume:
		return "level"
	case model.CapColorTemp:
		return "kelvin"
	case model.CapLightEffect, model.CapSoundEffect:
		return "effect"
	case model.CapMedia:
		return "key"
	case model.CapCountdown:
		return "seconds"
	case model.CapEqualizer:
		return "preset"
	case model.CapColor:
		return "hsv"
	case model.CapPowerOn:
		return "state"
	case model.CapIndicator:
		return "mode"
	}
	return "value"
}
