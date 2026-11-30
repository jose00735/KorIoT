// Package bus is KorIoT's message bus: a small MQTT 3.1.1 broker that runs
// inside the active hub (phones at home connect to it), a client for the
// free cloud relays, and the bridge between them. Standard library only.
//
// The broker supports what KorIoT uses: user/password login checked by the
// hub, QoS 0 and 1 from clients (delivered to subscribers at QoS 0),
// retained messages, + and # wildcards, keep-alive and last will.
package bus

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"github.com/jose00735/koriot/core/verbose"
	"io"
	"net"
	"strings"
	"sync"
	"time"
)

const (
	pConnect     = 1
	pConnack     = 2
	pPublish     = 3
	pPuback      = 4
	pSubscribe   = 8
	pSuback      = 9
	pUnsubscribe = 10
	pUnsuback    = 11
	pPingreq     = 12
	pPingresp    = 13
	pDisconnect  = 14
)

type packet struct {
	typ   byte
	flags byte
	body  []byte
}

func readPacket(r *bufio.Reader) (packet, error) {
	h, err := r.ReadByte()
	if err != nil {
		return packet{}, err
	}
	n, mul := 0, 1
	for i := 0; i < 4; i++ {
		b, err := r.ReadByte()
		if err != nil {
			return packet{}, err
		}
		n += int(b&127) * mul
		if b&128 == 0 {
			break
		}
		mul *= 128
	}
	if n > 1<<20 {
		return packet{}, errors.New("packet too large")
	}
	body := make([]byte, n)
	if _, err := io.ReadFull(r, body); err != nil {
		return packet{}, err
	}
	return packet{typ: h >> 4, flags: h & 15, body: body}, nil
}

func encode(typ, flags byte, body []byte) []byte {
	out := []byte{typ<<4 | flags}
	n := len(body)
	for {
		b := byte(n % 128)
		n /= 128
		if n > 0 {
			b |= 128
		}
		out = append(out, b)
		if n == 0 {
			break
		}
	}
	return append(out, body...)
}

func str(s string) []byte {
	return append(binary.BigEndian.AppendUint16(nil, uint16(len(s))), s...)
}

func readStr(b []byte) (string, []byte, error) {
	if len(b) < 2 {
		return "", nil, errors.New("short string")
	}
	n := int(binary.BigEndian.Uint16(b))
	if len(b) < 2+n {
		return "", nil, errors.New("short string")
	}
	return string(b[2 : 2+n]), b[2+n:], nil
}

// Match reports whether a topic matches an MQTT filter (+ and #).
func Match(filter, topic string) bool {
	f, t := strings.Split(filter, "/"), strings.Split(topic, "/")
	for i, p := range f {
		if p == "#" {
			return true
		}
		if i >= len(t) {
			return false
		}
		if p != "+" && p != t[i] {
			return false
		}
	}
	return len(f) == len(t)
}

// Message is one published message.
type Message struct {
	Topic   string
	Payload []byte
	Retain  bool
	From    string // who published it (broker login, or "hub")
}

// Login decides who may connect, and what they may read and write.
type Login func(user, pass string) (who string, ok bool, canRead, canWrite func(topic string) bool)

// Broker is the hub's MQTT broker.
type Broker struct {
	Login    Login
	mu       sync.Mutex
	clients  map[*session]bool
	retained map[string]Message
	local    []localSub
	ln       net.Listener
}

type localSub struct {
	filter string
	fn     func(Message)
}

type session struct {
	c        net.Conn
	who      string
	canRead  func(string) bool
	canWrite func(string) bool
	subs     []string
	wmu      sync.Mutex
}

func (s *session) send(b []byte) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	s.c.SetWriteDeadline(time.Now().Add(10 * time.Second))
	_, err := s.c.Write(b)
	return err
}

// NewBroker makes a broker; Serve or Listen start it.
func NewBroker(login Login) *Broker {
	return &Broker{Login: login, clients: map[*session]bool{}, retained: map[string]Message{}}
}

// Listen serves MQTT on addr (":1883") until Close.
func (b *Broker) Listen(addr string) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	b.mu.Lock()
	b.ln = ln
	b.mu.Unlock()
	go b.Serve(ln)
	return nil
}

// Serve accepts connections from ln.
func (b *Broker) Serve(ln net.Listener) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		go b.handle(c)
	}
}

// Close stops listening and drops every client.
func (b *Broker) Close() {
	b.mu.Lock()
	if b.ln != nil {
		b.ln.Close()
	}
	for s := range b.clients {
		s.c.Close()
	}
	b.mu.Unlock()
}

// Clients counts connected clients.
func (b *Broker) Clients() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.clients)
}

