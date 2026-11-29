package samsungspp

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jose00735/koriot/core/driver"
	"github.com/jose00735/koriot/core/netlog"
	"github.com/jose00735/koriot/core/plugin"
)

func init() { driver.Register(drv{}) }

type drv struct{}

func (drv) Name() string { return "samsung-spp" }

// Reconnect waits between attempts while the speaker is off or away.
var (
	retryMin = 15 * time.Second
	retryMax = 2 * time.Minute
	ackWait  = 1500 * time.Millisecond
	stepWait = 400 * time.Millisecond
)

// Open starts keeping a link to the speaker (Target.Address is its Bluetooth
// address). Options: channel (0 = by service; BlueZ uses 2), volume_max.
func (drv) Open(ctx context.Context, t driver.Target, m *plugin.Manifest, cb driver.Callbacks) (driver.Conn, error) {
	if _, err := ParseMAC(t.Address); err != nil {
		return nil, err
	}
	opt := func(k string) string {
		if v, ok := t.Options[k]; ok {
			return v
		}
		return m.Options[k]
	}
	ch, _ := strconv.Atoi(opt("channel"))
	vmax, _ := strconv.Atoi(opt("volume_max"))
	if vmax <= 0 {
		vmax = 50
	}
	cctx, cancel := context.WithCancel(context.Background())
	c := &conn{t: t, cb: cb, channel: ch, vmax: vmax, ctx: cctx, cancel: cancel,
		wake: make(chan struct{}, 1), up: make(chan struct{}), acks: map[byte]chan struct{}{},
		changed: make(chan struct{}, 8), state: map[string]any{}}
	go c.run()
	return c, nil
}

type conn struct {
	t       driver.Target
	cb      driver.Callbacks
	channel int
	vmax    int
	ctx     context.Context
	cancel  context.CancelFunc
	wake    chan struct{}

	mu      sync.Mutex
	rw      io.ReadWriteCloser
	up      chan struct{} // closed while connected
	seq     byte
	acks    map[byte]chan struct{}
	state   map[string]any
	changed chan struct{} // a report arrived

	wmu sync.Mutex // one command at a time
}

func (c *conn) log(format string, a ...any) {
	if c.cb.Log != nil {
		c.cb.Log(format, a...)
	}
}

func (c *conn) online(ok bool, err error) {
	if c.cb.Online != nil {
		c.cb.Online(ok, err)
	}
}

func (c *conn) update(r map[string]any) {
	if c.cb.Update != nil && len(r) > 0 {
		c.cb.Update(plugin.Raw(r))
	}
}

// run keeps the link up: connect, talk until it drops, wait, again.
func (c *conn) run() {
	wait := retryMin
	for c.ctx.Err() == nil {
		dctx, cancel := context.WithTimeout(c.ctx, 30*time.Second)
		rw, err := dial(dctx, c.t.Address, c.channel)
		cancel()
		if err != nil {
			if c.ctx.Err() != nil {
				return
			}
			c.online(false, friendly(err))
			c.update(map[string]any{RawPower: false})
			select {
			case <-c.ctx.Done():
				return
			case <-c.wake:
			case <-time.After(wait):
				wait = min(wait*2, retryMax)
			}
			continue
		}
		wait = retryMin
		c.session(rw)
	}
}

func friendly(err error) error {
	if errors.Is(err, ErrNoBluetooth) {
		return err
	}
	return fmt.Errorf("looking for it over Bluetooth: the speaker is off, out of range or connected to another phone's Samsung app (%v)", err)
}

func (c *conn) session(rw io.ReadWriteCloser) {
	c.mu.Lock()
	c.rw = rw
	c.up = make(chan struct{})
	up := c.up
	c.mu.Unlock()
	c.cb.T(netlog.Trace{Dir: "note", Layer: "device", Device: c.t.DeviceID, Title: "Bluetooth link open", Fields: map[string]any{"address": c.t.Address}})

	done := make(chan error, 1)
	go func() { done <- c.read(rw) }()
	close(up)
	c.online(true, nil)
	c.update(map[string]any{RawPower: true, RawVolumeMax: c.vmax})
	go c.hello()

	var err error
	select {
	case err = <-done:
	case <-c.ctx.Done():
		rw.Close()
		<-done
		return
	}
	rw.Close()
	c.mu.Lock()
	c.rw = nil
	c.up = make(chan struct{})
	for s, ch := range c.acks {
		close(ch)
		delete(c.acks, s)
	}
	c.mu.Unlock()
	c.cb.T(netlog.Trace{Dir: "note", Layer: "device", Device: c.t.DeviceID, Title: "Bluetooth link closed", Err: errString(err)})
	c.online(false, errors.New("the speaker closed the Bluetooth link (turned off?)"))
	c.update(map[string]any{RawPower: false})
}

