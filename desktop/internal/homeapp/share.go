package homeapp

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"github.com/jose00735/koriot/core/identity"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/jose00735/koriot/core/bus"
	"github.com/jose00735/koriot/core/lease"
)

// ---- this device's hub on the home network (the PC as main hub) ----

// ShareView is what the Hubs tab shows about sharing this hub.
type ShareView struct {
	On   bool   `json:"on"`
	Link string `json:"link,omitempty"` // koriot://pair?… for the phones
	Addr string `json:"addr,omitempty"`
	Err  string `json:"error,omitempty"`
}

func lanIP() string {
	c, err := net.Dial("udp", "192.0.2.1:9") // no packet is sent: this only picks the outgoing interface
	if err == nil {
		defer c.Close()
		return c.LocalAddr().(*net.UDPAddr).IP.String()
	}
	return "127.0.0.1"
}

func (m *Manager) shareLink() (string, string) {
	m.mu.Lock()
	tok, id := m.st.ShareToken, m.st.LocalID
	m.mu.Unlock()
	name, _ := os.Hostname()
	if name == "" {
		name = "PC"
	}
	addr := net.JoinHostPort(lanIP(), fmt.Sprint(HubPort))
	q := url.Values{"hub": {id}, "name": {name}, "addr": {addr}, "secret": {tok}}
	return "koriot://pair?" + q.Encode(), addr
}

// Share turns on or off this hub's API on the home network, so phones can
// pair with it and work through it (it stays the main hub; they stand by).
func (m *Manager) Share(on bool) (ShareView, error) {
	m.mu.Lock()
	if on && m.st.ShareToken == "" {
		b := make([]byte, 20)
		rand.Read(b)
		m.st.ShareToken = hex.EncodeToString(b)
	}
	m.st.ShareOn = on
	m.save()
	srv := m.shareSrv
	m.shareSrv = nil
	hb := m.bus
	m.bus = nil
	m.mu.Unlock()
	if hb != nil {
		hb.Stop()
	}
	if srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		srv.Shutdown(ctx)
		cancel()
	}
	if !on {
		m.log("info", "this hub is no longer offered on the home network")
		return ShareView{}, nil
	}
	ln, err := net.Listen("tcp", fmt.Sprintf(":%d", HubPort))
	if err != nil {
		return ShareView{Err: err.Error()}, fmt.Errorf("can't offer the hub on port %d: %w", HubPort, err)
	}
	mux := http.NewServeMux()
	mux.Handle("/api/", http.StripPrefix("/api", m.apiServer(m.st.ShareToken).Handler()))
	// the message bus: phones at home connect to it (MQTT, port 1883)
	nb := &bus.HubBus{H: m.Local, People: m.people, Guard: m.guard, Token: m.st.ShareToken, Dir: m.hubDir, AppKeys: m.appKeys}
	if err := nb.Start(); err != nil {
		m.log("warn", "the message bus couldn't start: "+err.Error())
	} else {
		m.mu.Lock()
		m.bus = nb
		m.mu.Unlock()
	}
	hs := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	m.mu.Lock()
	m.shareSrv = hs
	m.mu.Unlock()
	go hs.Serve(ln)
	link, addr := m.shareLink()
	m.log("ok", "this hub is offered on the home network at "+addr+": phones can pair with it")
	return ShareView{On: true, Link: link, Addr: addr}, nil
}

// ShareState reports the sharing state.
func (m *Manager) ShareState() ShareView {
	m.mu.Lock()
	on := m.st.ShareOn && m.shareSrv != nil
	m.mu.Unlock()
	if !on {
		return ShareView{}
	}
	link, addr := m.shareLink()
	return ShareView{On: true, Link: link, Addr: addr}
}

// ---- standing in for the main hub (active/passive) ----

// failover watches the main hub this device works through. If it stops
// answering for a lease's lifetime (90 s), this device takes over (its hub
// leads with the copy of the home it keeps). When the main hub has answered
// again for 2 minutes, this device hands back. The rule is core/lease's.
func (m *Manager) failover() {
	t := time.NewTicker(10 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-m.stop:
			return
		case <-t.C:
			m.failoverStep(time.Now())
		}
	}
}