// Subscribe receives messages inside the hub (no network).
func (b *Broker) Subscribe(filter string, fn func(Message)) {
	b.mu.Lock()
	b.local = append(b.local, localSub{filter, fn})
	var ret []Message
	for t, m := range b.retained {
		if Match(filter, t) {
			ret = append(ret, m)
		}
	}
	b.mu.Unlock()
	for _, m := range ret {
		fn(m)
	}
}

// Publish delivers a message from inside the hub.
func (b *Broker) Publish(m Message) {
	if m.From == "" {
		m.From = "hub"
	}
	b.route(m)
}

// Retained returns the retained message of a topic.
func (b *Broker) Retained(topic string) (Message, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	m, ok := b.retained[topic]
	return m, ok
}

func (b *Broker) route(m Message) {
	verbose.Logf(verbose.Broker, "broker: %s → %s (%s)", nameOf(m.From, ""), m.Topic, size(m))
	b.mu.Lock()
	if m.Retain {
		if len(m.Payload) == 0 {
			delete(b.retained, m.Topic)
		} else {
			b.retained[m.Topic] = m
		}
	}
	var targets []*session
	for s := range b.clients {
		if s.canRead != nil && !s.canRead(m.Topic) {
			continue
		}
		for _, f := range s.subs {
			if Match(f, m.Topic) {
				targets = append(targets, s)
				break
			}
		}
	}
	var fns []func(Message)
	for _, l := range b.local {
		if Match(l.filter, m.Topic) {
			fns = append(fns, l.fn)
		}
	}
	b.mu.Unlock()
	pkt := publishPacket(m.Topic, m.Payload, m.Retain)
	for _, s := range targets {
		s.send(pkt)
	}
	for _, fn := range fns {
		fn(m)
	}
}

func publishPacket(topic string, payload []byte, retain bool) []byte {
	var flags byte
	if retain {
		flags = 1
	}
	return encode(pPublish, flags, append(str(topic), payload...))
}

func (b *Broker) handle(c net.Conn) {
	defer c.Close()
	r := bufio.NewReader(c)
	c.SetReadDeadline(time.Now().Add(15 * time.Second))
	p, err := readPacket(r)
	if err != nil || p.typ != pConnect {
		return
	}
	// CONNECT: protocol name, level, flags, keepalive, client id, [will], [user], [pass]
	_, rest, err := readStr(p.body)
	if err != nil || len(rest) < 4 {
		return
	}
	flags := rest[1]
	keep := time.Duration(binary.BigEndian.Uint16(rest[2:4])) * time.Second
	rest = rest[4:]
	_, rest, err = readStr(rest) // client id
	if err != nil {
		return
	}
	var will *Message
	if flags&0x04 != 0 {
		var wt, wp string
		if wt, rest, err = readStr(rest); err != nil {
			return
		}
		if wp, rest, err = readStr(rest); err != nil {
			return
		}
		will = &Message{Topic: wt, Payload: []byte(wp), Retain: flags&0x20 != 0}
	}
	var user, pass string
	if flags&0x80 != 0 {
		if user, rest, err = readStr(rest); err != nil {
			return
		}
	}
	if flags&0x40 != 0 {
		if pass, _, err = readStr(rest); err != nil {
			return
		}
	}
	s := &session{c: c}
	ok := b.Login == nil
	if b.Login != nil {
		s.who, ok, s.canRead, s.canWrite = b.Login(user, pass)
	}
	if !ok {
		verbose.Warnf(verbose.Broker, "broker: login refused for %q from %s", user, c.RemoteAddr())
		s.send(encode(pConnack, 0, []byte{0, 5})) // not authorised
		return
	}
	verbose.Logf(verbose.Broker, "broker: %s connected from %s", nameOf(s.who, user), c.RemoteAddr())
	if will != nil && s.canWrite != nil && !s.canWrite(will.Topic) {
		will = nil
	}
	s.send(encode(pConnack, 0, []byte{0, 0}))
	b.mu.Lock()
	b.clients[s] = true
	b.mu.Unlock()
	clean := false
	defer func() {
		verbose.Logf(verbose.Broker, "broker: %s left", nameOf(s.who, user))
		b.mu.Lock()
		delete(b.clients, s)
		b.mu.Unlock()
		if !clean && will != nil {
			will.From = s.who
			b.route(*will)
		}
	}()
	if keep == 0 {
		keep = 10 * time.Minute
	}
	for {
		c.SetReadDeadline(time.Now().Add(keep * 3 / 2))
		p, err := readPacket(r)
		if err != nil {
			return
		}
		switch p.typ {
		case pPublish:
			qos := (p.flags >> 1) & 3
			topic, rest, err := readStr(p.body)
			if err != nil {
				return
			}
			var id []byte
			if qos > 0 {
				if len(rest) < 2 {
					return
				}
				id, rest = rest[:2], rest[2:]
			}
			if qos == 1 {
				s.send(encode(pPuback, 0, id))
			}
			if strings.ContainsAny(topic, "+#") || (s.canWrite != nil && !s.canWrite(topic)) {
				verbose.Warnf(verbose.Broker, "broker: %s may not publish on %s: dropped", nameOf(s.who, user), topic)
				continue // not theirs to write: dropped
			}
			b.route(Message{Topic: topic, Payload: append([]byte{}, rest...), Retain: p.flags&1 != 0, From: s.who})
		case pSubscribe:
			if len(p.body) < 2 {
				return
			}
			id, rest := p.body[:2], p.body[2:]
			var codes []byte
			var newSubs []string
			for len(rest) > 0 {
				f, r2, err := readStr(rest)
				if err != nil || len(r2) < 1 {
					return
				}
				rest = r2[1:]
				newSubs = append(newSubs, f)
				codes = append(codes, 0)
			}
			verbose.Logf(verbose.Broker, "broker: %s subscribed to %s", nameOf(s.who, user), strings.Join(newSubs, ", "))
			b.mu.Lock()
			s.subs = append(s.subs, newSubs...)
			var ret []Message
			for t, m := range b.retained {
				if s.canRead != nil && !s.canRead(t) {
					continue
				}
				for _, f := range newSubs {
					if Match(f, t) {
						ret = append(ret, m)
						break
					}
				}
			}
			b.mu.Unlock()
			s.send(encode(pSuback, 0, append(id, codes...)))
			for _, m := range ret {
				s.send(publishPacket(m.Topic, m.Payload, true))
			}
		case pUnsubscribe:
			if len(p.body) < 2 {
				return
			}
			id, rest := p.body[:2], p.body[2:]
			for len(rest) > 0 {
				f, r2, err := readStr(rest)
				if err != nil {
					return
				}
				rest = r2
				b.mu.Lock()
				keepS := s.subs[:0]
				for _, x := range s.subs {
					if x != f {
						keepS = append(keepS, x)
					}
				}
				s.subs = keepS
				b.mu.Unlock()
			}
			s.send(encode(pUnsuback, 0, id))
		case pPingreq:
			s.send(encode(pPingresp, 0, nil))
		case pDisconnect:
			clean = true
			return
		}
	}
}

