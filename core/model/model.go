// Package model holds the vendor-neutral vocabulary of KorIoT: capabilities,
// devices, commands and events. Widgets, automations and Alexa only ever see
// these types, never vendor data points.
package model

import (
	"fmt"
	"time"
)

// Capability names. Keep in sync with docs/ARCHITECTURE.md and schemas/plugin.schema.json.
const (
	CapSwitch      = "switch"
	CapBrightness  = "brightness"
	CapColor       = "color"
	CapColorTemp   = "color_temp"
	CapLightEffect = "light_effect"
	CapPowerMeter  = "power_meter"
	CapCountdown   = "countdown"
	CapVolume      = "volume"
	CapEqualizer   = "equalizer"
	CapClimate     = "climate"
	CapIRRemote    = "ir_remote"
	CapChildLock   = "child_lock"
	CapPowerOn     = "power_on_state" // what the device does when power returns: off, on, last
	CapIndicator   = "indicator"      // status light: relay (follows the switch), position, off
	CapMedia       = "media"          // play_pause, next, previous (send{key})
	CapSoundEffect = "sound_effect"   // a speaker's DJ effects (set{effect})
)

// KnownCapabilities lists every capability type the core understands.
var KnownCapabilities = map[string]bool{
	CapSwitch: true, CapBrightness: true, CapColor: true, CapColorTemp: true,
	CapLightEffect: true, CapPowerMeter: true, CapCountdown: true, CapVolume: true,
	CapEqualizer: true, CapClimate: true, CapIRRemote: true, CapChildLock: true,
	CapPowerOn: true, CapIndicator: true, CapMedia: true, CapSoundEffect: true,
}

// State is the capability-level state of a device: capability -> field -> value.
// Example: {"switch": {"on": true}, "power_meter": {"watts": 41.3}}.
type State map[string]map[string]any

// Clone returns a deep-enough copy (field maps are copied).
func (s State) Clone() State {
	out := make(State, len(s))
	for c, f := range s {
		m := make(map[string]any, len(f))
		for k, v := range f {
			m[k] = v
		}
		out[c] = m
	}
	return out
}

// Merge copies fields from o into s.
func (s State) Merge(o State) {
	for c, f := range o {
		if s[c] == nil {
			s[c] = map[string]any{}
		}
		for k, v := range f {
			s[c][k] = v
		}
	}
}

// Bool reads a boolean field, false when missing.
func (s State) Bool(capability, field string) bool {
	v, _ := s[capability][field].(bool)
	return v
}

// String reads a string field, "" when missing.
func (s State) String(capability, field string) string {
	v, _ := s[capability][field].(string)
	return v
}

// Float reads a numeric field.
func (s State) Float(capability, field string) (float64, bool) {
	return ToFloat(s[capability][field])
}

// ToFloat converts JSON-ish numbers to float64.
func ToFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case int32:
		return float64(n), true
	case uint8:
		return float64(n), true
	case uint16:
		return float64(n), true
	case uint32:
		return float64(n), true
	}
	return 0, false
}

// Device is one physical gadget as the hub sees it.
type Device struct {
	ID           string            `json:"id"`
	Name         string            `json:"name"`
	Room         string            `json:"room"`
	Kind         string            `json:"kind"` // light, outlet, meter, speaker, climate, tv, sensor, other
	Plugin       string            `json:"plugin"`
	Driver       string            `json:"driver"`
	Capabilities []string          `json:"capabilities"`
	State        State             `json:"state"`
	Online       bool              `json:"online"`
	Demo         bool              `json:"demo,omitempty"` // simulated device, shown as demo data
	Meta         map[string]string `json:"meta,omitempty"`
	UpdatedAt    time.Time         `json:"updated_at"`
	OnSince      *time.Time        `json:"on_since,omitempty"` // when the switch last turned on
	// Networks: the Wi-Fi networks where the device was last seen (by the
	// hub or by a phone), newest first.
	Networks []Seen `json:"networks,omitempty"`
}

// WiFi is the network one machine is on right now.
type WiFi struct {
	SSID     string `json:"ssid,omitempty"`   // the Wi-Fi's name
	BSSID    string `json:"bssid,omitempty"`  // the access point's MAC (one per router or mesh node)
	Subnet   string `json:"subnet,omitempty"` // "192.168.1.0/24"
	OnWiFi   bool   `json:"wifi,omitempty"`
	Wired    bool   `json:"wired,omitempty"`
	Cellular bool   `json:"cellular,omitempty"` // mobile data, no Wi-Fi
}

// Known reports whether anything identifies the network.
func (w WiFi) Known() bool { return w.SSID != "" || w.BSSID != "" || w.Subnet != "" || w.Cellular }

// Label is how people know the network: its name, or what it is.
func (w WiFi) Label() string {
	switch {
	case w.SSID != "":
		return w.SSID
	case w.Cellular && !w.OnWiFi:
		return "mobile data"
	case w.Wired && w.Subnet != "":
		return "the wired network " + w.Subnet
	case w.Subnet != "":
		return "the network " + w.Subnet
	}
	return "an unknown network"
}

// Seen is a network where something was seen, by whom and when.
type Seen struct {
	WiFi
	By string `json:"by"` // hub, or a phone's id
	At int64  `json:"at"`
}

// Has reports whether the device exposes a capability.
func (d *Device) Has(capability string) bool {
	for _, c := range d.Capabilities {
		if c == capability {
			return true
		}
	}
	return false
}

// Command asks a device to change. Action is capability-specific ("set", "toggle", "start"...).
type Command struct {
	DeviceID   string         `json:"device_id"`
	Capability string         `json:"capability"`
	Action     string         `json:"action"`
	Params     map[string]any `json:"params,omitempty"`
	Source     string         `json:"source,omitempty"` // ui, automation, alexa, follower, node
	UserID     string         `json:"user_id,omitempty"`
}

func (c Command) String() string {
	return fmt.Sprintf("%s.%s.%s%v", c.DeviceID, c.Capability, c.Action, c.Params)
}

// Event types published on the hub bus and over SSE/MQTT.
const (
	EvDeviceState = "device.state"
	EvDeviceAdded = "device.added"
	EvDeviceGone  = "device.offline"
	EvAlert       = "alert"
	EvScene       = "scene"
	EvEnergy      = "energy.sample"
	EvRule        = "rule.fired"
	EvTrace       = "trace"    // a readable step: command, device frame, cloud call
	EvPacket      = "packet"   // bytes sent to or received from a device
	EvPeople      = "people"   // someone joined, left, or their permissions changed
	EvApproval    = "approval" // an order waiting for the owner, or its answer
)

// Event is something that happened in the hub.
type Event struct {
	Type     string    `json:"type"`
	DeviceID string    `json:"device_id,omitempty"`
	Time     time.Time `json:"time"`
	Data     any       `json:"data,omitempty"`
}

// Alert is a user-facing notice raised by automations or analytics.
type Alert struct {
	ID       string `json:"id"`
	Severity string `json:"severity"` // info, warning, critical
	Title    string `json:"title"`
	Detail   string `json:"detail"`
	DeviceID string `json:"device_id,omitempty"`
}
