package plugin

import (
	"encoding/hex"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"

	"github.com/jose00735/koriot/core/model"
)

// Raw is a driver-level state/command: key -> value (Tuya DP id, eWeLink param, GATT char).
type Raw map[string]any

// ToRaw translates a capability command into raw driver writes.
// current is the device's current capability state (needed for toggle).
func (m *Manifest) ToRaw(cmd model.Command, current model.State) (Raw, error) {
	spec := m.Spec(cmd.Capability)
	if spec == nil {
		return nil, fmt.Errorf("%s has no capability %q", m.ID, cmd.Capability)
	}
	out := Raw{}
	for _, r := range spec.Requires {
		out[r.Key] = r.Value
	}
	params := cmd.Params
	if params == nil {
		params = map[string]any{}
	}
	switch cmd.Action {
	case "toggle":
		if spec.Bind == nil {
			return nil, fmt.Errorf("toggle needs a single bind")
		}
		on := current.Bool(cmd.Capability, "on")
		out[spec.Bind.Key] = !on
		return out, nil
	case "set", "mute", "set_bass", "start", "stop", "send":
	default:
		return nil, fmt.Errorf("unknown action %q", cmd.Action)
	}

	if spec.Bind != nil && len(spec.Fields) == 0 {
		b := spec.Bind
		if b.Kind == "bytes_hex" {
			v, err := fillTemplate(b.Write, params)
			if err != nil {
				return nil, err
			}
			out[b.Key] = v
			return out, nil
		}
		field := defaultField(cmd.Capability)
		if b.Kind == "tuya_light_level" {
			lv, ok := model.ToFloat(params["level"])
			if !ok {
				return nil, fmt.Errorf("brightness.set needs param \"level\"")
			}
			lv = clamp(lv, 1, 100)
			switch current.String(cmd.Capability, "mode") {
			case "colour":
				h, _ := current.Float(model.CapColor, "h")
				sat, ok := current.Float(model.CapColor, "s")
				if !ok {
					sat = 100
				}
				out[b.ColourKey] = EncodeTuyaHSV(h, sat, lv)
			case "white", "":
				out[b.Key] = int(math.Round(f64(b.RawMin, 10) + lv/100*(f64(b.RawMax, 1000)-f64(b.RawMin, 10))))
			default: // a scene or music mode: back to white at that brightness
				out[b.ModeKey] = "white"
				out[b.Key] = int(math.Round(f64(b.RawMin, 10) + lv/100*(f64(b.RawMax, 1000)-f64(b.RawMin, 10))))
			}
			return out, nil
		}
		if cmd.Capability == model.CapColor {
			if _, has := params["v"]; !has && (b.Kind == "tuya_hsv_hex" || b.Kind == "rgb_hex") {
				p := map[string]any{}
				for k, v := range params {
					p[k] = v
				}
				if v, ok := current.Float(model.CapColor, "v"); ok && v > 0 {
					p["v"] = v
				} else if v, ok := current.Float(model.CapBrightness, "level"); ok && v > 0 {
					p["v"] = v
				}
				params = p
			}
			raw, err := encodeValue(b, cmd.Capability, params)
			if err != nil {
				return nil, err
			}
			out[b.Key] = raw
			return out, nil
		}
		if cmd.Action == "stop" && cmd.Capability == model.CapLightEffect {
			return out, nil
		}
		v, ok := params[field]
		if !ok {
			return nil, fmt.Errorf("%s.%s needs param %q", cmd.Capability, cmd.Action, field)
		}
		raw, err := encodeValue(b, cmd.Capability, v)
		if err != nil {
			return nil, err
		}
		out[b.Key] = raw
		return out, nil
	}
	n := 0
	for field, b := range spec.Fields {
		v, ok := params[field]
		if !ok {
			continue
		}
		raw, err := encodeValue(b, cmd.Capability, v)
		if err != nil {
			return nil, fmt.Errorf("%s.%s: %w", cmd.Capability, field, err)
		}
		out[b.Key] = raw
		n++
	}
	if n == 0 {
		return nil, fmt.Errorf("%s.%s: no known fields in params", cmd.Capability, cmd.Action)
	}
	return out, nil
}