// ---- client (for phones and for the bridge to the cloud relays) ----

// Client is a reconnecting MQTT client.
type Client struct {
	Addr    string // host:port
	Dial    func(addr string) (net.Conn, error)
	ID      string
	User    string
	Pass    string
	Will    *Message
	OnState func(connected bool, err error)
	mu      sync.Mutex
	conn    net.Conn
	subs    map[string]func(Message)
	stop    chan struct{}
	pid     uint16
	closed  bool
}

// Start connects in the background and keeps reconnecting.
func (c *Client) Start() {
	c.mu.Lock()
	if c.subs == nil {
		c.subs = map[string]func(Message){}
	}
	c.stop = make(chan struct{})
	c.mu.Unlock()
	go c.run()
}

// Close disconnects for good.
func (c *Client) Close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return
	}
	c.closed = true
	close(c.stop)
	if c.conn != nil {
		c.conn.Write(encode(pDisconnect, 0, nil))
		c.conn.Close()
	}
}

// Subscribe adds a subscription (kept across reconnects).
func (c *Client) Subscribe(filter string, fn func(Message)) {
	c.mu.Lock()
	if c.subs == nil {
		c.subs = map[string]func(Message){}
	}
	c.subs[filter] = fn
	conn := c.conn
	c.mu.Unlock()
	if conn != nil {
		c.sendSub(conn, filter)
	}
}

func (c *Client) sendSub(conn net.Conn, filter string) {
	c.mu.Lock()
	c.pid++
	id := c.pid
	c.mu.Unlock()
	verbose.Logf(verbose.Broker, "%s: subscribe %s", c.ID, filter)
	body := binary.BigEndian.AppendUint16(nil, id)
	body = append(append(body, str(filter)...), 1)
	conn.Write(encode(pSubscribe, 2, body))
}

// Connected reports the connection state.
func (c *Client) Connected() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.conn != nil
}

