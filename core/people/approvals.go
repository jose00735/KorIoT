package people

import (
	"context"
	"errors"
	"github.com/jose00735/koriot/core/verbose"
	"time"

	"github.com/jose00735/koriot/core/model"
)

// Orders that wait for the owner: a person whose permission says relay
// "ask" may have the hub (or another phone near the device) carry out an
// order only once the owner allows that one order.

// ApprovalWait is how long an order waits for the owner.
const ApprovalWait = 2 * time.Minute

// Approval is one order waiting for (or answered by) the owner.
type Approval struct {
	ID         string         `json:"id"`
	User       string         `json:"user"`
	Name       string         `json:"name"`  // the person
	Phone      string         `json:"phone"` // their phone's name
	Device     string         `json:"device"`
	DeviceName string         `json:"device_name"`
	Capability string         `json:"capability"`
	Action     string         `json:"action"`
	Params     map[string]any `json:"params,omitempty"`
	Route      string         `json:"route"`
	Asked      int64          `json:"asked"`
	Expires    int64          `json:"expires"`
	Status     string         `json:"status"` // waiting, allowed, denied, expired
	Result     string         `json:"result,omitempty"`
}

// Pending is what Command returns while the order waits for the owner.
type Pending struct{ Approval Approval }

func (p *Pending) Error() string { return "waiting for the owner to allow it" }

type pending struct {
	a    Approval
	run  func(context.Context) error
	done func(error, int) error
}

func (g *Guard) ask(w Who, d model.Device, cmd model.Command, route string, run func(context.Context) error, done func(error, int) error) error {
	now := time.Now()
	a := Approval{ID: "ap-" + rnd(6), User: w.Person.ID, Name: w.Person.Name, Device: d.ID, DeviceName: d.Name,
		Capability: cmd.Capability, Action: cmd.Action, Params: cmd.Params, Route: route,
		Asked: now.Unix(), Expires: now.Add(ApprovalWait).Unix(), Status: "waiting"}
	if w.Phone != nil {
		a.Phone = w.Phone.Name
	}
	g.mu.Lock()
	if g.pend == nil {
		g.pend = map[string]*pending{}
	}
	g.pend[a.ID] = &pending{a: a, run: run, done: done}
	g.mu.Unlock()
	verbose.Warnf(verbose.Process, "request %s: %s asks for %s %s.%s %v by %s: waiting for the owner (sent to every open screen)", a.ID, a.Name, a.DeviceName, a.Capability, a.Action, a.Params, route)
	g.H.Emit(model.Event{Type: model.EvApproval, Time: now, Data: a})
	time.AfterFunc(ApprovalWait, func() { g.finish(a.ID, "expired", errors.New("the owner didn't answer in time")) })
	return &Pending{Approval: a}
}

// Approvals lists the orders waiting for the owner, oldest first.
func (g *Guard) Approvals() []Approval {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := []Approval{}
	for _, p := range g.pend {
		out = append(out, p.a)
	}
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j].Asked < out[j-1].Asked; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

// Decide is the owner's answer: allow carries the order out now.
func (g *Guard) Decide(id string, allow bool) (Approval, error) {
	if !allow {
		return g.finish(id, "denied", errors.New("the owner didn't allow it"))
	}
	return g.finish(id, "allowed", nil)
}

func (g *Guard) finish(id, status string, why error) (Approval, error) {
	g.mu.Lock()
	p := g.pend[id]
	delete(g.pend, id)
	g.mu.Unlock()
	if p == nil {
		verbose.Warnf(verbose.Process, "request %s: answered %s, but it was already answered or expired", id, status)
		return Approval{}, errors.New("that request was already answered or has expired")
	}
	a := p.a
	a.Status = status
	if status == "allowed" {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		err := p.run(ctx)
		cancel()
		if err != nil {
			a.Result = err.Error()
		}
	} else {
		p.done(why, 0)
		a.Result = why.Error()
	}
	verbose.Logf(verbose.Process, "request %s (%s, %s): %s %s", a.ID, a.Name, a.DeviceName, a.Status, a.Result)
	g.H.Emit(model.Event{Type: model.EvApproval, DeviceID: a.Device, Time: time.Now(), Data: a})
	return a, nil
}
