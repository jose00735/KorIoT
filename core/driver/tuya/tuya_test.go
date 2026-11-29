package tuya

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jose00735/koriot/core/driver"
	"github.com/jose00735/koriot/core/netlog"
	"github.com/jose00735/koriot/core/plugin"
)

const testKey = "0123456789abcdef"

// devicePack builds a frame as a device sends it: a return code before the payload.
func devicePack(c *Codec, seq, cmd uint32, plain []byte) []byte {
	ret := []byte{0, 0, 0, 0}
	switch c.Version {
	case "3.5":
		if !noHeaderCmds[cmd] && cmd != CmdStatus {
			plain = append(versionHeader("3.5"), plain...)
		}
		f, _ := pack6699(c.Key, seq, cmd, append(ret, plain...), nil)
		return f
	case "3.4":
		enc, _ := ecbEncrypt(c.Key, plain, true)
		return pack55AA(seq, cmd, append(ret, enc...), c.Key)
	default:
		enc, _ := ecbEncrypt(c.Key, plain, true)
		if cmd == CmdStatus {
			enc = append(versionHeader("3.3"), enc...)
		}
		return pack55AA(seq, cmd, append(ret, enc...), nil)
	}
}

// fakeDevice is a Tuya outlet: DP 1 = switch.
type fakeDevice struct {
	t       *testing.T
	version string
	ln      net.Listener
	mu      sync.Mutex
	dps     map[string]any
	got     chan map[string]any
}

func newFake(t *testing.T, version string) *fakeDevice {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeDevice{t: t, version: version, ln: ln, dps: map[string]any{"1": false, "19": 412.0}, got: make(chan map[string]any, 4)}
	go f.serve()
	return f
}

func (f *fakeDevice) serve() {
	nc, err := f.ln.Accept()
	if err != nil {
		return
	}
	defer nc.Close()
	codec := &Codec{Version: f.version, Key: []byte(testKey), LocalKey: []byte(testKey)}
	buf := []byte{}
	tmp := make([]byte, 4096)
	var seq uint32 = 100
	var localNonce []byte
	remote := []byte("fedcba9876543210")
	for {
		n, err := nc.Read(tmp)
		if err != nil {
			return
		}
		buf = append(buf, tmp[:n]...)
		for {
			m, used, err := codec.Unpack(buf, false)
			if err == ErrShort {
				break
			}
			buf = buf[used:]
			if err != nil {
				f.t.Errorf("device could not read a frame: %v", err)
				return
			}
			seq++
			switch m.Cmd {
			case CmdSessKeyNegStart:
				localNonce = m.Payload
				nc.Write(devicePack(codec, seq, CmdSessKeyNegResp, append(append([]byte{}, remote...), hmacSHA256([]byte(testKey), localNonce)...)))
			case CmdSessKeyNegFinish:
				if !bytes.Equal(m.Payload, hmacSHA256([]byte(testKey), remote)) {
					f.t.Errorf("finish HMAC mismatch")
				}
				sk, _ := SessionKey(f.version, []byte(testKey), localNonce, remote)
				codec.Key = sk
			case CmdDPQuery, CmdDPQueryNew:
				f.mu.Lock()
				b, _ := json.Marshal(map[string]any{"devId": "dev1", "dps": f.dps})
				f.mu.Unlock()
				nc.Write(devicePack(codec, seq, m.Cmd, b))
			case CmdControl, CmdControlNew:
				var msg struct {
					DPS  map[string]any `json:"dps"`
					Data struct {
						DPS map[string]any `json:"dps"`
					} `json:"data"`
				}
				if err := json.Unmarshal(m.Payload, &msg); err != nil {
					f.t.Errorf("control payload %q: %v", m.Payload, err)
				}
				dps := msg.DPS
				if dps == nil {
					dps = msg.Data.DPS
				}
				f.got <- dps
				f.mu.Lock()
				for k, v := range dps {
					f.dps[k] = v
				}
				f.mu.Unlock()
				var push []byte
				if f.version == "3.3" {
					push, _ = json.Marshal(map[string]any{"devId": "dev1", "dps": dps, "t": time.Now().Unix()})
				} else {
					push, _ = json.Marshal(map[string]any{"protocol": 4, "t": time.Now().Unix(), "data": map[string]any{"dps": dps}})
				}
				nc.Write(devicePack(codec, seq, CmdStatus, push))
			case CmdHeartBeat:
				nc.Write(devicePack(codec, seq, CmdHeartBeat, nil))
			}
		}
	}
}