func (m *Manager) failoverStep(now time.Time) {
	rem, ok := m.active()
	if !ok || rem.Member {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	err := remoteCall(ctx, rem, "GET", "/hub", nil, nil)
	cancel()
	m.mu.Lock()
	if err == nil {
		m.alive[rem.ID] = now
		if m.upSince.IsZero() {
			m.upSince = now
		}
	} else {
		m.upSince = time.Time{}
	}
	last := m.alive[rem.ID]
	if last.IsZero() {
		last = m.started // never reached since start: give it a lease's time
	}
	st := lease.State{
		Me:      "local",
		Hubs:    []lease.Hub{{Peer: rem.ID, Category: "main", Priority: 100}, {Peer: "local", Category: "standby", Priority: 50}},
		Current: &lease.Lease{Type: "lease", Holder: rem.ID, Epoch: 1, Expires: last.Add(lease.Valid).Unix()},
		Now:     now,
		Leading: m.standIn,
		MyEpoch: 1,
	}
	if m.standIn {
		st.MyEpoch = 2
		if !m.upSince.IsZero() && now.Sub(m.upSince) >= lease.Settle {
			st.Ready = []string{rem.ID}
		}
		st.Current = nil
	}
	act := lease.Decide(st)
	m.mu.Unlock()
	switch act {
	case lease.TakeOver:
		m.mu.Lock()
		m.standIn = true
		m.mu.Unlock()
		m.Local.SetRole("leader")
		m.log("warn", fmt.Sprintf("%s stopped answering: %s took over the home with its copy (automations and devices run here until it's back)", rem.Name, strings.ToLower(localName())))
	case lease.HandOver:
		m.mu.Lock()
		m.standIn = false
		m.mu.Unlock()
		m.Local.SetRole("standby")
		m.log("ok", rem.Name+" is back: handed the home back to it")
		go m.mirror()
	}
}

// StandingIn reports whether this device leads while the main hub is away.
func (m *Manager) StandingIn() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.standIn
}

// JoinLink reads koriot://join?hub=…&name=…&addr=…&inv=….
func JoinLink(link string) (Remote, string, error) {
	u, err := url.Parse(strings.TrimSpace(link))
	if err != nil || u.Scheme != "koriot" || u.Host != "join" {
		return Remote{}, "", fmt.Errorf("that is not a KorIoT invite (it starts with koriot://join?)")
	}
	q := u.Query()
	r := Remote{ID: q.Get("hub"), Name: q.Get("name"), Addr: q.Get("addr")}
	if r.ID == "" || r.Addr == "" || q.Get("inv") == "" {
		return Remote{}, "", fmt.Errorf("the invite is incomplete: ask for a new QR code")
	}
	return r, q.Get("inv"), nil
}

// Join uses an invite from the People screen of another hub: this phone
// gets its own token there and works through that hub as that person.
func (m *Manager) Join(ctx context.Context, link, phoneName, peerKey string) (Remote, error) {
	r, code, err := JoinLink(link)
	if err != nil {
		return r, err
	}
	var out struct {
		Hub, Token, Person, Name, Role, Home, Phone string
		HubKey                                      identity.B64 `json:"hub_key"`
	}
	body, _ := json.Marshal(map[string]string{"code": code, "phone": phoneName, "peer_key": peerKey})
	c, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	if err := remoteCall(c, r, "POST", "/join", bytes.NewReader(body), &out); err != nil {
		return r, fmt.Errorf("couldn't join %s: %w", r.Name, err)
	}
	r.Token, r.Member, r.Person, r.Role, r.HubKey, r.Home, r.PhoneID = out.Token, out.Role != "owner", out.Person, out.Role, out.HubKey, out.Home, out.Phone
	if r.Member {
		m.lockMember()
	}
	if r, err = m.Pair(ctx, r); err != nil {
		return r, err
	}
	if err := m.Activate(r.ID); err != nil {
		return r, err
	}
	m.log("ok", fmt.Sprintf("joined %s as %s (%s)", r.Name, out.Name, out.Role))
	return r, nil
}
