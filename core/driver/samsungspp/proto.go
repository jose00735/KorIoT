// Package samsungspp drives Samsung Sound Tower speakers (MX-T50 and
// relatives) over their private Bluetooth serial channel, the one the
// Samsung app uses for lights, DJ effects, bass boost, volume and the media
// keys. The protocol was read from btsnoop captures of the Samsung app
// (captures/2026-11-29-ewelink-account, every action tagged).
//
// Frames on the RFCOMM channel (SPP, service name "GAIA"):
//
//	00 BB  type  seq  len(2, big endian)  payload…  sum
//
// type 01 is a message, type 00 an acknowledgement (no payload, sum = seq).
// sum is the low byte of type+seq+len+payload. The speaker leaves the last
// payload byte out of its own sums, so both forms are accepted.
//
// Payloads, first byte is the group and the operation:
//
//	01                  hello → 02 10 01 "50" 05 01 02 03 04 05 01 (model "50" = MX-T50)
//	42 nn / 41 nn a b   get / report a sound setting; 40 nn … sets it
//	  01, 02            volume in steps (both carry the same value)
//	  04                bass boost: 00 on, 01 off (set: 40 04 00 <00 on | 01 off>)
//	  05                DJ effect levels (report 41 05 <effect> <level>)
//	  07                mute: 01 muted, 02 not muted
//	40 05 01 <fx> <lv>  DJ effect: 01 off (level 01), 02 noise, 03 filter,
//	                    04 crush, 05 chorus, 06 wah-wah (level 15 hex)
//	52 nn / 51 nn v     get / report a lights setting; 50 nn v sets it
//	  03                light mode: 01 ambient, 02 party, 03 dance,
//	                    04 thunderbolt, 05 star, 07 single colour
//	60 02 R G B         colour for mode 07
//	70 kk               keys: 01 power off, 0f volume up, 10 volume down,
//	                    11 play/pause, 12 next, 13 previous, 14 mute toggle
package samsungspp

import (
	"errors"
	"fmt"
)

// Frame types.
const (
	typeAck = 0x00
	typeMsg = 0x01
)

// Keys (70 kk).
const (
	KeyPowerOff   = 0x01
	KeyVolumeUp   = 0x0f
	KeyVolumeDown = 0x10
	KeyPlayPause  = 0x11
	KeyNext       = 0x12
	KeyPrevious   = 0x13
	KeyMute       = 0x14
)

// LightModes maps the raw light mode to the name the Samsung app shows.
var LightModes = map[byte]string{1: "Ambient", 2: "Party", 3: "Dance", 4: "Thunderbolt", 5: "Star", 7: "Colour"}

// Effects maps a DJ effect name to its number.
var Effects = map[string]byte{"off": 1, "noise": 2, "filter": 3, "crush": 4, "chorus": 5, "wah": 6}

// EffectLevel is the level the app sends with every effect.
const EffectLevel = 0x15

// Frame is one decoded frame.
type Frame struct {
	Type    byte
	Seq     byte
	Payload []byte
}

func sum(t, seq byte, p []byte) byte {
	s := int(t) + int(seq) + len(p)>>8 + len(p)&0xff
	for _, b := range p {
		s += int(b)
	}
	return byte(s)
}

// Encode builds a frame.
func Encode(t, seq byte, payload []byte) []byte {
	out := make([]byte, 0, 7+len(payload))
	out = append(out, 0x00, 0xbb, t, seq, byte(len(payload)>>8), byte(len(payload)))
	out = append(out, payload...)
	return append(out, sum(t, seq, payload))
}

// Decoder splits a byte stream into frames.
type Decoder struct{ buf []byte }

var errSync = errors.New("lost frame sync")

// Feed adds bytes and returns every complete frame. Bytes that can't start
// a frame are skipped (and reported once through the error).
func (d *Decoder) Feed(b []byte) ([]Frame, error) {
	d.buf = append(d.buf, b...)
	var out []Frame
	var err error
	for {
		i := 0
		for i+1 < len(d.buf) && !(d.buf[i] == 0x00 && d.buf[i+1] == 0xbb) {
			i++
		}
		if i > 0 {
			err = errSync
			d.buf = d.buf[i:]
		}
		if len(d.buf) < 7 {
			return out, err
		}
		n := int(d.buf[4])<<8 | int(d.buf[5])
		if n > 1024 { // not a real length: resync one byte further
			d.buf = d.buf[1:]
			err = errSync
			continue
		}
		if len(d.buf) < 7+n {
			return out, err
		}
		t, seq, p, ck := d.buf[2], d.buf[3], d.buf[6:6+n], d.buf[6+n]
		ok := ck == sum(t, seq, p) || (n > 0 && ck == sumWithoutLast(t, seq, p))
		if !ok {
			d.buf = d.buf[1:]
			err = fmt.Errorf("bad checksum in %x", d.buf[:min(len(d.buf), 7+n)])
			continue
		}
		out = append(out, Frame{Type: t, Seq: seq, Payload: append([]byte(nil), p...)})
		d.buf = d.buf[7+n:]
	}
}