func TestProtocols(t *testing.T) {
	for _, v := range []string{"3.3", "3.4", "3.5"} {
		t.Run(v, func(t *testing.T) {
			f := newFake(t, v)
			defer f.ln.Close()
			updates := make(chan plugin.Raw, 8)
			online := make(chan bool, 4)
			var tmu sync.Mutex
			var traces []netlog.Trace
			var packets []netlog.Packet
			m := &plugin.Manifest{ID: "x", Options: map[string]string{}}
			conn, err := Driver{}.Open(context.Background(), driver.Target{
				DeviceID: "d", Address: f.ln.Addr().String(), RemoteID: "dev1", Key: testKey, Version: v,
			}, m, driver.Callbacks{
				Update: func(r plugin.Raw) { updates <- r },
				Online: func(on bool, err error) {
					if err != nil {
						t.Logf("online=%v err=%v", on, err)
					}
					online <- on
				},
				Trace:  func(tr netlog.Trace) { tmu.Lock(); traces = append(traces, tr); tmu.Unlock() },
				Packet: func(p netlog.Packet) { tmu.Lock(); packets = append(packets, p); tmu.Unlock() },
			})
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			wait := func(what string) plugin.Raw {
				select {
				case r := <-updates:
					return r
				case <-time.After(3 * time.Second):
					t.Fatalf("timeout waiting for %s", what)
				}
				return nil
			}
			st := wait("status")
			if st["1"] != false || st["19"] != 412.0 {
				t.Fatalf("status = %v", st)
			}
			if err := conn.Write(context.Background(), plugin.Raw{"1": true}); err != nil {
				t.Fatal(err)
			}
			select {
			case dps := <-f.got:
				if dps["1"] != true {
					t.Fatalf("device got %v", dps)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("device got no command")
			}
			if r := wait("push"); r["1"] != true {
				t.Fatalf("push = %v", r)
			}
			tmu.Lock()
			defer tmu.Unlock()
			var set, status, framed bool
			for _, tr := range traces {
				set = set || (tr.Dir == "out" && strings.HasPrefix(tr.Title, `set {"1":true}`))
				status = status || (tr.Dir == "in" && strings.Contains(tr.Title, `"19":412`))
			}
			for _, p := range packets {
				framed = framed || (p.Dir == "out" && strings.Contains(p.Info, "CONTROL") && p.Proto == "tcp")
			}
			if !set || !status || !framed {
				t.Fatalf("console: set=%v status=%v framed=%v\n%+v", set, status, framed, traces)
			}
		})
	}
}

func TestBroadcast(t *testing.T) {
	js := []byte(`{"ip":"192.168.1.50","gwId":"bf123","active":2,"productKey":"keyabc","version":"3.3"}`)
	c := &Codec{Version: "3.3", Key: udpKey}
	enc, _ := ecbEncrypt(udpKey, js, true)
	pkt := pack55AA(0, 0x13, append([]byte{0, 0, 0, 0}, enc...), nil)
	got, err := DecodeBroadcast(pkt)
	if err != nil || !bytes.Equal(got, js) {
		t.Fatalf("got %q err %v", got, err)
	}
	_ = c
	f5, _ := pack6699(udpKey, 0, 0x13, append([]byte{0, 0, 0, 0}, js...), nil)
	if got, err := DecodeBroadcast(f5); err != nil || !bytes.Equal(got, js) {
		t.Fatalf("3.5 broadcast: %q %v", got, err)
	}
}

func TestFrameResync(t *testing.T) {
	c := &Codec{Version: "3.3", Key: []byte(testKey)}
	f := devicePack(c, 1, CmdStatus, []byte(`{"dps":{"1":true}}`))
	buf := append([]byte("junk"), f...)
	_, used, err := c.Unpack(buf, true)
	if err == nil || used != 4 {
		t.Fatalf("resync used=%d err=%v", used, err)
	}
	m, _, err := c.Unpack(buf[used:], true)
	if err != nil || !bytes.Contains(m.Payload, []byte(`"1":true`)) {
		t.Fatalf("after resync: %v %v", m, err)
	}
	if binary.BigEndian.Uint32(f) != prefix55AA {
		t.Fatal("prefix")
	}
	_ = strconv.Itoa
}
