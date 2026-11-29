package tuya

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jose00735/koriot/core/driver"
	"github.com/jose00735/koriot/core/netlog"
	"github.com/jose00735/koriot/core/plugin"
)

func init() { driver.Register(Driver{}) }

// Driver is the "tuya-local" driver family.
type Driver struct{}

func (Driver) Name() string { return "tuya-local" }

// Port is the Tuya local TCP port.
const Port = 6668

// Open connects to a device and keeps the connection alive, reconnecting with
// backoff. It returns at once; Online reports when the device is reachable.
func (Driver) Open(ctx context.Context, t driver.Target, m *plugin.Manifest, cb driver.Callbacks) (driver.Conn, error) {
	if t.RemoteID == "" || len(t.Key) != 16 {
		return nil, errors.New("tuya-local needs the device id and its 16-character local key")
	}
	v := t.Version
	if v == "" {
		v = m.Options["version"]
	}
	if v == "" {
		v = "3.3"
	}
	if v != "3.3" && v != "3.4" && v != "3.5" {
		return nil, fmt.Errorf("Tuya protocol %s is not supported (3.3, 3.4, 3.5 are)", v)
	}
	if cb.Log == nil {
		cb.Log = func(string, ...any) {}
	}
	c := &Conn{t: t, version: v, cb: cb, done: make(chan struct{}), wake: make(chan struct{}, 1)}
	if s := firstNonEmpty(t.Options["update_dps"], m.Options["update_dps"]); s != "" {
		for _, p := range strings.Split(s, ",") {
			if n, err := strconv.Atoi(strings.TrimSpace(p)); err == nil {
				c.updateDPs = append(c.updateDPs, n)
			}
		}
	}
	go c.run()
	return c, nil
}

// Conn is one device connection.
type Conn struct {
	t         driver.Target
	version   string
	cb        driver.Callbacks
	updateDPs []int

	mu     sync.Mutex
	nc     net.Conn
	codec  *Codec
	seq    uint32
	online bool

	done      chan struct{}
	closeOnce sync.Once
	wake      chan struct{}
}

func firstNonEmpty(a ...string) string {
	for _, s := range a {
		if s != "" {
			return s
		}
	}
	return ""
}

func (c *Conn) addr() string {
	a := c.t.Address
	if a == "" {
		return ""
	}
	if _, _, err := net.SplitHostPort(a); err != nil {
		a = net.JoinHostPort(a, strconv.Itoa(Port))
	}
	return a
}

func (c *Conn) run() {
	backoff := 2 * time.Second
	for {
		select {
		case <-c.done:
			return
		default:
		}
		err := c.session()
		c.setOnline(false, err)
		select {
		case <-c.done:
			return
		case <-c.wake:
		case <-time.After(backoff):
		}
		if backoff < time.Minute {
			backoff *= 2
		}
		if err == nil {
			backoff = 2 * time.Second
		}
	}
}

func (c *Conn) setOnline(on bool, err error) {
	c.mu.Lock()
	changed := c.online != on
	c.online = on
	c.mu.Unlock()
	if changed || err != nil {
		c.cb.Online(on, err)
	}
	if !on && err != nil && changed {
		c.cb.T(netlog.Trace{Dir: "note", Layer: "device", Title: "disconnected", Err: err.Error()})
	}
}

