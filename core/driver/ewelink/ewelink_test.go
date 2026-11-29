package ewelink

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	ck "github.com/jose00735/koriot/core/cloud/ewelink"
	"github.com/jose00735/koriot/core/driver"
	"github.com/jose00735/koriot/core/model"
	"github.com/jose00735/koriot/core/plugin"
	"github.com/jose00735/koriot/plugins"
)

func TestDecodeHours(t *testing.T) {
	// first characters of the real capture (12:32, load ~1 kW since 02:35)
	got := DecodeHours("031101098090043000a05")
	want := []float64{0.31, 1.01, 0.98, 0.90, 0.43, 0, 10.05}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("%v", got)
		}
	}
}

func TestLANCrypto(t *testing.T) {
	data, iv, err := LANEncrypt([]byte(`{"switches":[{"switch":"on","outlet":0}]}`), ck.FakeDeviceKey)
	if err != nil {
		t.Fatal(err)
	}
	p, err := LANDecrypt(data, iv, ck.FakeDeviceKey)
	if err != nil || !strings.Contains(string(p), `"switch":"on"`) {
		t.Fatal(err, string(p))
	}
	if _, err := LANDecrypt(data, iv, "other-key"); err == nil {
		// a wrong key usually breaks the padding; if not, JSON parsing catches it
		t.Log("wrong key decrypted without a padding error")
	}
}

func rr(name string, typ uint16, data []byte) []byte {
	b := encodeName(name)
	b = binary.BigEndian.AppendUint16(b, typ)
	b = binary.BigEndian.AppendUint16(b, 0x8001)
	b = binary.BigEndian.AppendUint32(b, 120)
	b = binary.BigEndian.AppendUint16(b, uint16(len(data)))
	return append(b, data...)
}

func txt(kv ...string) []byte {
	var b []byte
	for _, s := range kv {
		b = append(b, byte(len(s)))
		b = append(b, s...)
	}
	return b
}

func TestParseAnnounce(t *testing.T) {
	data, iv, _ := LANEncrypt([]byte(`{"switches":[{"switch":"off","outlet":0}],"power":"5000"}`), ck.FakeDeviceKey)
	inst := "eWeLink_1000000001._ewelink._tcp.local"
	m := make([]byte, 12)
	m[2] = 0x84
	binary.BigEndian.PutUint16(m[6:], 3)
	m = append(m, rr(inst, 16, txt("txtvers=1", "id=1000000001", "type=plug", "apivers=1", "seq=7", "encrypt=true", "iv="+iv, "data1="+data))...)
	srv := []byte{0, 0, 0, 0, 0x1f, 0x91}
	srv = append(srv, encodeName("eWeLink_1000000001.local")...)
	m = append(m, rr(inst, 33, srv)...)
	m = append(m, rr("eWeLink_1000000001.local", 1, []byte{192, 168, 1, 50})...)
	as := parseAnnounces(m, net.IPv4(192, 168, 1, 99))
	if len(as) != 1 || as[0].DeviceID != "1000000001" || as[0].Host != "192.168.1.50:8081" {
		t.Fatalf("%+v", as)
	}
	p, err := as[0].Params(ck.FakeDeviceKey)
	if err != nil || p["power"] != "5000" {
		t.Fatal(p, err)
	}
}

func manifest(t *testing.T) *plugin.Manifest {
	ms, errs := plugin.LoadFS(plugins.FS, "builtin")
	if m := ms["sonoff-powr3"]; m != nil {
		return m
	}
	t.Fatal("no sonoff-powr3 plugin", errs)
	return nil
}

type sink struct {
	mu     sync.Mutex
	raw    plugin.Raw
	online bool
	hours  *driver.HourlyEnergy
	ch     chan struct{}
}

