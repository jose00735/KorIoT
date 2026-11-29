package samsungspp

import (
	"context"
	"encoding/hex"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/jose00735/koriot/core/driver"
	"github.com/jose00735/koriot/core/plugin"
)

func unhex(t *testing.T, s string) []byte {
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// Frames copied from the capture (phone → speaker and speaker → phone).
func TestFramesFromCapture(t *testing.T) {
	if got := hex.EncodeToString(Encode(typeMsg, 0x5f, []byte{0x70, KeyVolumeUp})); got != "00bb015f0002700fe1" {
		t.Fatalf("volume up = %s", got)
	}
	if got := hex.EncodeToString(Encode(typeMsg, 0x1d, []byte{0x60, 0x02, 0xff, 0xff, 0xff})); got != "00bb011d00056002ffffff82" {
		t.Fatalf("white = %s", got)
	}
	var d Decoder
	// two phone frames in one packet, then the speaker's frames, whose sums leave out the last byte
	in := "00bb0111000252016700bb0112000242015800bb01cd000c02100135300501020304050166" +
		"00bb01e1000351030239" + "00bb01f00004410225005d" + "00bb010800044107010056" + "00bb0001000001"
	fs, err := d.Feed(unhex(t, in))
	if err != nil {
		t.Fatal(err)
	}
	if len(fs) != 7 {
		t.Fatalf("%d frames", len(fs))
	}
	if m := Decode(fs[2].Payload); m[RawModel] != "50" {
		t.Fatalf("model %v", m)
	}
	if m := Decode(fs[3].Payload); m[RawLights] != "2" {
		t.Fatalf("lights %v", m)
	}
	if m := Decode(fs[5].Payload); m[RawMute] != true {
		t.Fatalf("mute %v", m)
	}
	if fs[6].Type != typeAck || fs[6].Seq != 1 {
		t.Fatalf("ack %+v", fs[6])
	}
	// split across reads
	var d2 Decoder
	a, _ := d2.Feed(unhex(t, "00bb015d0004"))
	b, _ := d2.Feed(unhex(t, "40040000a6"))
	if len(a) != 0 || len(b) != 1 || Describe(b[0].Payload) != "bass boost on" {
		t.Fatalf("split: %v %v", a, b)
	}
}

// fakeSpeaker answers like the MX-T50 did in the capture.
type fakeSpeaker struct {
	mu    sync.Mutex
	got   [][]byte
	vol   int
	muted bool
	light byte
}

func (s *fakeSpeaker) serve(t *testing.T, c net.Conn) {
	var d Decoder
	var seq byte = 0xcc
	buf := make([]byte, 256)
	say := func(p []byte) {
		seq++
		f := Encode(typeMsg, seq, p)
		// the speaker's own sum skips the last byte
		f[len(f)-1] = sumWithoutLast(typeMsg, seq, p)
		c.Write(f)
	}
	for {
		n, err := c.Read(buf)
		if err != nil {
			return
		}
		fs, _ := d.Feed(buf[:n])
		for _, f := range fs {
			s.mu.Lock()
			s.got = append(s.got, f.Payload)
			c.Write(Encode(typeAck, f.Seq, nil))
			p := f.Payload
			switch {
			case p[0] == 0x01:
				say(unhex(t, "021001353005010203040501"))
			case p[0] == 0x42 && p[1] == 0x01:
				say([]byte{0x41, 0x01, byte(s.vol), 0})
				say([]byte{0x41, 0x02, byte(s.vol), 0})
			case p[0] == 0x52 && p[1] == 0x03:
				say([]byte{0x51, 0x03, s.light})
			case p[0] == 0x42 && p[1] == 0x07:
				m := byte(2)
				if s.muted {
					m = 1
				}
				say([]byte{0x41, 0x07, m, 0})
			case p[0] == 0x70 && (p[1] == KeyVolumeUp || p[1] == KeyVolumeDown):
				if p[1] == KeyVolumeUp {
					s.vol++
				} else {
					s.vol--
				}
				say([]byte{0x41, 0x01, byte(s.vol), 0})
				say([]byte{0x41, 0x02, byte(s.vol), 0})
			case p[0] == 0x70 && p[1] == KeyMute:
				s.muted = !s.muted
				m := byte(2)
				if s.muted {
					m = 1
				}
				say([]byte{0x41, 0x07, m, 0})
			case p[0] == 0x50 && p[1] == 0x03:
				s.light = p[2]
				say([]byte{0x51, 0x03, p[2]})
			case p[0] == 0x70 && p[1] == KeyPowerOff:
				s.mu.Unlock()
				c.Close()
				return
			}
			s.mu.Unlock()
		}
	}
}

func (s *fakeSpeaker) sent() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for _, p := range s.got {
		out = append(out, hex.EncodeToString(p))
	}
	return out
}

