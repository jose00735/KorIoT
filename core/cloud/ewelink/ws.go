package ewelink

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"

	"github.com/jose00735/koriot/core/netlog"
)

// ---- a small RFC 6455 client (text frames, ping/pong, close) ----

type wsConn struct {
	c      net.Conn
	br     *bufio.Reader
	mu     sync.Mutex
	server bool // servers don't mask (the test cloud)
}

func dialWS(ctx context.Context, raw string) (*wsConn, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, err
	}
	host := u.Host
	if u.Port() == "" {
		if u.Scheme == "wss" {
			host += ":443"
		} else {
			host += ":80"
		}
	}
	d := &net.Dialer{Timeout: 15 * time.Second}
	var c net.Conn
	if u.Scheme == "wss" {
		c, err = (&tls.Dialer{NetDialer: d, Config: &tls.Config{ServerName: u.Hostname()}}).DialContext(ctx, "tcp", host)
	} else {
		c, err = d.DialContext(ctx, "tcp", host)
	}
	if err != nil {
		return nil, err
	}
	kb := make([]byte, 16)
	rand.Read(kb)
	key := base64.StdEncoding.EncodeToString(kb)
	path := u.RequestURI()
	req := "GET " + path + " HTTP/1.1\r\nHost: " + u.Host + "\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n" +
		"Sec-WebSocket-Key: " + key + "\r\nSec-WebSocket-Version: 13\r\nUser-Agent: eWeLink_Android/v" + AppVersion + "\r\n\r\n"
	c.SetDeadline(time.Now().Add(15 * time.Second))
	if _, err := io.WriteString(c, req); err != nil {
		c.Close()
		return nil, err
	}
	br := bufio.NewReader(c)
	resp, err := http.ReadResponse(br, &http.Request{Method: "GET"})
	if err != nil {
		c.Close()
		return nil, err
	}
	if resp.StatusCode != 101 {
		c.Close()
		return nil, fmt.Errorf("websocket refused: %s", resp.Status)
	}
	h := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	if resp.Header.Get("Sec-WebSocket-Accept") != base64.StdEncoding.EncodeToString(h[:]) {
		c.Close()
		return nil, errors.New("websocket handshake mismatch")
	}
	c.SetDeadline(time.Time{})
	return &wsConn{c: c, br: br}, nil
}

func (w *wsConn) write(op byte, p []byte) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	hdr := []byte{0x80 | op}
	n := len(p)
	var m byte = 0x80
	if w.server {
		m = 0
	}
	switch {
	case n < 126:
		hdr = append(hdr, m|byte(n))
	case n < 65536:
		hdr = append(hdr, m|126, byte(n>>8), byte(n))
	default:
		hdr = append(hdr, m|127)
		hdr = binary.BigEndian.AppendUint64(hdr, uint64(n))
	}
	buf := append([]byte{}, p...)
	if !w.server {
		mask := make([]byte, 4)
		rand.Read(mask)
		hdr = append(hdr, mask...)
		for i := range buf {
			buf[i] ^= mask[i%4]
		}
	}
	w.c.SetWriteDeadline(time.Now().Add(10 * time.Second))
	_, err := w.c.Write(append(hdr, buf...))
	return err
}

// read returns the next text message.
func (w *wsConn) read() ([]byte, error) {
	var msg []byte
	for {
		h := make([]byte, 2)
		if _, err := io.ReadFull(w.br, h); err != nil {
			return nil, err
		}
		fin, op := h[0]&0x80 != 0, h[0]&0x0f
		n := int64(h[1] & 0x7f)
		switch n {
		case 126:
			b := make([]byte, 2)
			if _, err := io.ReadFull(w.br, b); err != nil {
				return nil, err
			}
			n = int64(binary.BigEndian.Uint16(b))
		case 127:
			b := make([]byte, 8)
			if _, err := io.ReadFull(w.br, b); err != nil {
				return nil, err
			}
			n = int64(binary.BigEndian.Uint64(b))
		}
		if n > 16<<20 {
			return nil, errors.New("websocket message too large")
		}
		var mask []byte
		if h[1]&0x80 != 0 {
			mask = make([]byte, 4)
			if _, err := io.ReadFull(w.br, mask); err != nil {
				return nil, err
			}
		}
		p := make([]byte, n)
		if _, err := io.ReadFull(w.br, p); err != nil {
			return nil, err
		}
		if mask != nil {
			for i := range p {
				p[i] ^= mask[i%4]
			}
		}
		switch op {
		case 8:
			return nil, io.EOF
		case 9:
			w.write(10, p)
			continue
		case 10:
			continue
		}
		msg = append(msg, p...)
		if fin {
			return msg, nil
		}
	}
}