func (s *sink) cb() driver.Callbacks {
	return driver.Callbacks{
		Update: func(r plugin.Raw) {
			s.mu.Lock()
			for k, v := range r {
				s.raw[k] = v
			}
			s.mu.Unlock()
			select {
			case s.ch <- struct{}{}:
			default:
			}
		},
		Online: func(on bool, _ error) { s.mu.Lock(); s.online = on; s.mu.Unlock() },
		Hourly: func(h driver.HourlyEnergy) { s.mu.Lock(); s.hours = &h; s.mu.Unlock() },
	}
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for i := 0; i < 100; i++ {
		if ok() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("timed out waiting for " + what)
}

func TestDriverOverLAN(t *testing.T) {
	var mu sync.Mutex
	var got []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b struct {
			Data, IV string
		}
		json.NewDecoder(r.Body).Decode(&b)
		p, err := LANDecrypt(b.Data, b.IV, ck.FakeDeviceKey)
		if err != nil {
			w.Write([]byte(`{"error":400}`))
			return
		}
		var m map[string]any
		json.Unmarshal(p, &m)
		mu.Lock()
		got = append(got, map[string]any{"path": r.URL.Path, "params": m})
		mu.Unlock()
		if r.URL.Path == "/zeroconf/getHoursKwh" {
			d, iv, _ := LANEncrypt([]byte(`{"hoursKwhData":"031101"}`), ck.FakeDeviceKey)
			json.NewEncoder(w).Encode(map[string]any{"error": 0, "seq": 1, "iv": iv, "data": d})
			return
		}
		w.Write([]byte(`{"error":0,"seq":1}`))
	}))
	defer srv.Close()
	m := manifest(t)
	s := &sink{raw: plugin.Raw{}, ch: make(chan struct{}, 4)}
	c, err := Driver{name: "ewelink-lan"}.Open(context.Background(), driver.Target{DeviceID: "d1", RemoteID: "1000000001",
		Address: strings.TrimPrefix(srv.URL, "http://"), Key: ck.FakeDeviceKey}, m, s.cb())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	raw, _ := m.ToRaw(modelCmd("switch", "off", nil), nil)
	if err := c.Write(context.Background(), raw); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	first := got[len(got)-1]
	mu.Unlock()
	b, _ := json.Marshal(first)
	if !strings.Contains(string(b), `"path":"/zeroconf/switches"`) || !strings.Contains(string(b), `"switch":"off"`) {
		t.Fatal(string(b))
	}
	waitFor(t, "history", func() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.hours != nil })
	s.mu.Lock()
	h := s.hours.KWh
	s.mu.Unlock()
	if h[0] != 0.31 || h[1] != 1.01 {
		t.Fatal(h)
	}
}

func TestDriverOverCloud(t *testing.T) {
	f := ck.NewFakeCloud("me@example.com", "pw")
	defer f.Close()
	f.Hours = "031101098"
	ctx := context.Background()
	cl := &ck.Client{Base: f.Base}
	sess, err := cl.Login(ctx, "me@example.com", "pw", "+57")
	if err != nil {
		t.Fatal(err)
	}
	// point the shared socket at the fake
	sock := &ck.Socket{C: cl, URL: f.WSURL()}
	sock.Start()
	defer sock.Close()
	m := manifest(t)
	s := &sink{raw: plugin.Raw{}, ch: make(chan struct{}, 16)}
	k := Key{DeviceKey: ck.FakeDeviceKey, Session: &sess}
	c := &conn{t: driver.Target{DeviceID: "d1", RemoteID: ck.FakeDevice, Key: k.String()}, cb: s.cb(), key: k, sock: sock,
		kick: make(chan struct{}, 1), live: time.Hour}
	c.ctx, c.cancel = context.WithCancel(ctx)
	c.unsub = append(c.unsub, sock.Subscribe(ck.FakeDevice, c.onCloud))
	go c.loop()
	defer c.Close()
	waitFor(t, "live readings", func() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.raw["power"] != nil })
	st := m.FromRaw(s.raw)
	if w, _ := st.Float("power_meter", "watts"); w != 1048.17 {
		t.Fatalf("watts %v (%v)", w, st)
	}
	if v, _ := st.Float("power_meter", "volts"); v != 119.79 {
		t.Fatalf("volts %v", v)
	}
	raw, _ := m.ToRaw(modelCmd("switch", "off", nil), nil)
	if err := c.Write(ctx, raw); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "switch off", func() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.raw["switch"] == "off" })
	waitFor(t, "history", func() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.hours != nil })
	s.mu.Lock()
	n := len(s.hours.KWh)
	s.mu.Unlock()
	if n != HistoryHours {
		t.Fatalf("history hours %d", n)
	}
}

func modelCmd(capability, action string, params map[string]any) model.Command {
	if action == "off" || action == "on" {
		return model.Command{DeviceID: "d1", Capability: capability, Action: "set", Params: map[string]any{"on": action == "on"}}
	}
	return model.Command{DeviceID: "d1", Capability: capability, Action: action, Params: params}
}
