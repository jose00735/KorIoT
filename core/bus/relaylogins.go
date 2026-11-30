package bus

import (
	"context"
	"fmt"
	"time"
)

// Relay logins for family phones.
//
// The hub's own relay login stays on the hub. A family phone that reaches
// devices for the hub gets its own login on each relay that has an API key:
// it may publish and subscribe under koriot/<home>/host/<its id>/ and nothing
// else. Removing the person (or ending that phone's sessions) deletes it.

// phoneUser is a family phone's login name on the relays.
func phoneUser(host string) string { return "koriot-" + host }

// HostingForPhone is what a family phone gets: its host key and its own
// relay logins (made on first use). The hub's login is never in it.
func (b *HubBus) HostingForPhone(ctx context.Context, host string) Hosting {
	h := b.HostingFor(host)
	h.Relays = nil
	b.mu.Lock()
	rs := append([]Relay(nil), b.set.Relays...)
	have := append([]Relay(nil), b.set.PhoneLogins[host]...)
	b.mu.Unlock()
	for _, r := range rs {
		if r.API == nil {
			h.Notes = append(h.Notes, fmt.Sprintf("%s has no API key: family phones don't use it", r.Addr))
			continue
		}
		var cur *Relay
		for i := range have {
			if have[i].Addr == r.Addr {
				cur = &have[i]
			}
		}
		key := host + "|" + r.Addr
		b.mu.Lock()
		done := b.ensured[key]
		b.mu.Unlock()
		login := Relay{Addr: r.Addr, User: phoneUser(host)}
		if cur != nil {
			login.Pass = cur.Pass
		} else {
			login.Pass = randPass()
		}
		if cur == nil || !done {
			if err := r.API.PhoneLogin(ctx, login.User, login.Pass, b.hostPrefix(host)); err != nil {
				h.Notes = append(h.Notes, fmt.Sprintf("%s: couldn't make this phone's login: %v", r.Addr, err))
				if cur == nil {
					continue
				}
			} else {
				b.mu.Lock()
				b.ensured[key] = true
				if b.set.PhoneLogins == nil {
					b.set.PhoneLogins = map[string][]Relay{}
				}
				ls := b.set.PhoneLogins[host][:0:0]
				for _, l := range b.set.PhoneLogins[host] {
					if l.Addr != r.Addr {
						ls = append(ls, l)
					}
				}
				b.set.PhoneLogins[host] = append(ls, login)
				saveSettings(b.Dir, b.set)
				b.mu.Unlock()
			}
		}
		h.Relays = append(h.Relays, login)
	}
	return h
}

// dropRelayLogins forgets the phone logins on a relay that went away and
// deletes them there in the background. Called with b.mu held.
func (b *HubBus) dropRelayLogins(r Relay) {
	var users []string
	for h, ls := range b.set.PhoneLogins {
		keep := ls[:0:0]
		for _, l := range ls {
			if l.Addr == r.Addr {
				users = append(users, l.User)
				delete(b.ensured, h+"|"+r.Addr)
			} else {
				keep = append(keep, l)
			}
		}
		if len(keep) == 0 {
			delete(b.set.PhoneLogins, h)
		} else {
			b.set.PhoneLogins[h] = keep
		}
	}
	if r.API == nil || len(users) == 0 {
		return
	}
	api := *r.API
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		for _, u := range users {
			api.DropLogin(ctx, u)
		}
	}()
}

// apiSetup checks each relay's API key, gives the hub's own login a new
// password once (family phones got the old one before 0.17), and deletes the
// logins of phones no longer in the home.
func (b *HubBus) apiSetup() {
	b.apiMu.Lock()
	defer b.apiMu.Unlock()
	b.mu.Lock()
	rs := append([]Relay(nil), b.set.Relays...)
	b.mu.Unlock()
	restart := false
	for _, r := range rs {
		if r.API == nil {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		err := r.API.Check(ctx)
		if err == nil && !r.API.Rotated && r.User != "" {
			np := randPass()
			if err = r.API.SetPassword(ctx, r.User, np); err != nil {
				err = fmt.Errorf("couldn't give the hub's login %q a new password: %w", r.User, err)
			} else {
				b.mu.Lock()
				for j := range b.set.Relays {
					if b.set.Relays[j].Addr == r.Addr && b.set.Relays[j].API != nil {
						b.set.Relays[j].Pass = np
						b.set.Relays[j].API.Rotated = true
					}
				}
				saveSettings(b.Dir, b.set)
				b.mu.Unlock()
				restart = true
			}
		}
		cancel()
		b.mu.Lock()
		if err != nil {
			b.apiErr[r.Addr] = err.Error()
		} else {
			b.apiErr[r.Addr] = ""
		}
		b.mu.Unlock()
	}
	if restart {
		b.restartRelays()
	}
	b.reconcile()
}

func (b *HubBus) restartRelays() {
	b.mu.Lock()
	for _, c := range b.relays {
		c.Close()
	}
	b.relays = nil
	b.mu.Unlock()
	b.startRelays()
}

// Reconcile deletes the relay logins of phones that left the home (removed
// people, ended sessions). Runs in the background.
func (b *HubBus) Reconcile() {
	go func() {
		b.apiMu.Lock()
		defer b.apiMu.Unlock()
		b.reconcile()
	}()
}

func (b *HubBus) reconcile() {
	if b.People == nil {
		return
	}
	live := map[string]bool{}
	for _, p := range b.People.List() {
		for _, ph := range p.Phones {
			live[ph.ID] = true
		}
	}
	type drop struct {
		host string
		api  RelayAPI
		l    Relay
	}
	var ds []drop
	b.mu.Lock()
	for h, ls := range b.set.PhoneLogins {
		if live[h] {
			continue
		}
		for _, l := range ls {
			for _, r := range b.set.Relays {
				if r.Addr == l.Addr && r.API != nil {
					ds = append(ds, drop{h, *r.API, l})
				}
			}
		}
		if len(ls) == 0 {
			delete(b.set.PhoneLogins, h)
		}
	}
	b.mu.Unlock()
	for _, d := range ds {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		err := d.api.DropLogin(ctx, d.l.User)
		cancel()
		if err != nil {
			continue // try again next time
		}
		b.mu.Lock()
		ls := b.set.PhoneLogins[d.host][:0:0]
		for _, l := range b.set.PhoneLogins[d.host] {
			if l.Addr != d.l.Addr {
				ls = append(ls, l)
			}
		}
		if len(ls) == 0 {
			delete(b.set.PhoneLogins, d.host)
			delete(b.set.HostKeys, d.host) // the phone's sealed traffic key goes too
		} else {
			b.set.PhoneLogins[d.host] = ls
		}
		delete(b.ensured, d.host+"|"+d.l.Addr)
		saveSettings(b.Dir, b.set)
		b.mu.Unlock()
	}
	// logins on relays without an API (shouldn't exist) are just forgotten
	b.mu.Lock()
	for h, ls := range b.set.PhoneLogins {
		if live[h] {
			continue
		}
		keep := ls[:0:0]
		for _, l := range ls {
			for _, r := range b.set.Relays {
				if r.Addr == l.Addr && r.API != nil {
					keep = append(keep, l)
				}
			}
		}
		if len(keep) == 0 {
			delete(b.set.PhoneLogins, h)
		}
	}
	b.mu.Unlock()
}
