package tuya

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net"

	"github.com/jose00735/koriot/core/driver"
	"github.com/jose00735/koriot/core/netlog"
)

// CmdName is a readable name for a Tuya command number.
func CmdName(cmd uint32) string {
	switch cmd {
	case CmdSessKeyNegStart:
		return "SESS_KEY_NEG_START"
	case CmdSessKeyNegResp:
		return "SESS_KEY_NEG_RESP"
	case CmdSessKeyNegFinish:
		return "SESS_KEY_NEG_FINISH"
	case CmdControl:
		return "CONTROL"
	case CmdStatus:
		return "STATUS"
	case CmdHeartBeat:
		return "HEART_BEAT"
	case CmdDPQuery:
		return "DP_QUERY"
	case CmdControlNew:
		return "CONTROL_NEW"
	case CmdDPQueryNew:
		return "DP_QUERY_NEW"
	case CmdUpdateDPs:
		return "UPDATE_DPS"
	}
	return fmt.Sprintf("CMD_%d", cmd)
}

// FrameInfo describes the Tuya frames at the start of a chunk of bytes,
// from their (unencrypted) headers.
func FrameInfo(b []byte) string {
	out := ""
	for len(b) >= 16 {
		var cmd, seq uint32
		var n int
		switch binary.BigEndian.Uint32(b) {
		case 0x000055aa:
			seq, cmd = binary.BigEndian.Uint32(b[4:]), binary.BigEndian.Uint32(b[8:])
			n = 16 + int(binary.BigEndian.Uint32(b[12:]))
			out += "55AA "
		case 0x00006699:
			if len(b) < 18 {
				return out
			}
			seq, cmd = binary.BigEndian.Uint32(b[6:]), binary.BigEndian.Uint32(b[10:])
			n = 18 + int(binary.BigEndian.Uint32(b[14:])) + 4
			out += "6699 "
		default:
			return out
		}
		out += fmt.Sprintf("%s #%d (%d B)", CmdName(cmd), seq, n)
		if n <= 0 || n > len(b) {
			return out
		}
		b = b[n:]
		if len(b) >= 16 {
			out += " + "
		}
	}
	return out
}

// tap reports every chunk a connection sends or receives.
type tap struct {
	net.Conn
	cb driver.Callbacks
}

func (t tap) pkt(dir string, b []byte) {
	t.cb.P(netlog.Packet{Proto: "tcp", Dir: dir, Local: t.LocalAddr().String(), Remote: t.RemoteAddr().String(),
		Data: b, Info: FrameInfo(b)})
}

func (t tap) Write(b []byte) (int, error) {
	n, err := t.Conn.Write(b)
	if n > 0 {
		t.pkt("out", b[:n])
	}
	return n, err
}

func (t tap) Read(b []byte) (int, error) {
	n, err := t.Conn.Read(b)
	if n > 0 {
		t.pkt("in", b[:n])
	}
	return n, err
}

// payloadFields turns a decrypted payload into readable details.
func payloadFields(payload []byte) map[string]any {
	f := map[string]any{}
	if len(payload) == 0 {
		return f
	}
	if i := indexJSON(payload); i >= 0 {
		var v any
		if json.Unmarshal(payload[i:], &v) == nil {
			f["payload"] = v
			if m, ok := v.(map[string]any); ok {
				if dps, ok := m["dps"]; ok {
					f["dps"] = dps
				} else if d, ok := m["data"].(map[string]any); ok && d["dps"] != nil {
					f["dps"] = d["dps"]
				}
			}
			return f
		}
	}
	f["payload_bytes"] = len(payload)
	return f
}

func indexJSON(b []byte) int {
	for i, c := range b {
		if c == '{' {
			return i
		}
	}
	return -1
}

func dpsTitle(prefix string, f map[string]any) string {
	if dps, ok := f["dps"]; ok {
		b, _ := json.Marshal(dps)
		return prefix + " " + string(b)
	}
	return prefix
}
