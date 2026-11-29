// Package labapp is the KorIoT lab as an app: a recipe of stages that
// downloads and configures everything needed to run vendor apps in an
// emulator, intercept them, and turn the capture into a report.
package labapp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	labfs "github.com/jose00735/koriot/lab"
)

// Stage statuses.
const (
	StPending = "pending"
	StRunning = "running"
	StDone    = "done"
	StFailed  = "failed"
	StWaiting = "waiting" // blocked on a user answer
	StSkipped = "skipped"
)

// Stage is one step of the recipe shown on the bottom track.
type Stage struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Summary  string `json:"summary"`
	Group    string `json:"group"` // setup, device, capture
	Optional bool   `json:"optional"`
	run      func(c *Ctx) error
	check    func(e *Engine) bool
}

// StageState is what the UI sees for a stage.
type StageState struct {
	Stage
	Status   string  `json:"status"`
	Progress float64 `json:"progress"`
	Label    string  `json:"label"`
	Error    string  `json:"error,omitempty"`
	Finished string  `json:"finished,omitempty"`
}

// Settings the user chooses in the UI. Persisted in state.json.
type Settings struct {
	Package     string `json:"package"`      // vendor app package, e.g. com.smart.vta
	PhoneSerial string `json:"phone_serial"` // real phone used to pull APKs
	Bluetooth   bool   `json:"bluetooth"`    // wire emulator Bluetooth to the Bumble bridge
	USB         string `json:"usb"`          // Bumble USB moniker
	ProxyMode   string `json:"proxy_mode"`   // wireguard | regular
	RAMMB       int    `json:"ram_mb"`
}

type persisted struct {
	Stages   map[string]StageState `json:"stages"`
	Settings Settings              `json:"settings"`
	Flags    map[string]string     `json:"flags"`
}

// Prompt is a question the recipe needs answered (license, choice).
type Prompt struct {
	ID      string   `json:"id"`
	Stage   string   `json:"stage"`
	Title   string   `json:"title"`
	Body    string   `json:"body"`
	Options []string `json:"options"`
	Kind    string   `json:"kind,omitempty"` // license, choice, info
	answer  chan string
}

// Engine runs the recipe.
type Engine struct {
	paths  Paths
	bus    *Bus
	stages []*Stage

	mu       sync.Mutex
	state    persisted
	runState map[string]*StageState
	running  string
	cancel   context.CancelFunc
	prompts  map[string]*Prompt
	procs    map[string]*Proc
	vm       VMState
	capture  *Capture
	promptN  int
}

func NewEngine(p Paths) (*Engine, error) {
	if err := p.Ensure(); err != nil {
		return nil, err
	}
	e := &Engine{paths: p, bus: NewBus(), prompts: map[string]*Prompt{}, procs: map[string]*Proc{},
		runState: map[string]*StageState{}}
	e.stages = e.recipe()
	e.load()
	if err := e.extractScripts(); err != nil {
		return nil, err
	}
	for _, s := range e.stages {
		st := e.state.Stages[s.ID]
		st.Stage = *s
		if st.Status == "" || st.Status == StRunning || st.Status == StWaiting {
			st.Status = StPending
		}
		if s.check != nil && s.check(e) {
			st.Status = StDone
		} else if st.Status == StDone && s.check != nil {
			st.Status = StPending // something was deleted since
		}
		cp := st
		e.runState[s.ID] = &cp
	}
	go e.watchVM()
	return e, nil
}

func (e *Engine) Bus() *Bus    { return e.bus }
func (e *Engine) Paths() Paths { return e.paths }

func (e *Engine) load() {
	e.state = persisted{Stages: map[string]StageState{}, Flags: map[string]string{},
		Settings: Settings{USB: "usb:0", ProxyMode: "wireguard", RAMMB: 4096}}
	data, err := os.ReadFile(e.paths.State)
	if err != nil {
		return
	}
	_ = json.Unmarshal(data, &e.state)
	if e.state.Stages == nil {
		e.state.Stages = map[string]StageState{}
	}
	if e.state.Flags == nil {
		e.state.Flags = map[string]string{}
	}
	if e.state.Settings.USB == "" {
		e.state.Settings.USB = "usb:0"
	}
	if e.state.Settings.ProxyMode == "" {
		e.state.Settings.ProxyMode = "wireguard"
	}
	if e.state.Settings.RAMMB == 0 {
		e.state.Settings.RAMMB = 4096
	}
}

// save must be called with e.mu held.
func (e *Engine) save() {
	for id, st := range e.runState {
		e.state.Stages[id] = *st
	}
	data, _ := json.MarshalIndent(e.state, "", "  ")
	tmp := e.paths.State + ".tmp"
	if os.WriteFile(tmp, data, 0o644) == nil {
		_ = os.Rename(tmp, e.paths.State)
	}
}