func errString(err error) string {
	if err == nil || errors.Is(err, io.EOF) {
		return ""
	}
	return err.Error()
}

// hello is what the Samsung app sends after connecting: who are you, then
// the settings the app shows.
func (c *conn) hello() {
	for _, p := range [][]byte{{0x01}, {0x04}} {
		if err := c.send(p, true); err != nil {
			c.log("samsung-spp hello: %v", err)
			return
		}
	}
	c.Refresh(c.ctx)
}

func (c *conn) read(rw io.Reader) error {
	var d Decoder
	buf := make([]byte, 512)
	for {
		n, err := rw.Read(buf)
		if n > 0 {
			c.cb.P(netlog.Packet{Proto: "rfcomm", Dir: "in", Remote: c.t.Address, Len: n, Device: c.t.DeviceID, Hex: hex.EncodeToString(buf[:min(n, 64)])})
			frames, ferr := d.Feed(buf[:n])
			if ferr != nil {
				c.log("samsung-spp: %v", ferr)
			}
			for _, f := range frames {
				c.handle(f)
			}
		}
		if err != nil {
			return err
		}
	}
}

func (c *conn) handle(f Frame) {
	if f.Type == typeAck {
		c.mu.Lock()
		if ch, ok := c.acks[f.Seq]; ok {
			close(ch)
			delete(c.acks, f.Seq)
		}
		c.mu.Unlock()
		return
	}
	r := Decode(f.Payload)
	c.cb.T(netlog.Trace{Dir: "in", Layer: "device", Device: c.t.DeviceID, Title: Describe(f.Payload), Fields: map[string]any{"payload": hex.EncodeToString(f.Payload)}})
	if len(r) == 0 {
		return
	}
	c.mu.Lock()
	for k, v := range r {
		c.state[k] = v
	}
	c.mu.Unlock()
	c.update(r)
	select {
	case c.changed <- struct{}{}:
	default:
	}
}

// send writes one message; with wait it also waits for the speaker's ack.
func (c *conn) send(p []byte, wait bool) error {
	c.mu.Lock()
	rw := c.rw
	if rw == nil {
		c.mu.Unlock()
		return errors.New("the speaker isn't connected")
	}
	c.seq++
	seq := c.seq
	ack := make(chan struct{})
	c.acks[seq] = ack
	c.mu.Unlock()
	frame := Encode(typeMsg, seq, p)
	c.cb.T(netlog.Trace{Dir: "out", Layer: "device", Device: c.t.DeviceID, Title: Describe(p), Fields: map[string]any{"payload": hex.EncodeToString(p)}})
	c.cb.P(netlog.Packet{Proto: "rfcomm", Dir: "out", Remote: c.t.Address, Len: len(frame), Device: c.t.DeviceID, Hex: hex.EncodeToString(frame)})
	if _, err := rw.Write(frame); err != nil {
		rw.Close()
		return err
	}
	if !wait {
		return nil
	}
	select {
	case <-ack:
		return nil
	case <-time.After(ackWait):
		c.mu.Lock()
		delete(c.acks, seq)
		c.mu.Unlock()
		return errors.New("the speaker didn't confirm the command")
	case <-c.ctx.Done():
		return c.ctx.Err()
	}
}

func (c *conn) connected() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.rw != nil
}

func (c *conn) get(k string) (any, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.state[k]
	return v, ok
}

// Refresh asks for everything the app shows.
func (c *conn) Refresh(ctx context.Context) error {
	if !c.connected() {
		c.poke()
		return nil
	}
	for _, p := range [][]byte{{0x52, 0x03}, {0x42, 0x01}, {0x42, 0x04}, {0x42, 0x07}, {0x52, 0x01}} {
		if err := c.send(p, true); err != nil {
			return err
		}
	}
	return nil
}