// session runs one TCP connection until it fails.
func (c *Conn) session() error {
	addr := c.addr()
	if addr == "" {
		return errors.New("looking for it on your Wi-Fi (the hub listens for its announcements)")
	}
	raw, err := net.DialTimeout("tcp", addr, 5*time.Second)
	if err != nil {
		return err
	}
	defer raw.Close()
	var nc net.Conn = raw
	if c.cb.Packet != nil {
		nc = tap{Conn: raw, cb: c.cb}
	}
	codec := &Codec{Version: c.version, Key: []byte(c.t.Key), LocalKey: []byte(c.t.Key)}
	r := &reader{nc: nc, codec: codec}
	if c.version != "3.3" {
		c.cb.T(netlog.Trace{Dir: "note", Layer: "device", Title: "negotiating a session key (protocol " + c.version + ")",
			Fields: map[string]any{"address": addr, "encryption": map[string]string{"3.4": "AES-128-ECB + HMAC-SHA256", "3.5": "AES-128-GCM"}[c.version]}})
		if err := c.negotiate(nc, r, codec); err != nil {
			return fmt.Errorf("session key: %w", err)
		}
	}
	c.mu.Lock()
	c.nc, c.codec = nc, codec
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.nc, c.codec = nil, nil
		c.mu.Unlock()
	}()
	c.setOnline(true, nil)
	c.cb.Log("connected to %s (protocol %s)", addr, c.version)
	enc := "AES-128-ECB with the local key"
	if c.version == "3.4" {
		enc = "AES-128-ECB with the session key, HMAC-SHA256"
	} else if c.version == "3.5" {
		enc = "AES-128-GCM with the session key"
	}
	c.cb.T(netlog.Trace{Dir: "note", Layer: "device", Title: "connected to " + addr,
		Fields: map[string]any{"protocol": c.version, "encryption": enc, "port": Port}})
	if err := c.query(); err != nil {
		return err
	}

	errc := make(chan error, 1)
	go func() {
		for {
			nc.SetReadDeadline(time.Now().Add(45 * time.Second))
			m, err := r.next()
			if err != nil {
				errc <- err
				return
			}
			c.handle(m)
		}
	}()
	hb := time.NewTicker(10 * time.Second)
	defer hb.Stop()
	var poll <-chan time.Time
	if len(c.updateDPs) > 0 {
		t := time.NewTicker(30 * time.Second)
		defer t.Stop()
		poll = t.C
	}
	for {
		select {
		case <-c.done:
			return nil
		case err := <-errc:
			return err
		case <-hb.C:
			if err := c.send(CmdHeartBeat, c.heartbeatPayload()); err != nil {
				return err
			}
		case <-poll:
			if err := c.requestUpdate(); err != nil {
				return err
			}
		}
	}
}

func (c *Conn) negotiate(nc net.Conn, r *reader, codec *Codec) error {
	local := make([]byte, 16)
	if _, err := rand.Read(local); err != nil {
		return err
	}
	nc.SetDeadline(time.Now().Add(8 * time.Second))
	defer nc.SetDeadline(time.Time{})
	c.seq++
	f, err := codec.Pack(c.seq, CmdSessKeyNegStart, local)
	if err != nil {
		return err
	}
	if _, err := nc.Write(f); err != nil {
		return err
	}
	var resp *Message
	for resp == nil {
		m, err := r.next()
		if err != nil {
			return err
		}
		if m.Cmd == CmdSessKeyNegResp {
			resp = m
		}
	}
	p := resp.Payload
	if len(p) == 52 { // a return code may lead
		p = p[4:]
	}
	if len(p) < 48 {
		return fmt.Errorf("device answered with %d bytes", len(p))
	}
	remote, mac := p[:16], p[16:48]
	if !bytes.Equal(hmacSHA256(codec.LocalKey, local), mac) {
		return errors.New("the device did not prove it knows the key: check the local key")
	}
	c.seq++
	f, err = codec.Pack(c.seq, CmdSessKeyNegFinish, hmacSHA256(codec.LocalKey, remote))
	if err != nil {
		return err
	}
	if _, err := nc.Write(f); err != nil {
		return err
	}
	sk, err := SessionKey(c.version, codec.LocalKey, local, remote)
	if err != nil {
		return err
	}
	codec.Key = sk
	return nil
}

func (c *Conn) handle(m *Message) {
	if c.cb.Trace != nil {
		f := payloadFields(m.Payload)
		f["command"], f["seq"], f["protocol"] = CmdName(m.Cmd), m.Seq, c.version
		if m.HasRet {
			f["return_code"] = m.RetCode
		}
		title := CmdName(m.Cmd)
		if m.Cmd == CmdHeartBeat {
			title = "heartbeat answered"
		}
		c.cb.T(netlog.Trace{Dir: "in", Layer: "device", Title: dpsTitle(title, f), Fields: f})
	}
	if len(m.Payload) == 0 {
		return
	}
	i := bytes.IndexByte(m.Payload, '{')
	if i < 0 {
		return
	}
	var msg struct {
		DPS  map[string]any `json:"dps"`
		Data struct {
			DPS map[string]any `json:"dps"`
		} `json:"data"`
	}
	if err := json.Unmarshal(m.Payload[i:], &msg); err != nil {
		c.cb.Log("unreadable message (cmd %d): %v", m.Cmd, err)
		return
	}
	dps := msg.DPS
	if dps == nil {
		dps = msg.Data.DPS
	}
	if len(dps) > 0 {
		c.cb.Update(plugin.Raw(dps))
	}
}

