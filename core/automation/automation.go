// Package automation runs the home's rules: schedules ("turn the heater on at
// 06:30 on weekdays") and max on-time ("never leave the iron on for more than
// 30 minutes"). Max on-time is also written into the device's own countdown
// when it has one, so it holds even if the hub goes down.
package automation

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/jose00735/koriot/core/model"
	"github.com/jose00735/koriot/core/store"
)

// Env is what the runner needs from the hub.
type Env interface {
	Rules() []store.Rule
	Device(id string) (model.Device, bool)
	Command(ctx context.Context, cmd model.Command) error
	Alert(a model.Alert)
	Logf(format string, a ...any)
}

// Runner evaluates rules.
type Runner struct {
	env   Env
	mu    sync.Mutex
	fired map[string]string // rule id -> "2006-01-02 15:04" last fired
}

// New creates a runner.
func New(env Env) *Runner { return &Runner{env: env, fired: map[string]string{}} }

// Tick evaluates schedules and max on-time; call it every 15-30 s.
func (r *Runner) Tick(ctx context.Context, now time.Time) {
	for _, rule := range r.env.Rules() {
		if !rule.Enabled {
			continue
		}
		switch rule.Kind {
		case "schedule":
			r.schedule(ctx, rule, now)
		case "max_on":
			r.maxOn(ctx, rule, now)
		}
	}
}

func (r *Runner) schedule(ctx context.Context, rule store.Rule, now time.Time) {
	if now.Format("15:04") != rule.At {
		return
	}
	if len(rule.Days) > 0 {
		ok := false
		for _, d := range rule.Days {
			if d == int(now.Weekday()) {
				ok = true
			}
		}
		if !ok {
			return
		}
	}
	key := now.Format("2006-01-02 15:04")
	r.mu.Lock()
	if r.fired[rule.ID] == key {
		r.mu.Unlock()
		return
	}
	r.fired[rule.ID] = key
	r.mu.Unlock()
	cmd := model.Command{DeviceID: rule.DeviceID, Capability: model.CapSwitch, Source: "automation"}
	switch rule.Action {
	case "toggle":
		cmd.Action = "toggle"
	case "off":
		cmd.Action, cmd.Params = "set", map[string]any{"on": false}
	default:
		cmd.Action, cmd.Params = "set", map[string]any{"on": true}
	}
	if err := r.env.Command(ctx, cmd); err != nil {
		r.env.Alert(model.Alert{ID: "rule-" + rule.ID, Severity: "warning", Title: rule.Name + " could not run", Detail: err.Error(), DeviceID: rule.DeviceID})
		return
	}
	r.env.Logf("rule %q: %s %s", rule.Name, rule.DeviceID, rule.Action)
}

func (r *Runner) maxOn(ctx context.Context, rule store.Rule, now time.Time) {
	d, ok := r.env.Device(rule.DeviceID)
	if !ok || !d.State.Bool(model.CapSwitch, "on") || d.OnSince == nil {
		return
	}
	limit := time.Duration(rule.Minutes) * time.Minute
	if now.Sub(*d.OnSince) < limit {
		return
	}
	err := r.env.Command(ctx, model.Command{DeviceID: d.ID, Capability: model.CapSwitch, Action: "set",
		Params: map[string]any{"on": false}, Source: "automation"})
	detail := fmt.Sprintf("%s was on for more than %d minutes and was turned off.", d.Name, rule.Minutes)
	sev := "info"
	if err != nil {
		detail = fmt.Sprintf("%s has been on for more than %d minutes and could not be turned off: %v", d.Name, rule.Minutes, err)
		sev = "critical"
	}
	r.env.Alert(model.Alert{ID: "maxon-" + rule.ID, Severity: sev, Title: "Max on-time reached", Detail: detail, DeviceID: d.ID})
}

// TurnedOn is called when a device switches on: devices with their own
// countdown get the max on-time written into it.
func (r *Runner) TurnedOn(ctx context.Context, d model.Device) {
	if !d.Has(model.CapCountdown) {
		return
	}
	for _, rule := range r.env.Rules() {
		if rule.Enabled && rule.Kind == "max_on" && rule.DeviceID == d.ID {
			secs := rule.Minutes * 60
			if cur, ok := d.State.Float(model.CapCountdown, "seconds"); ok && cur > 0 && int(cur) <= secs {
				return // a shorter countdown is already running
			}
			if err := r.env.Command(ctx, model.Command{DeviceID: d.ID, Capability: model.CapCountdown, Action: "set",
				Params: map[string]any{"seconds": secs}, Source: "automation"}); err != nil {
				r.env.Logf("could not set the device's own countdown on %s: %v", d.Name, err)
			}
			return
		}
	}
}