// FromRaw translates raw driver state into capability state. Unknown keys are ignored.
func (m *Manifest) FromRaw(raw Raw) model.State {
	st := model.State{}
	set := func(c, f string, v any) {
		if st[c] == nil {
			st[c] = map[string]any{}
		}
		st[c][f] = v
	}
	for _, spec := range m.Capabilities {
		if spec.Bind != nil && spec.Bind.Kind == "tuya_light_level" {
			b := spec.Bind
			mode := ""
			if mv, ok := raw[b.ModeKey]; ok {
				mode = fmt.Sprint(mv)
				set(spec.Type, "mode", mode)
			}
			if cs, ok := raw[b.ColourKey].(string); ok && mode == "colour" {
				if _, _, val, err := DecodeTuyaHSV(cs); err == nil {
					set(spec.Type, "level", math.Round(val))
				}
			} else if wv, ok := model.ToFloat(raw[b.Key]); ok && mode != "colour" {
				lo, hi := f64(b.RawMin, 10), f64(b.RawMax, 1000)
				set(spec.Type, "level", math.Round((clamp(wv, lo, hi)-lo)/(hi-lo)*100))
			}
			continue
		}
		if spec.Bind != nil {
			v, ok := raw[spec.Bind.Key]
			if !ok {
				continue
			}
			if spec.Type == model.CapLightEffect && spec.Bind.Map != nil {
				name := "custom"
				for k, r := range spec.Bind.Map {
					if fmt.Sprint(r) == fmt.Sprint(v) {
						name = k
					}
				}
				set(spec.Type, "effect", name)
				continue
			}
			if spec.Bind.Kind == "bytes_hex" {
				if s, ok := v.(string); ok && spec.Bind.Notify != "" {
					for f, val := range parseTemplate(spec.Bind.Notify, s) {
						set(spec.Type, f, val)
					}
				}
				continue
			}
			dec, err := decodeValue(spec.Bind, spec.Type, v)
			if err != nil {
				continue
			}
			if spec.Type == model.CapColor {
				if hsv, ok := dec.(map[string]any); ok {
					for k, x := range hsv {
						set(spec.Type, k, x)
					}
				}
				continue
			}
			set(spec.Type, defaultField(spec.Type), dec)
		}
		for field, b := range spec.Fields {
			v, ok := raw[b.Key]
			if !ok {
				continue
			}
			if dec, err := decodeValue(b, spec.Type, v); err == nil {
				set(spec.Type, field, dec)
			}
		}
	}
	return st
}

func f64(p *float64, d float64) float64 {
	if p == nil {
		return d
	}
	return *p
}

func encodeValue(b *Binding, capability string, v any) (any, error) {
	switch b.Kind {
	case "bool":
		bv, ok := v.(bool)
		if !ok {
			return nil, fmt.Errorf("want bool, got %T", v)
		}
		if b.Map != nil {
			return b.Map[strconv.FormatBool(bv)], nil
		}
		return bv, nil
	case "int":
		x, ok := model.ToFloat(v)
		if !ok {
			return nil, fmt.Errorf("want number, got %T", v)
		}
		if capability == model.CapColorTemp && b.KelvinMax > b.KelvinMin {
			lo, hi := f64(b.RawMin, 0), f64(b.RawMax, 1000)
			k := clamp(x, b.KelvinMin, b.KelvinMax)
			return int(math.Round(lo + (k-b.KelvinMin)/(b.KelvinMax-b.KelvinMin)*(hi-lo))), nil
		}
		if b.RawMin != nil || b.RawMax != nil {
			lo, hi := f64(b.RawMin, 0), f64(b.RawMax, 100)
			p := clamp(x, 0, 100)
			return int(math.Round(lo + p/100*(hi-lo))), nil
		}
		if b.Scale != 0 {
			return int(math.Round(x / b.Scale)), nil
		}
		return int(math.Round(x)), nil
	case "string", "enum":
		s := fmt.Sprint(v)
		if b.Map != nil {
			if r, ok := b.Map[s]; ok {
				return r, nil
			}
			return nil, fmt.Errorf("value %q not in map", s)
		}
		return s, nil
	case "tuya_hsv_hex":
		p, ok := v.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("color needs h,s,v")
		}
		h, _ := model.ToFloat(p["h"])
		s, _ := model.ToFloat(p["s"])
		val, okv := model.ToFloat(p["v"])
		if !okv {
			val = 100
		}
		return EncodeTuyaHSV(h, s, val), nil
	case "rgb_hex":
		p, ok := v.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("color needs h,s,v")
		}
		h, _ := model.ToFloat(p["h"])
		s, _ := model.ToFloat(p["s"])
		val, okv := model.ToFloat(p["v"])
		if !okv {
			val = 100
		}
		return EncodeRGBHex(h, s, val), nil
	}
	return nil, fmt.Errorf("cannot encode kind %q", b.Kind)
}

