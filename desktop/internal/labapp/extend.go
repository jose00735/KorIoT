package labapp

import "context"

// NewStage builds a stage for another part of the app (the Home section's
// Raspberry Pi deployment) so it gets the same guided sheets, terminal
// output, progress and cancel as the Lab's recipe.
func NewStage(id, title, summary, group string, optional bool, run func(c *Ctx) error, check func(e *Engine) bool) *Stage {
	return &Stage{ID: id, Title: title, Summary: summary, Group: group, Optional: optional, run: run, check: check}
}

// AddStages appends stages after the Lab's recipe. Call it before the UI connects.
func (e *Engine) AddStages(stages ...*Stage) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, s := range stages {
		e.stages = append(e.stages, s)
		st := e.state.Stages[s.ID]
		st.Stage = *s
		if st.Status == "" || st.Status == StRunning || st.Status == StWaiting {
			st.Status = StPending
		}
		if s.check != nil && s.check(e) {
			st.Status = StDone
		} else if st.Status == StDone && s.check != nil {
			st.Status = StPending
		}
		cp := st
		e.runState[s.ID] = &cp
	}
}

// Recheck re-evaluates a stage's done check (after something outside the
// recipe changed what it checks).
func (e *Engine) Recheck(id string) {
	e.mu.Lock()
	var s *Stage
	for _, x := range e.stages {
		if x.ID == id {
			s = x
		}
	}
	e.mu.Unlock()
	if s == nil || s.check == nil {
		return
	}
	done := s.check(e)
	e.setStage(id, func(st *StageState) {
		if done && st.Status != StRunning && st.Status != StWaiting {
			st.Status = StDone
		} else if !done && st.Status == StDone {
			st.Status = StPending
		}
	})
}

// Context is the stage's context (cancelled by the Cancel button).
func (c *Ctx) Context() context.Context { return c.ctx }

// Emit sends an event of type t to the UI.
func (e *Engine) Emit(t string, data any) { e.bus.Publish(Event{T: t, Data: data}) }
