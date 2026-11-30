package homeapp

import (
	"fmt"

	"github.com/jose00735/koriot/core/model"
	"github.com/jose00735/koriot/core/people"
)

// WatchApprovals calls fn for each order waiting for the owner on this
// computer's hub (relay mode "ask"), so the desktop can notify even when the
// window is minimized. Each one is also written to the log.
func (m *Manager) WatchApprovals(fn func(people.Approval)) {
	go func() {
		ch, cancel := m.Local.Subscribe()
		defer cancel()
		for {
			select {
			case <-m.stop:
				return
			case e, ok := <-ch:
				if !ok {
					return
				}
				if e.Type != model.EvApproval {
					continue
				}
				a, ok := e.Data.(people.Approval)
				if !ok {
					continue
				}
				switch a.Status {
				case "waiting":
					m.log("warn", fmt.Sprintf("%s asks to %s: allow or deny it on the hub", a.Name, ApprovalText(a)))
					if fn != nil {
						fn(a)
					}
				default:
					m.log("info", fmt.Sprintf("%s's request for %s: %s", a.Name, a.DeviceName, a.Status))
				}
			}
		}
	}()
}

// ApprovalText says what the order does: "turn on AC".
func ApprovalText(a people.Approval) string {
	if a.Capability == "switch" && a.Action == "set" {
		if on, _ := a.Params["on"].(bool); on {
			return "turn on " + a.DeviceName
		}
		return "turn off " + a.DeviceName
	}
	if a.Capability == "switch" && a.Action == "toggle" {
		return "switch " + a.DeviceName + " on or off"
	}
	return fmt.Sprintf("%s.%s on %s", a.Capability, a.Action, a.DeviceName)
}