func decodeValue(b *Binding, capability string, v any) (any, error) {
	switch b.Kind {
	case "bool":
		if b.Map != nil {
			for k, r := range b.Map {
				if fmt.Sprint(r) == fmt.Sprint(v) {
					return k == "true", nil
				}
			}
		}
		bv, ok := v.(bool)
		if !ok {
			return nil, fmt.Errorf("want bool")
		}
		return bv, nil
	case "int":
		x, ok := model.ToFloat(v)
		if !ok {
			if s, isStr := v.(string); isStr {
				f, err := strconv.ParseFloat(s, 64)
				if err != nil {
					return nil, err
				}
				x = f
			} else {
				return nil, fmt.Errorf("want number")
			}
		}
		if capability == model.CapColorTemp && b.KelvinMax > b.KelvinMin {
			lo, hi := f64(b.RawMin, 0), f64(b.RawMax, 1000)
			return math.Round(b.KelvinMin + (clamp(x, lo, hi)-lo)/(hi-lo)*(b.KelvinMax-b.KelvinMin)), nil
		}
		if b.RawMin != nil || b.RawMax != nil {
			lo, hi := f64(b.RawMin, 0), f64(b.RawMax, 100)
			return math.Round((clamp(x, lo, hi) - lo) / (hi - lo) * 100), nil
		}
		if b.Scale != 0 {
			return round3(x * b.Scale), nil
		}
		return x, nil
	case "string", "enum":
		if b.Map != nil {
			for k, r := range b.Map {
				if fmt.Sprint(r) == fmt.Sprint(v) {
					return k, nil
				}
			}
		}
		return fmt.Sprint(v), nil
	case "tuya_hsv_hex":
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("want hex string")
		}
		h, sat, val, err := DecodeTuyaHSV(s)
		if err != nil {
			return nil, err
		}
		return map[string]any{"h": h, "s": sat, "v": val}, nil
	case "rgb_hex":
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("want hex string")
		}
		h, sat, val, err := DecodeRGBHex(s)
		if err != nil {
			return nil, err
		}
		return map[string]any{"h": h, "s": sat, "v": val}, nil
	}
	return nil, fmt.Errorf("cannot decode kind %q", b.Kind)
}

// EncodeRGBHex turns h (0-360), s and v (0-100) into "rrggbb".
func EncodeRGBHex(h, s, v float64) string {
	h = math.Mod(clamp(h, 0, 360), 360) / 60
	s, v = clamp(s, 0, 100)/100, clamp(v, 0, 100)/100
	c := v * s
	x := c * (1 - math.Abs(math.Mod(h, 2)-1))
	var r, g, b float64
	switch int(h) {
	case 0:
		r, g = c, x
	case 1:
		r, g = x, c
	case 2:
		g, b = c, x
	case 3:
		g, b = x, c
	case 4:
		r, b = x, c
	default:
		r, b = c, x
	}
	m := v - c
	to := func(f float64) int { return int(math.Round((f + m) * 255)) }
	return fmt.Sprintf("%02x%02x%02x", to(r), to(g), to(b))
}

// DecodeRGBHex turns "rrggbb" into h (0-360), s and v (0-100).
func DecodeRGBHex(s string) (h, sat, v float64, err error) {
	b, err := hex.DecodeString(s)
	if err != nil || len(b) != 3 {
		return 0, 0, 0, fmt.Errorf("bad rgb %q", s)
	}
	r, g, bl := float64(b[0])/255, float64(b[1])/255, float64(b[2])/255
	mx, mn := math.Max(r, math.Max(g, bl)), math.Min(r, math.Min(g, bl))
	d := mx - mn
	switch {
	case d == 0:
		h = 0
	case mx == r:
		h = 60 * math.Mod((g-bl)/d, 6)
	case mx == g:
		h = 60 * ((bl-r)/d + 2)
	default:
		h = 60 * ((r-g)/d + 4)
	}
	if h < 0 {
		h += 360
	}
	if mx > 0 {
		sat = d / mx * 100
	}
	return math.Round(h), math.Round(sat), math.Round(mx * 100), nil
}