// sumWithoutLast is the speaker's own checksum: the last payload byte is
// left out (the length still counts it).
func sumWithoutLast(t, seq byte, p []byte) byte {
	s := int(t) + int(seq) + len(p)>>8 + len(p)&0xff
	for _, b := range p[:len(p)-1] {
		s += int(b)
	}
	return byte(s)
}

// Raw keys the driver reports and accepts (plugin.json binds them).
const (
	RawPower     = "power"      // bool: connected; false = turn off
	RawVolume    = "volume"     // int: volume steps
	RawVolumeMax = "volume_max" // int: from the plugin options
	RawMute      = "mute"       // bool
	RawBass      = "bass_boost" // bool
	RawLights    = "light_mode" // string: "1".."7"
	RawRGB       = "rgb"        // string: "rrggbb"
	RawEffect    = "dj"         // string: off, noise, filter, crush, chorus, wah
	RawKey       = "key"        // string: play_pause, next, previous
	RawModel     = "model"      // string: from the hello answer
)

// Decode turns one message from the speaker into raw state (nil when it
// carries nothing KorIoT keeps).
func Decode(p []byte) map[string]any {
	if len(p) == 0 {
		return nil
	}
	switch {
	case p[0] == 0x02 && len(p) >= 5: // hello answer: 02 10 01 '5' '0' …
		m := []byte{}
		for _, b := range p[3:] {
			if b < 0x20 || b > 0x7e {
				break
			}
			m = append(m, b)
		}
		if len(m) > 0 {
			return map[string]any{RawModel: string(m)}
		}
	case p[0] == 0x41 && len(p) >= 3:
		switch p[1] {
		case 0x01:
			return map[string]any{RawVolume: int(p[2])}
		case 0x04:
			return map[string]any{RawBass: p[2] == 0x00}
		case 0x07:
			return map[string]any{RawMute: p[2] == 0x01}
		}
	case p[0] == 0x51 && len(p) >= 3 && p[1] == 0x03:
		return map[string]any{RawLights: fmt.Sprint(p[2])}
	}
	return nil
}

// Describe names a payload for the console.
func Describe(p []byte) string {
	if len(p) == 0 {
		return "empty"
	}
	keys := map[byte]string{KeyPowerOff: "power off", KeyVolumeUp: "volume up", KeyVolumeDown: "volume down",
		KeyPlayPause: "play/pause", KeyNext: "next", KeyPrevious: "previous", KeyMute: "mute toggle"}
	switch p[0] {
	case 0x01:
		return "hello"
	case 0x02:
		return "hello answer"
	case 0x70:
		if len(p) > 1 && keys[p[1]] != "" {
			return "key: " + keys[p[1]]
		}
	case 0x50:
		if len(p) > 2 && p[1] == 0x03 {
			return "light mode " + LightModes[p[2]]
		}
	case 0x51:
		if len(p) > 2 && p[1] == 0x03 {
			return "light mode is " + LightModes[p[2]]
		}
	case 0x60:
		if len(p) == 5 {
			return fmt.Sprintf("colour #%02x%02x%02x", p[2], p[3], p[4])
		}
	case 0x40:
		if len(p) > 3 && p[1] == 0x04 {
			return map[byte]string{0: "bass boost on", 1: "bass boost off"}[p[3]]
		}
		if len(p) > 3 && p[1] == 0x05 {
			for n, v := range Effects {
				if v == p[3] {
					return "DJ effect " + n
				}
			}
		}
	case 0x41:
		if len(p) > 2 {
			switch p[1] {
			case 0x01, 0x02:
				return fmt.Sprintf("volume is %d", p[2])
			case 0x04:
				return map[byte]string{0: "bass boost is on", 1: "bass boost is off"}[p[2]]
			case 0x07:
				return map[byte]string{1: "muted", 2: "not muted"}[p[2]]
			}
		}
	case 0x42, 0x52:
		return "ask for setting"
	}
	return fmt.Sprintf("%x", p)
}