// Publish sends a message (QoS 1); it fails when disconnected.
func (c *Client) Publish(m Message) error {
	c.mu.Lock()
	conn := c.conn
	c.pid++
	id := c.pid
	c.mu.Unlock()
	if conn == nil {
		verbose.Warnf(verbose.Broker, "%s: not connected: %s not sent", c.ID, m.Topic)
		return errors.New("not connected to the bus")
	}
	verbose.Logf(verbose.Broker, "%s: → %s (%s)", c.ID, m.Topic, size(m))
	var flags byte = 2
	if m.Retain {
		flags |= 1
	}
	body := append(str(m.Topic), byte(id>>8), byte(id))
	_, err := conn.Write(encode(pPublish, flags, append(body, m.Payload...)))
	return err
}

func (c *Client) run() {
	backoff := time.Second
	for {
		err := c.session()
		if c.OnState != nil {
			c.OnState(false, err)
		}
		select {
		case <-c.stop:
			return
		case <-time.After(backoff):
		}
		if backoff < time.Minute {
			backoff *= 2
		}
	}
}

func (c *Client) session() error {
	dial := c.Dial
	if dial == nil {
		dial = func(a string) (net.Conn, error) { return net.DialTimeout("tcp", a, 10*time.Second) }
	}
	conn, err := dial(c.Addr)
	if err != nil {
		verbose.Warnf(verbose.Broker, "%s: can't reach %s: %v", c.ID, c.Addr, err)
		return err
	}
	defer conn.Close()
	var flags byte = 0x02 // clean session
	body := append(str("MQTT"), 4)
	var tail []byte
	tail = append(tail, str(c.ID)...)
	if c.Will != nil {
		flags |= 0x04
		if c.Will.Retain {
			flags |= 0x20
		}
		tail = append(append(tail, str(c.Will.Topic)...), str(string(c.Will.Payload))...)
	}
	if c.User != "" {
		flags |= 0x80
		tail = append(tail, str(c.User)...)
	}
	if c.Pass != "" {
		flags |= 0x40
		tail = append(tail, str(c.Pass)...)
	}
	body = append(append(body, flags, 0, 60), tail...)
	if _, err := conn.Write(encode(pConnect, 0, body)); err != nil {
		return err
	}
	r := bufio.NewReader(conn)
	conn.SetReadDeadline(time.Now().Add(15 * time.Second))
	p, err := readPacket(r)
	if err != nil {
		return err
	}
	if p.typ != pConnack || len(p.body) < 2 || p.body[1] != 0 {
		verbose.Errorf(verbose.Broker, "%s: %s refused the login as %q", c.ID, c.Addr, c.User)
		return fmt.Errorf("the bus refused the login")
	}
	verbose.Logf(verbose.Broker, "%s: connected to %s as %q", c.ID, c.Addr, c.User)
	defer verbose.Logf(verbose.Broker, "%s: disconnected from %s", c.ID, c.Addr)
	c.mu.Lock()
	c.conn = conn
	filters := make([]string, 0, len(c.subs))
	for f := range c.subs {
		filters = append(filters, f)
	}
	c.mu.Unlock()
	defer func() { c.mu.Lock(); c.conn = nil; c.mu.Unlock() }()
	for _, f := range filters {
		c.sendSub(conn, f)
	}
	if c.OnState != nil {
		c.OnState(true, nil)
	}
	done := make(chan struct{})
	defer close(done)
	go func() {
		t := time.NewTicker(30 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				conn.Write(encode(pPingreq, 0, nil))
			}
		}
	}()
	for {
		conn.SetReadDeadline(time.Now().Add(95 * time.Second))
		p, err := readPacket(r)
		if err != nil {
			return err
		}
		if p.typ != pPublish {
			continue
		}
		qos := (p.flags >> 1) & 3
		topic, rest, err := readStr(p.body)
		if err != nil {
			return err
		}
		if qos > 0 && len(rest) >= 2 {
			id := rest[:2]
			rest = rest[2:]
			conn.Write(encode(pPuback, 0, id))
		}
		m := Message{Topic: topic, Payload: append([]byte{}, rest...), Retain: p.flags&1 != 0}
		verbose.Logf(verbose.Broker, "%s: ← %s (%s)", c.ID, topic, size(m))
		c.mu.Lock()
		var fns []func(Message)
		for f, fn := range c.subs {
			if Match(f, topic) {
				fns = append(fns, fn)
			}
		}
		c.mu.Unlock()
		for _, fn := range fns {
			fn(m)
		}
	}
}

func nameOf(who, user string) string {
	switch {
	case who != "":
		return who
	case user != "":
		return user
	}
	return "the hub"
}

func size(m Message) string {
	r := fmt.Sprintf("%d B", len(m.Payload))
	if m.Retain {
		r += ", retained"
	}
	return r
}