func (e *Engine) flag(k string) string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.state.Flags[k]
}

func (e *Engine) setFlag(k, v string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if v == "" {
		delete(e.state.Flags, k)
	} else {
		e.state.Flags[k] = v
	}
	e.save()
}

func (e *Engine) Settings() Settings {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.state.Settings
}

func (e *Engine) UpdateSettings(s Settings) {
	e.mu.Lock()
	if s.USB == "" {
		s.USB = "usb:0"
	}
	if s.ProxyMode != "regular" {
		s.ProxyMode = "wireguard"
	}
	if s.RAMMB < 2048 {
		s.RAMMB = 4096
	}
	e.state.Settings = s
	e.save()
	e.mu.Unlock()
	e.bus.Publish(Event{T: "settings", Data: s})
}

// extractScripts writes the embedded lab tools to Paths.Scripts.
func (e *Engine) extractScripts() error {
	return fs.WalkDir(labfs.Files, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := labfs.Files.ReadFile(path)
		if err != nil {
			return err
		}
		dst := filepath.Join(e.paths.Scripts, filepath.FromSlash(path))
		if old, err := os.ReadFile(dst); err == nil && string(old) == string(data) {
			return nil
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		return os.WriteFile(dst, data, 0o644)
	})
}

func (e *Engine) script(rel string) string {
	return filepath.Join(e.paths.Scripts, filepath.FromSlash(rel))
}

// Log publishes a log line for a stage (or "vm", "shell", "capture").
func (e *Engine) Log(stage, level, msg string) {
	e.bus.Publish(Event{T: "log", Stage: stage, Level: level, Msg: msg})
}

// Snapshot is the full UI state.
type Snapshot struct {
	Stages   []StageState      `json:"stages"`
	Running  string            `json:"running"`
	Settings Settings          `json:"settings"`
	Prompts  []*Prompt         `json:"prompts"`
	Procs    map[string]Proc   `json:"procs"`
	VM       VMState           `json:"vm"`
	Capture  *CaptureState     `json:"capture"`
	Paths    Paths             `json:"paths"`
	Flags    map[string]string `json:"flags"`
	OS       string            `json:"os"`
	Logs     []Event           `json:"logs"`
	Apps     []App             `json:"apps"`
}

func (e *Engine) Snapshot() Snapshot {
	e.mu.Lock()
	s := Snapshot{Running: e.running, Settings: e.state.Settings, Procs: map[string]Proc{}, VM: e.vm,
		Paths: e.paths, OS: runtime.GOOS, Flags: map[string]string{}, Prompts: []*Prompt{}, Apps: KnownApps}
	for k, v := range e.state.Flags {
		s.Flags[k] = v
	}
	for _, st := range e.stages {
		s.Stages = append(s.Stages, *e.runState[st.ID])
	}
	for _, p := range e.prompts {
		s.Prompts = append(s.Prompts, p)
	}
	for k, p := range e.procs {
		s.Procs[k] = Proc{Name: p.Name, Stage: p.Stage, Started: p.Started, Running: p.Running, Exit: p.Exit}
	}
	c := e.capture
	e.mu.Unlock()
	if c != nil {
		cs := c.State()
		s.Capture = &cs
	}
	s.Logs = e.bus.Logs()
	return s
}

func (e *Engine) setStage(id string, fn func(st *StageState)) {
	e.mu.Lock()
	st := e.runState[id]
	if st == nil {
		e.mu.Unlock()
		return
	}
	fn(st)
	cp := *st
	e.save()
	e.mu.Unlock()
	e.bus.Publish(Event{T: "stage", Stage: id, Status: cp.Status, Progress: cp.Progress, Label: cp.Label, Data: cp})
}

func (e *Engine) stage(id string) *Stage {
	for _, s := range e.stages {
		if s.ID == id {
			return s
		}
	}
	return nil
}

var ErrBusy = errors.New("another stage is running")

// RunStages runs the given stages in order, in the background. It stops at
// the first failure. Stages already done are re-run only when force is set.
func (e *Engine) RunStages(ids []string, force bool) error {
	e.mu.Lock()
	if e.running != "" {
		e.mu.Unlock()
		return ErrBusy
	}
	ctx, cancel := context.WithCancel(context.Background())
	e.cancel = cancel
	e.running = "…"
	e.mu.Unlock()
	go func() {
		defer func() {
			e.mu.Lock()
			e.running = ""
			e.cancel = nil
			e.mu.Unlock()
			cancel()
			e.bus.Publish(Event{T: "idle"})
		}()
		for _, id := range ids {
			s := e.stage(id)
			if s == nil {
				continue
			}
			e.mu.Lock()
			status := e.runState[id].Status
			e.mu.Unlock()
			if status == StDone && !force {
				e.Log(id, "info", s.Title+": already done, skipping")
				continue
			}
			if err := e.runOne(ctx, s); err != nil {
				return
			}
		}
	}()
	return nil
}