func (c *Conn) send(cmd uint32, payload []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.nc == nil {
		return errors.New("device is not connected")
	}
	c.seq++
	f, err := c.codec.Pack(c.seq, cmd, payload)
	if err != nil {
		return err
	}
	if c.cb.Trace != nil {
		fl := payloadFields(payload)
		fl["command"], fl["seq"], fl["protocol"], fl["frame_bytes"] = CmdName(cmd), c.seq, c.version, len(f)
		title := CmdName(cmd)
		switch cmd {
		case CmdHeartBeat:
			title = "heartbeat"
		case CmdControl, CmdControlNew:
			title = "set"
		case CmdDPQuery, CmdDPQueryNew:
			title = "ask for the full state"
		case CmdUpdateDPs:
			title = "ask for fresh readings"
		}
		c.cb.T(netlog.Trace{Dir: "out", Layer: "device", Title: dpsTitle(title, fl), Fields: fl})
	}
	c.nc.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_, err = c.nc.Write(f)
	return err
}

func (c *Conn) now() string { return strconv.FormatInt(time.Now().Unix(), 10) }

func (c *Conn) heartbeatPayload() []byte {
	if c.version == "3.3" {
		b, _ := json.Marshal(map[string]string{"gwId": c.t.RemoteID, "devId": c.t.RemoteID})
		return b
	}
	return []byte("{}")
}

func (c *Conn) query() error {
	if c.version == "3.3" {
		b, _ := json.Marshal(map[string]string{"gwId": c.t.RemoteID, "devId": c.t.RemoteID, "uid": c.t.RemoteID, "t": c.now()})
		return c.send(CmdDPQuery, b)
	}
	return c.send(CmdDPQueryNew, []byte("{}"))
}

func (c *Conn) requestUpdate() error {
	b, _ := json.Marshal(map[string]any{"dpId": c.updateDPs})
	return c.send(CmdUpdateDPs, b)
}

// Write sends data point values.
func (c *Conn) Write(ctx context.Context, raw plugin.Raw) error {
	dps := map[string]any{}
	for k, v := range raw {
		dps[k] = v
	}
	if c.version == "3.3" {
		t, _ := strconv.Atoi(c.now())
		b, _ := json.Marshal(map[string]any{"devId": c.t.RemoteID, "uid": c.t.RemoteID, "t": strconv.Itoa(t), "dps": dps})
		return c.send(CmdControl, b)
	}
	b, _ := json.Marshal(map[string]any{"protocol": 5, "t": time.Now().Unix(), "data": map[string]any{"dps": dps}})
	return c.send(CmdControlNew, b)
}

// Refresh asks for the full state.
func (c *Conn) Refresh(ctx context.Context) error {
	if err := c.query(); err != nil {
		select { // not connected: try to connect now
		case c.wake <- struct{}{}:
		default:
		}
		return err
	}
	return nil
}

// Close ends the connection.
func (c *Conn) Close() error {
	c.closeOnce.Do(func() { close(c.done) })
	c.mu.Lock()
	if c.nc != nil {
		c.nc.Close()
	}
	c.mu.Unlock()
	return nil
}

// reader buffers a TCP stream into frames.
type reader struct {
	nc    net.Conn
	codec *Codec
	buf   []byte
}

func (r *reader) next() (*Message, error) {
	tmp := make([]byte, 4096)
	for {
		if len(r.buf) > 0 {
			m, used, err := r.codec.Unpack(r.buf, true)
			if err == ErrShort {
				// need more
			} else {
				r.buf = r.buf[used:]
				if err != nil {
					continue // skip a bad frame, keep the connection
				}
				return m, nil
			}
		}
		n, err := r.nc.Read(tmp)
		if n > 0 {
			r.buf = append(r.buf, tmp[:n]...)
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil, errors.New("the device closed the connection")
			}
			return nil, err
		}
	}
}