func (w *wsConn) close() { w.write(8, nil); w.c.Close() }

// ---- the account's websocket ----

// Socket is one account's live connection to the cloud. Devices subscribe
// to their own updates; commands wait for the cloud's answer.
type Socket struct {
	C       *Client
	Trace   func(netlog.Trace)
	URL     string // set by tests; normally from Dispatch
	mu      sync.Mutex
	ws      *wsConn
	online  bool
	subs    map[string]map[int]func(params map[string]any, online *bool)
	nextSub int
	wait    map[string]chan map[string]any
	seq     int64
	stop    context.CancelFunc
	ready   chan struct{}
}

var (
	socketsMu sync.Mutex
	sockets   = map[string]*Socket{}
)

// Shared returns the account's socket, starting it on first use.
func Shared(s Session, trace func(netlog.Trace)) *Socket {
	socketsMu.Lock()
	defer socketsMu.Unlock()
	if k := sockets[s.APIKey]; k != nil {
		k.mu.Lock()
		if k.C.S.AT != s.AT && s.Since > k.C.S.Since {
			k.C.S = s
		}
		k.mu.Unlock()
		return k
	}
	k := &Socket{C: &Client{S: s, Trace: trace}, Trace: trace}
	k.Start()
	sockets[s.APIKey] = k
	return k
}

// Start connects in the background and keeps reconnecting.
func (k *Socket) Start() {
	ctx, cancel := context.WithCancel(context.Background())
	k.mu.Lock()
	k.stop = cancel
	k.ready = make(chan struct{})
	if k.subs == nil {
		k.subs = map[string]map[int]func(map[string]any, *bool){}
	}
	k.wait = map[string]chan map[string]any{}
	k.mu.Unlock()
	go k.run(ctx)
}

// Close stops the socket.
func (k *Socket) Close() {
	k.mu.Lock()
	if k.stop != nil {
		k.stop()
	}
	if k.ws != nil {
		k.ws.close()
	}
	k.mu.Unlock()
}

// Online reports whether the socket is signed in.
func (k *Socket) Online() bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.online
}

func (k *Socket) tr(dir, title string, f map[string]any, err error) {
	if k.Trace == nil {
		return
	}
	t := netlog.Trace{Dir: dir, Layer: "cloud", Name: "eWeLink", Title: title, Fields: f}
	if err != nil {
		t.Err = err.Error()
	}
	k.Trace(t)
}

func (k *Socket) run(ctx context.Context) {
	backoff := 2 * time.Second
	for ctx.Err() == nil {
		err := k.session(ctx)
		k.setOnline(false)
		if ctx.Err() != nil {
			return
		}
		if Expired(err) && k.C.S.RT != "" {
			if k.C.Refresh(ctx) == nil {
				continue
			}
		}
		k.tr("note", "cloud connection lost, retrying", map[string]any{"in_s": backoff.Seconds()}, err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		if backoff < 5*time.Minute {
			backoff *= 2
		}
	}
}

func (k *Socket) setOnline(on bool) {
	k.mu.Lock()
	changed := k.online != on
	k.online = on
	if on {
		select {
		case <-k.ready:
		default:
			close(k.ready)
		}
	} else if changed {
		k.ready = make(chan struct{})
	}
	var fns []func(map[string]any, *bool)
	if changed {
		for _, m := range k.subs {
			for _, f := range m {
				fns = append(fns, f)
			}
		}
	}
	k.mu.Unlock()
	for _, f := range fns {
		f(nil, &on)
	}
}

func (k *Socket) sequence() string {
	k.mu.Lock()
	defer k.mu.Unlock()
	s := time.Now().UnixMilli()
	if s <= k.seq {
		s = k.seq + 1
	}
	k.seq = s
	return strconv.FormatInt(s, 10)
}

func (k *Socket) session(ctx context.Context) error {
	u := k.URL
	if u == "" {
		var err error
		if u, err = k.C.Dispatch(ctx); err != nil {
			return err
		}
	}
	ws, err := dialWS(ctx, u)
	if err != nil {
		return err
	}
	defer ws.c.Close()
	k.mu.Lock()
	k.ws = ws
	s := k.C.S
	k.mu.Unlock()
	hello := map[string]any{"action": "userOnline", "at": s.AT, "apikey": s.APIKey, "appid": AppID,
		"nonce": Nonce(), "ts": strconv.FormatInt(time.Now().Unix(), 10), "userAgent": "app",
		"sequence": k.sequence(), "version": 8, "os": "Android", "model": Model, "romVersion": ROM, "appVersion": AppVersion}
	b, _ := json.Marshal(hello)
	if err := ws.write(1, b); err != nil {
		return err
	}
	ws.c.SetReadDeadline(time.Now().Add(20 * time.Second))
	first, err := ws.read()
	if err != nil {
		return err
	}
	var r struct {
		Error  int `json:"error"`
		Config struct {
			HB         int `json:"hb"`
			HBInterval int `json:"hbInterval"`
		} `json:"config"`
	}
	json.Unmarshal(first, &r)
	if r.Error != 0 {
		return &Error{Code: r.Error}
	}
	hb := time.Duration(r.Config.HBInterval) * time.Second * 8 / 10
	if hb <= 0 {
		hb = 90 * time.Second
	}
	k.tr("in", "cloud connected", map[string]any{"heartbeat_s": hb.Seconds()}, nil)
	k.setOnline(true)
	done := make(chan struct{})
	defer close(done)
	go func() {
		t := time.NewTicker(hb)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-ctx.Done():
				ws.c.Close()
				return
			case <-t.C:
				if ws.write(1, []byte("ping")) != nil {
					ws.c.Close()
					return
				}
			}
		}
	}()
	for {
		ws.c.SetReadDeadline(time.Now().Add(hb + 60*time.Second))
		msg, err := ws.read()
		if err != nil {
			return err
		}
		if string(msg) == "pong" {
			continue
		}
		var m map[string]any
		if json.Unmarshal(msg, &m) != nil {
			continue
		}
		k.dispatch(m)
	}
}