func (e *Engine) runOne(ctx context.Context, s *Stage) (err error) {
	e.mu.Lock()
	e.running = s.ID
	e.mu.Unlock()
	e.setStage(s.ID, func(st *StageState) { st.Status, st.Progress, st.Label, st.Error = StRunning, 0, "", "" })
	e.Log(s.ID, "info", "━━ "+s.Title+" ━━")
	c := &Ctx{e: e, stage: s.ID, ctx: ctx}
	start := time.Now()
	func() {
		defer func() {
			if r := recover(); r != nil {
				err = fmt.Errorf("internal error: %v", r)
			}
		}()
		err = s.run(c)
	}()
	if err != nil {
		if ctx.Err() != nil {
			err = errors.New("cancelled")
		}
		e.Log(s.ID, "err", "✗ "+s.Title+": "+err.Error())
		e.setStage(s.ID, func(st *StageState) { st.Status, st.Error, st.Label = StFailed, err.Error(), "" })
		return err
	}
	e.Log(s.ID, "ok", fmt.Sprintf("✓ %s (%s)", s.Title, time.Since(start).Round(time.Second)))
	e.setStage(s.ID, func(st *StageState) {
		st.Status, st.Progress, st.Label = StDone, 1, ""
		st.Finished = time.Now().Format(time.RFC3339)
	})
	return nil
}

// Cancel stops the running stage.
func (e *Engine) Cancel() {
	e.StopPhonePull()
	e.mu.Lock()
	cancel := e.cancel
	prompts := e.prompts
	e.mu.Unlock()
	for _, p := range prompts {
		e.Answer(p.ID, "")
	}
	if cancel != nil {
		cancel()
	}
}

// Answer resolves a pending prompt.
func (e *Engine) Answer(id, choice string) bool {
	e.mu.Lock()
	p := e.prompts[id]
	delete(e.prompts, id)
	e.mu.Unlock()
	if p == nil {
		return false
	}
	p.answer <- choice
	e.bus.Publish(Event{T: "prompt_done", Data: map[string]string{"id": id}})
	return true
}

// Shutdown stops background processes when the window closes.
func (e *Engine) Shutdown() {
	e.Cancel()
	e.mu.Lock()
	names := []string{}
	for n := range e.procs {
		names = append(names, n)
	}
	e.mu.Unlock()
	for _, n := range names {
		if n == "emulator" {
			continue // leave the VM running; the user powers it off explicitly
		}
		e.StopProc(n)
	}
}

// Ctx is what a stage's run function gets.
type Ctx struct {
	e     *Engine
	stage string
	ctx   context.Context
}

func (c *Ctx) log(level, msg string)   { c.e.Log(c.stage, level, msg) }
func (c *Ctx) Info(f string, a ...any) { c.log("info", fmt.Sprintf(f, a...)) }
func (c *Ctx) Warn(f string, a ...any) { c.log("warn", fmt.Sprintf(f, a...)) }
func (c *Ctx) OK(f string, a ...any)   { c.log("ok", fmt.Sprintf(f, a...)) }

// Progress updates the stage's progress bar (0..1) and label.
func (c *Ctx) Progress(p float64, label string) {
	c.e.setStage(c.stage, func(st *StageState) { st.Progress, st.Label = p, label })
}

func (c *Ctx) Err() error { return c.ctx.Err() }

func (c *Ctx) Sleep(d time.Duration) error {
	select {
	case <-time.After(d):
		return nil
	case <-c.ctx.Done():
		return c.ctx.Err()
	}
}

// Ask shows a prompt and blocks until the user answers ("" = dismissed/cancelled).
func (c *Ctx) Ask(kind, title, body string, options ...string) (string, error) {
	c.e.mu.Lock()
	c.e.promptN++
	p := &Prompt{ID: fmt.Sprintf("p%d", c.e.promptN), Stage: c.stage, Title: title, Body: body,
		Options: options, Kind: kind, answer: make(chan string, 1)}
	c.e.prompts[p.ID] = p
	c.e.mu.Unlock()
	c.e.setStage(c.stage, func(st *StageState) { st.Status = StWaiting })
	c.e.bus.Publish(Event{T: "prompt", Data: p})
	c.log("warn", "waiting for you: "+title)
	select {
	case a := <-p.answer:
		c.e.setStage(c.stage, func(st *StageState) { st.Status = StRunning })
		if a == "" {
			return "", errors.New("no answer")
		}
		c.log("info", "you chose: "+a)
		return a, nil
	case <-c.ctx.Done():
		c.e.Answer(p.ID, "")
		return "", c.ctx.Err()
	}
}

func lines(s string) []string {
	var out []string
	for _, l := range strings.Split(strings.ReplaceAll(s, "\r", ""), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}