func TestDriverAgainstFakeSpeaker(t *testing.T) {
	sp := &fakeSpeaker{vol: 35, light: 5}
	dial = func(ctx context.Context, mac string, ch int) (io.ReadWriteCloser, error) {
		a, b := net.Pipe()
		go sp.serve(t, b)
		return a, nil
	}
	defer func() { dial = defaultDial }()
	stepWait = 200 * time.Millisecond

	var mu sync.Mutex
	raw := plugin.Raw{}
	online := make(chan bool, 8)
	cb := driver.Callbacks{
		Update: func(r plugin.Raw) {
			mu.Lock()
			for k, v := range r {
				raw[k] = v
			}
			mu.Unlock()
		},
		Online: func(ok bool, err error) { online <- ok },
	}
	m := &plugin.Manifest{ID: "samsung-mx-t50", Options: map[string]string{"volume_max": "50"}}
	conn, err := drv{}.Open(context.Background(), driver.Target{DeviceID: "spk", Address: "00:11:22:33:44:55"}, m, cb)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if !<-online {
		t.Fatal("not online")
	}
	get := func(k string) any { mu.Lock(); defer mu.Unlock(); return raw[k] }
	deadline := time.Now().Add(3 * time.Second)
	for get(RawVolume) == nil || get(RawModel) == nil {
		if time.Now().After(deadline) {
			t.Fatalf("no state: %v", raw)
		}
		time.Sleep(20 * time.Millisecond)
	}
	ctx := context.Background()
	if err := conn.Write(ctx, plugin.Raw{RawVolume: 38}); err != nil {
		t.Fatal(err)
	}
	if get(RawVolume) != 38 || sp.vol != 38 {
		t.Fatalf("volume %v / %d", get(RawVolume), sp.vol)
	}
	if err := conn.Write(ctx, plugin.Raw{RawVolume: 36, RawMute: true}); err != nil {
		t.Fatal(err)
	}
	if sp.vol != 36 || !sp.muted {
		t.Fatalf("vol %d muted %v", sp.vol, sp.muted)
	}
	// muting again sends nothing
	n := len(sp.sent())
	time.Sleep(50 * time.Millisecond)
	if err := conn.Write(ctx, plugin.Raw{RawMute: true}); err != nil {
		t.Fatal(err)
	}
	if len(sp.sent()) != n {
		t.Fatalf("sent a toggle for a state it already had")
	}
	if err := conn.Write(ctx, plugin.Raw{RawRGB: "ff0000", RawEffect: "chorus", RawBass: true, RawKey: "next"}); err != nil {
		t.Fatal(err)
	}
	s := sp.sent()
	want := []string{"500307", "6002ff0000", "40040000", "4005010515", "7012"}
	tail := s[len(s)-len(want):]
	for i := range want {
		if tail[i] != want[i] {
			t.Fatalf("sent %v, want %v", tail, want)
		}
	}
	if err := conn.Write(ctx, plugin.Raw{RawPower: false}); err != nil {
		t.Fatal(err)
	}
	if <-online {
		t.Fatal("still online after power off")
	}
}

func TestPluginMapsCommands(t *testing.T) {
	ms, errs := plugin.LoadDir("../../../plugins")
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	m := ms["samsung-mx-t50"]
	if m == nil {
		t.Fatal("no samsung-mx-t50 plugin")
	}
	st := m.FromRaw(plugin.Raw{RawPower: true, RawVolume: 35, RawVolumeMax: 50, RawMute: false, RawBass: true, RawLights: "4", RawRGB: "ff0000", RawEffect: "wah"})
	if st["light_effect"]["effect"] != "Thunderbolt" || st["volume"]["level"] != 35.0 || st["equalizer"]["bass"] != true ||
		st["sound_effect"]["effect"] != "Wah-wah" || st["color"]["h"] != 0.0 || st["switch"]["on"] != true {
		t.Fatalf("state %v", st)
	}
}

// The Android app's bridge: token check, paired list, then a byte pipe.
func TestBridge(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				buf := make([]byte, 200)
				n, _ := c.Read(buf)
				line := string(buf[:n])
				switch line {
				case "tok paired\n":
					c.Write([]byte(`ok [{"name":"[AV] Samsung MX-T50","mac":"00:11:22:33:44:55"}]` + "\n"))
				case "tok connect 00:11:22:33:44:55 0\n":
					c.Write([]byte("ok\n"))
					n, _ := c.Read(buf)
					c.Write(buf[:n]) // echo
				default:
					c.Write([]byte("err not allowed\n"))
				}
			}(c)
		}
	}()
	t.Setenv("KORIOT_BT_BRIDGE", ln.Addr().String())
	t.Setenv("KORIOT_BT_TOKEN", "tok")
	ps, err := PairedDevices(context.Background())
	if err != nil || len(ps) != 1 || ps[0].MAC != "00:11:22:33:44:55" {
		t.Fatalf("%v %v", ps, err)
	}
	rw, err := defaultDial(context.Background(), "00:11:22:33:44:55", 0)
	if err != nil {
		t.Fatal(err)
	}
	rw.Write([]byte{0x00, 0xbb})
	got := make([]byte, 2)
	if _, err := io.ReadFull(rw, got); err != nil || got[1] != 0xbb {
		t.Fatalf("%x %v", got, err)
	}
	rw.Close()
	t.Setenv("KORIOT_BT_TOKEN", "wrong")
	if _, err := defaultDial(context.Background(), "00:11:22:33:44:55", 0); err == nil || err.Error() != "not allowed" {
		t.Fatalf("want refusal, got %v", err)
	}
}
