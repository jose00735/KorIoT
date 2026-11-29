package identity

import (
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"
)

// Member is the certificate the master signs for each person's phone (or
// the PC, the Pi): who they are, the keys of that device, their role and
// what kind of peer it is.
type Member struct {
	Type     string `json:"typ"` // "member"
	Home     string `json:"home"`
	User     string `json:"user"`
	Name     string `json:"name"` // what the app greets them with
	Role     string `json:"role"` // owner, member, guest, tenant
	Peer     string `json:"peer"`
	PeerKey  B64    `json:"peer_key"`           // signs envelopes, orders, leases
	UserKey  B64    `json:"user_key,omitempty"` // fingerprint-bound, signs sign-ins
	Category string `json:"category"`           // main, standby, peer, display, node
	Hub      bool   `json:"hub,omitempty"`      // may sign leases, grant renewals, log checkpoints
	Issued   int64  `json:"issued"`
	Expires  int64  `json:"expires"`
	Serial   int64  `json:"serial"`
}

// Revocations is the master-signed list of removed peers and users.
type Revocations struct {
	Type    string   `json:"typ"` // "revocations"
	Home    string   `json:"home"`
	Version int64    `json:"version"`
	Peers   []string `json:"peers,omitempty"`
	Users   []string `json:"users,omitempty"`
	Serials []int64  `json:"serials,omitempty"` // revoked grant / certificate serials
}

// Home is what every peer knows about its home: the root key, who is in it
// (membership certificates) and who was removed.
type Home struct {
	ID      string
	Root    []byte // the master's root public key
	mu      sync.RWMutex
	members map[string]Member // by peer ID
	revoked Revocations
}

// NewHome starts an empty view of a home.
func NewHome(id string, root []byte) *Home {
	return &Home{ID: id, Root: root, members: map[string]Member{}}
}

// AddMember checks a membership certificate against the root key and keeps it.
func (h *Home) AddMember(sd Signed) (Member, error) {
	var m Member
	if err := sd.Open(h.Root, &m); err != nil {
		return m, fmt.Errorf("membership: %w", err)
	}
	if m.Type != "member" || m.Home != h.ID {
		return m, errors.New("membership for another home")
	}
	if PeerID(m.PeerKey) != m.Peer {
		return m, errors.New("membership names the wrong key")
	}
	h.mu.Lock()
	if old, ok := h.members[m.Peer]; !ok || m.Serial > old.Serial {
		h.members[m.Peer] = m
	}
	h.mu.Unlock()
	return m, nil
}

// SetRevocations installs a newer revocation list.
func (h *Home) SetRevocations(sd Signed) error {
	var r Revocations
	if err := sd.Open(h.Root, &r); err != nil {
		return fmt.Errorf("revocations: %w", err)
	}
	if r.Home != h.ID {
		return errors.New("revocations for another home")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if r.Version >= h.revoked.Version {
		h.revoked = r
	}
	return nil
}

func contains[T comparable](list []T, v T) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// Member returns a valid (not expired, not revoked) member by peer ID.
func (h *Home) Member(peer string, now time.Time) (Member, error) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	m, ok := h.members[peer]
	switch {
	case !ok:
		return m, errors.New("unknown peer")
	case m.Expires != 0 && now.Unix() > m.Expires:
		return m, errors.New("membership expired")
	case contains(h.revoked.Peers, peer), contains(h.revoked.Users, m.User), contains(h.revoked.Serials, m.Serial):
		return m, errors.New("access was removed")
	}
	return m, nil
}

// Revoked reports whether a grant or certificate serial was revoked.
func (h *Home) Revoked(serial int64) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return contains(h.revoked.Serials, serial)
}

// Members lists everyone known.
func (h *Home) Members() []Member {
	h.mu.RLock()
	defer h.mu.RUnlock()
	out := make([]Member, 0, len(h.members))
	for _, m := range h.members {
		out = append(out, m)
	}
	return out
}

// ---- envelopes: every message on the bus ----

// Envelope carries one message between peers. Body is plain JSON for public
// things (leases, revocations) or a Sealed message.
type Envelope struct {
	V     int             `json:"v"`
	Type  string          `json:"t"` // lease, cmd, res, state, delta, act, cfg, budget, hello, session
	From  string          `json:"from"`
	To    string          `json:"to,omitempty"` // peer ID or "" for everyone allowed
	Seq   uint64          `json:"seq"`
	TS    int64           `json:"ts"`
	Epoch uint64          `json:"epoch,omitempty"`
	KID   string          `json:"kid,omitempty"` // site key that sealed the body
	Body  json.RawMessage `json:"body"`
	Sig   B64             `json:"sig,omitempty"`
}

func (e *Envelope) digest() ([]byte, error) {
	c := *e
	c.Sig = nil
	b, err := json.Marshal(c)
	if err != nil {
		return nil, err
	}
	return sha256Sum(b), nil
}

// SignWith fills From and Sig.
func (e *Envelope) SignWith(s Signer) error {
	e.V = 1
	e.From = PeerID(s.Public())
	e.Sig = nil
	d, err := e.digest()
	if err != nil {
		return err
	}
	e.Sig, err = s.SignDigest(d)
	return err
}

// Sender checks envelopes: the signature against the sender's membership,
// and that seq only goes up (replays and duplicates are dropped).
type Sender struct {
	Home *Home
	mu   sync.Mutex
	last map[string]uint64
}

// ErrReplay marks an envelope already seen.
var ErrReplay = errors.New("already seen")

// Check verifies an envelope and returns the sender's membership.
func (s *Sender) Check(e Envelope, now time.Time) (Member, error) {
	m, err := s.Home.Member(e.From, now)
	if err != nil {
		return m, err
	}
	d, err := e.digest()
	if err != nil {
		return m, err
	}
	if !Verify(m.PeerKey, d, e.Sig) {
		return m, errors.New("bad signature")
	}
	if e.TS != 0 && (now.Unix()-e.TS > 7*24*3600 || e.TS-now.Unix() > 300) {
		return m, errors.New("timestamp out of range")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.last == nil {
		s.last = map[string]uint64{}
	}
	if e.Seq <= s.last[e.From] {
		return m, ErrReplay
	}
	s.last[e.From] = e.Seq
	return m, nil
}
