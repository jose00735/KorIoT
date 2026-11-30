package bus

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/jose00735/koriot/core/verbose"
)

// Vendor app keys over the bus: a phone running the home asks the hub that
// has them (the owner's PC) on its own host topics, sealed with its host key,
// when the hub isn't reachable on the local network:
//
//	koriot/<home>/host/<phone>/appkeys/req  {id, vendor}
//	koriot/<home>/host/<phone>/appkeys/res  {id, keys | error}
//
// Only the owner's devices get them: family phones are refused.

type (
	keysReq struct {
		ID     string `json:"id"`
		Vendor string `json:"vendor"`
	}
	keysRes struct {
		ID    string          `json:"id"`
		Keys  json.RawMessage `json:"keys,omitempty"`
		Error string          `json:"error,omitempty"`
	}
)

// onKeysReq answers a request (hub side).
func (b *HubBus) onKeysReq(host string, q keysReq) {
	res := keysRes{ID: q.ID}
	switch {
	case b.isFamilyPhone(host):
		res.Error = "app keys are only for the owner's devices"
	case b.AppKeys == nil:
		res.Error = "this hub doesn't have app keys to give"
	default:
		k, err := b.AppKeys(q.Vendor)
		if err != nil {
			res.Error = err.Error()
		} else {
			res.Keys = k
		}
	}
	verbose.Logf(verbose.Process, "%s asked for %s's app keys over the bus: %s", host, q.Vendor, map[bool]string{true: "sent", false: res.Error}[res.Error == ""])
	b.toHost(host, "appkeys/res", res, false)
}

func (b *HubBus) isFamilyPhone(host string) bool {
	if b.People == nil {
		return false
	}
	for _, p := range b.People.List() {
		for _, ph := range p.Phones {
			if ph.ID == host && p.Role != "owner" {
				return true
			}
		}
	}
	return false
}

var keyWait = struct {
	sync.Mutex
	m map[string]chan keysRes
}{m: map[string]chan keysRes{}}

func (a *Agent) onKeysRes(m Message) {
	var r keysRes
	if o, err := OpenHost(a.Hosting.Key, m.Payload, &r); err != nil || o != "hub" {
		return
	}
	keyWait.Lock()
	ch := keyWait.m[r.ID]
	keyWait.Unlock()
	if ch != nil {
		select {
		case ch <- r:
		default:
		}
	}
}

// AppKeys asks the hub for a vendor app's keys over the bus (phone side).
func (a *Agent) AppKeys(ctx context.Context, vendor string) (json.RawMessage, error) {
	if !a.Connected() {
		return nil, errors.New("not connected to the hub's bus")
	}
	n := make([]byte, 8)
	rand.Read(n)
	q := keysReq{ID: hex.EncodeToString(n), Vendor: vendor}
	ch := make(chan keysRes, 1)
	keyWait.Lock()
	keyWait.m[q.ID] = ch
	keyWait.Unlock()
	defer func() { keyWait.Lock(); delete(keyWait.m, q.ID); keyWait.Unlock() }()
	if err := a.publish("appkeys/req", q, false); err != nil {
		return nil, err
	}
	t := time.NewTimer(12 * time.Second)
	defer t.Stop()
	select {
	case r := <-ch:
		if r.Error != "" {
			return nil, errors.New(r.Error)
		}
		return r.Keys, nil
	case <-t.C:
		return nil, errors.New("the hub didn't answer over the bus")
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