func (c *conn) poke() {
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

// Write carries out raw writes, in a fixed order.
func (c *conn) Write(ctx context.Context, raw plugin.Raw) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	if v, ok := raw[RawPower]; ok {
		on, _ := v.(bool)
		if !on {
			if !c.connected() {
				return nil
			}
			return c.send([]byte{0x70, KeyPowerOff}, false)
		}
		if !c.connected() {
			c.poke()
			c.mu.Lock()
			up := c.up
			c.mu.Unlock()
			select {
			case <-up:
			case <-time.After(12 * time.Second):
				return errors.New("the speaker didn't answer over Bluetooth. It turns on with its own button or with the TV; KorIoT connects as soon as it's on")
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		if len(raw) == 1 {
			return nil
		}
	}
	if !c.connected() {
		c.poke()
		return errors.New("the speaker isn't connected over Bluetooth yet")
	}
	if v, ok := raw[RawLights]; ok {
		n, err := strconv.Atoi(fmt.Sprint(v))
		if err != nil || LightModes[byte(n)] == "" {
			return fmt.Errorf("unknown light mode %v", v)
		}
		if err := c.send([]byte{0x50, 0x03, byte(n)}, true); err != nil {
			return err
		}
	}
	if v, ok := raw[RawRGB]; ok {
		b, err := hex.DecodeString(strings.TrimPrefix(fmt.Sprint(v), "#"))
		if err != nil || len(b) != 3 {
			return fmt.Errorf("colour %v isn't rrggbb", v)
		}
		if m, _ := c.get(RawLights); fmt.Sprint(m) != "7" {
			if err := c.send([]byte{0x50, 0x03, 0x07}, true); err != nil {
				return err
			}
		}
		if err := c.send([]byte{0x60, 0x02, b[0], b[1], b[2]}, true); err != nil {
			return err
		}
		c.remember(RawRGB, hex.EncodeToString(b))
	}
	if v, ok := raw[RawVolume]; ok {
		if err := c.setVolume(ctx, v); err != nil {
			return err
		}
	}
	if v, ok := raw[RawMute]; ok {
		want, _ := v.(bool)
		cur, known := c.get(RawMute)
		if !known || cur != want {
			if err := c.send([]byte{0x70, KeyMute}, true); err != nil {
				return err
			}
		}
	}
	if v, ok := raw[RawBass]; ok {
		on, _ := v.(bool)
		val := byte(0x01)
		if on {
			val = 0x00
		}
		if err := c.send([]byte{0x40, 0x04, 0x00, val}, true); err != nil {
			return err
		}
	}
	if v, ok := raw[RawEffect]; ok {
		name := fmt.Sprint(v)
		fx, ok := Effects[name]
		if !ok {
			return fmt.Errorf("unknown DJ effect %q", name)
		}
		lv := byte(EffectLevel)
		if name == "off" {
			lv = 0x01
		}
		if err := c.send([]byte{0x40, 0x05, 0x01, fx, lv}, true); err != nil {
			return err
		}
		c.remember(RawEffect, name)
	}
	if v, ok := raw[RawKey]; ok {
		k := map[string]byte{"play_pause": KeyPlayPause, "next": KeyNext, "previous": KeyPrevious}[fmt.Sprint(v)]
		if k == 0 {
			return fmt.Errorf("unknown media key %v", v)
		}
		if err := c.send([]byte{0x70, k}, true); err != nil {
			return err
		}
	}
	return nil
}

// remember keeps what the speaker doesn't report itself (colour, DJ effect).
func (c *conn) remember(k string, v any) {
	c.mu.Lock()
	c.state[k] = v
	c.mu.Unlock()
	c.update(map[string]any{k: v})
}

// setVolume steps with the volume keys (the app has no "set volume to n"
// command) until the speaker reports the target.
func (c *conn) setVolume(ctx context.Context, v any) error {
	f, ok := toInt(v)
	if !ok {
		return fmt.Errorf("volume %v isn't a number", v)
	}
	target := max(0, min(f, c.vmax))
	if _, known := c.get(RawVolume); !known {
		if err := c.send([]byte{0x42, 0x01}, true); err != nil {
			return err
		}
		c.waitChange(ctx)
	}
	stuck := 0
	for i := 0; i < 2*c.vmax+4; i++ {
		curV, known := c.get(RawVolume)
		cur, _ := toInt(curV)
		if !known {
			return errors.New("the speaker didn't say its volume")
		}
		if cur == target {
			return nil
		}
		key := byte(KeyVolumeUp)
		if cur > target {
			key = KeyVolumeDown
		}
		if err := c.send([]byte{0x70, key}, true); err != nil {
			return err
		}
		if !c.waitChange(ctx) {
			if stuck++; stuck >= 3 {
				return fmt.Errorf("the speaker stopped at volume %d", cur)
			}
		} else {
			stuck = 0
		}
	}
	return errors.New("the volume didn't reach the target")
}

func (c *conn) waitChange(ctx context.Context) bool {
	select {
	case <-c.changed:
		for { // drain the second report (41 02 follows 41 01)
			select {
			case <-c.changed:
			case <-time.After(30 * time.Millisecond):
				return true
			}
		}
	case <-time.After(stepWait):
		return false
	case <-ctx.Done():
		return false
	}
}

func toInt(v any) (int, bool) {
	switch x := v.(type) {
	case int:
		return x, true
	case int64:
		return int(x), true
	case float64:
		return int(x + 0.5), true
	case string:
		n, err := strconv.Atoi(x)
		return n, err == nil
	}
	return 0, false
}

func (c *conn) Close() error {
	c.cancel()
	c.mu.Lock()
	if c.rw != nil {
		c.rw.Close()
	}
	c.mu.Unlock()
	return nil
}