// EncodeTuyaHSV encodes h (0-360), s and v (0-100) as Tuya's 12-hex-digit colour_data_v2.
func EncodeTuyaHSV(h, s, v float64) string {
	return fmt.Sprintf("%04x%04x%04x", int(math.Round(clamp(h, 0, 360))),
		int(math.Round(clamp(s, 0, 100)*10)), int(math.Round(clamp(v, 0, 100)*10)))
}

// DecodeTuyaHSV parses Tuya's HHHHSSSSVVVV colour string.
func DecodeTuyaHSV(s string) (h, sat, v float64, err error) {
	if len(s) != 12 {
		return 0, 0, 0, fmt.Errorf("tuya hsv must be 12 hex digits, got %q", s)
	}
	p := func(x string) (float64, error) {
		n, err := strconv.ParseUint(x, 16, 16)
		return float64(n), err
	}
	if h, err = p(s[0:4]); err != nil {
		return
	}
	if sat, err = p(s[4:8]); err != nil {
		return
	}
	if v, err = p(s[8:12]); err != nil {
		return
	}
	return h, sat / 10, v / 10, nil
}

var slotRe = regexp.MustCompile(`\{([a-z_]+):(u8|u16le|u16be)\}`)

// fillTemplate fills a bytes_hex template like "aa01{level:u8}55".
func fillTemplate(tpl string, params map[string]any) (string, error) {
	var err error
	out := slotRe.ReplaceAllStringFunc(tpl, func(m string) string {
		g := slotRe.FindStringSubmatch(m)
		x, ok := model.ToFloat(params[g[1]])
		if !ok {
			if b, isB := params[g[1]].(bool); isB {
				x, ok = map[bool]float64{true: 1, false: 0}[b], true
			}
		}
		if !ok {
			err = fmt.Errorf("template needs param %q", g[1])
			return ""
		}
		n := uint16(clamp(x, 0, 65535))
		switch g[2] {
		case "u8":
			return fmt.Sprintf("%02x", uint8(n))
		case "u16le":
			return fmt.Sprintf("%02x%02x", uint8(n), uint8(n>>8))
		default:
			return fmt.Sprintf("%02x%02x", uint8(n>>8), uint8(n))
		}
	})
	if err != nil {
		return "", err
	}
	if _, e := hex.DecodeString(out); e != nil {
		return "", fmt.Errorf("template %q is not hex after filling: %w", tpl, e)
	}
	return strings.ToLower(out), nil
}

// parseTemplate extracts slot values from a hex string matching a notify template.
func parseTemplate(tpl, value string) map[string]any {
	value = strings.ToLower(value)
	out := map[string]any{}
	pos, vpos := 0, 0
	for _, loc := range slotRe.FindAllStringSubmatchIndex(tpl, -1) {
		lit := strings.ToLower(tpl[pos:loc[0]])
		if !strings.HasPrefix(value[vpos:], lit) {
			return nil
		}
		vpos += len(lit)
		name, typ := tpl[loc[2]:loc[3]], tpl[loc[4]:loc[5]]
		width := 2
		if typ != "u8" {
			width = 4
		}
		if vpos+width > len(value) {
			return nil
		}
		b, err := hex.DecodeString(value[vpos : vpos+width])
		if err != nil {
			return nil
		}
		switch typ {
		case "u8":
			out[name] = float64(b[0])
		case "u16le":
			out[name] = float64(uint16(b[0]) | uint16(b[1])<<8)
		default:
			out[name] = float64(uint16(b[0])<<8 | uint16(b[1]))
		}
		vpos += width
		pos = loc[1]
	}
	if !strings.HasPrefix(value[vpos:], strings.ToLower(tpl[pos:])) {
		return nil
	}
	return out
}

func clamp(x, lo, hi float64) float64 { return math.Max(lo, math.Min(hi, x)) }

func round3(x float64) float64 { return math.Round(x*1000) / 1000 }