func (k *Socket) dispatch(m map[string]any) {
	if seq, _ := m["sequence"].(string); seq != "" {
		k.mu.Lock()
		ch := k.wait[seq]
		delete(k.wait, seq)
		k.mu.Unlock()
		if ch != nil {
			ch <- m
			return
		}
	}
	id, _ := m["deviceid"].(string)
	if id == "" {
		return
	}
	var on *bool
	if action, _ := m["action"].(string); action == "sysmsg" {
		if p, ok := m["params"].(map[string]any); ok {
			if o, ok := p["online"].(bool); ok {
				on = &o
			}
		}
	}
	params, _ := m["params"].(map[string]any)
	if params == nil && on == nil {
		return
	}
	k.mu.Lock()
	var fns []func(map[string]any, *bool)
	for _, f := range k.subs[id] {
		fns = append(fns, f)
	}
	k.mu.Unlock()
	if on != nil {
		params = nil
	}
	for _, f := range fns {
		f(params, on)
	}
}

// Subscribe receives a device's updates (params) and online changes. With
// both nil arguments it means the socket itself went up or down.
func (k *Socket) Subscribe(deviceID string, fn func(params map[string]any, online *bool)) (cancel func()) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.subs[deviceID] == nil {
		k.subs[deviceID] = map[int]func(map[string]any, *bool){}
	}
	k.nextSub++
	n := k.nextSub
	k.subs[deviceID][n] = fn
	return func() {
		k.mu.Lock()
		delete(k.subs[deviceID], n)
		k.mu.Unlock()
	}
}

// Update sends params to a device and returns the cloud's answer (which for
// queries like getHoursKwh carries the data under "config").
func (k *Socket) Update(ctx context.Context, deviceID, ownerAPIKey string, params map[string]any) (map[string]any, error) {
	k.mu.Lock()
	ready := k.ready
	k.mu.Unlock()
	select {
	case <-ready:
	case <-ctx.Done():
		return nil, errors.New("the eWeLink cloud isn't connected")
	case <-time.After(15 * time.Second):
		return nil, errors.New("the eWeLink cloud isn't connected")
	}
	seq := k.sequence()
	k.mu.Lock()
	ws, self := k.ws, k.C.S.APIKey
	ch := make(chan map[string]any, 1)
	k.wait[seq] = ch
	k.mu.Unlock()
	if ownerAPIKey == "" {
		ownerAPIKey = self
	}
	msg := map[string]any{"action": "update", "deviceid": deviceID, "apikey": ownerAPIKey, "selfApikey": self,
		"userAgent": "app", "sequence": seq, "params": params}
	b, _ := json.Marshal(msg)
	k.tr("out", "cloud update", map[string]any{"device": deviceID, "params": Mask(any(params))}, nil)
	if err := ws.write(1, b); err != nil {
		return nil, err
	}
	defer func() { k.mu.Lock(); delete(k.wait, seq); k.mu.Unlock() }()
	select {
	case r := <-ch:
		if e, _ := r["error"].(float64); e != 0 {
			reason, _ := r["reason"].(string)
			err := &Error{Code: int(e), Msg: reason}
			if int(e) == 504 {
				err.Msg = "the device didn't answer the cloud (offline?)"
			}
			return r, err
		}
		return r, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(15 * time.Second):
		return nil, errors.New("the eWeLink cloud didn't answer")
	}
}
