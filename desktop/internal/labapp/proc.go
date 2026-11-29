package labapp

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// Env is the environment every lab command runs with: the lab's own tools
// first on PATH, nothing installed system-wide.
func (e *Engine) Env() []string {
	p := e.paths
	path := []string{
		filepath.Join(p.SDK, "platform-tools"),
		filepath.Join(p.SDK, "emulator"),
		filepath.Join(p.SDK, "cmdline-tools", "latest", "bin"),
		filepath.Join(p.JRE(), "bin"),
		filepath.Dir(p.VenvPython()),
		filepath.Dir(p.UV()),
	}
	sep := string(os.PathListSeparator)
	env := []string{}
	for _, kv := range os.Environ() {
		k := strings.ToUpper(strings.SplitN(kv, "=", 2)[0])
		if k == "PATH" || k == "JAVA_HOME" || k == "ANDROID_HOME" || k == "ANDROID_SDK_ROOT" ||
			k == "ANDROID_AVD_HOME" || k == "VIRTUAL_ENV" || k == "PYTHONUNBUFFERED" || k == "PYTHONIOENCODING" {
			continue
		}
		env = append(env, kv)
	}
	return append(env,
		"PATH="+strings.Join(path, sep)+sep+os.Getenv("PATH"),
		"JAVA_HOME="+p.JRE(),
		"ANDROID_HOME="+p.SDK,
		"ANDROID_SDK_ROOT="+p.SDK,
		"ANDROID_AVD_HOME="+p.AVDHome,
		"VIRTUAL_ENV="+p.Venv,
		"UV_PYTHON_INSTALL_DIR="+p.Python,
		"UV_CACHE_DIR="+filepath.Join(p.Cache, "uv"),
		"PYTHONUNBUFFERED=1",
		"PYTHONIOENCODING=utf-8",
	)
}

func command(ctx context.Context, name string, args ...string) *exec.Cmd {
	low := strings.ToLower(name)
	if runtime.GOOS == "windows" && (strings.HasSuffix(low, ".bat") || strings.HasSuffix(low, ".cmd")) {
		return exec.CommandContext(ctx, "cmd.exe", append([]string{"/d", "/c", name}, args...)...)
	}
	return exec.CommandContext(ctx, name, args...)
}

func quoteArgs(name string, args []string) string {
	parts := []string{filepath.Base(name)}
	for _, a := range args {
		if strings.ContainsAny(a, " \t\"") {
			a = `"` + a + `"`
		}
		parts = append(parts, a)
	}
	return strings.Join(parts, " ")
}

// lineWriter turns a byte stream into log lines and watches for interactive prompts.
type lineWriter struct {
	mu      sync.Mutex
	buf     bytes.Buffer
	emit    func(line string)
	partial func(text string) bool // sees the unterminated tail (prompt detection); true consumes it
}

func (w *lineWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.buf.Write(p)
	for {
		data := w.buf.Bytes()
		i := bytes.IndexAny(data, "\r\n")
		if i < 0 {
			break
		}
		line := string(data[:i])
		w.buf.Next(i + 1)
		if strings.TrimSpace(line) != "" {
			w.emit(line)
		}
	}
	if w.partial != nil && w.buf.Len() > 0 && w.partial(w.buf.String()) {
		w.buf.Reset()
	}
	return len(p), nil
}

func (w *lineWriter) Flush() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if s := strings.TrimSpace(w.buf.String()); s != "" {
		w.emit(s)
	}
	w.buf.Reset()
}

// RunOpts tunes Ctx.Exec.
type RunOpts struct {
	Dir     string
	Stdin   io.Reader
	Quiet   bool // do not stream output to the log (still returned)
	Timeout time.Duration
	Env     []string // extra KEY=VALUE
}

// Exec runs a command to completion, streaming its output into the stage log.
func (c *Ctx) Exec(opts RunOpts, name string, args ...string) (string, error) {
	ctx := c.ctx
	if opts.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, opts.Timeout)
		defer cancel()
	}
	cmd := command(ctx, name, args...)
	cmd.Env = append(c.e.Env(), opts.Env...)
	cmd.Dir = opts.Dir
	cmd.Stdin = opts.Stdin
	hideWindow(cmd)
	var out bytes.Buffer
	var outMu sync.Mutex
	emit := func(level string) func(string) {
		return func(line string) {
			outMu.Lock()
			out.WriteString(line + "\n")
			outMu.Unlock()
			if !opts.Quiet {
				c.log(level, line)
			}
		}
	}
	so := &lineWriter{emit: emit("out")}
	se := &lineWriter{emit: emit("out")}
	cmd.Stdout, cmd.Stderr = so, se
	c.log("cmd", "> "+quoteArgs(name, args))
	err := cmd.Run()
	so.Flush()
	se.Flush()
	outMu.Lock()
	text := out.String()
	outMu.Unlock()
	if ctx.Err() == context.DeadlineExceeded {
		return text, fmt.Errorf("%s timed out", filepath.Base(name))
	}
	if err != nil {
		return text, fmt.Errorf("%s failed: %w", filepath.Base(name), err)
	}
	return text, nil
}

// Proc is a long-running child (emulator, mitmdump, frida, bridge).
type Proc struct {
	Name    string    `json:"name"`
	Stage   string    `json:"stage"`
	Started time.Time `json:"started"`
	Running bool      `json:"running"`
	Exit    string    `json:"exit,omitempty"`
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	cancel  context.CancelFunc
	done    chan struct{}
}

// StartProc starts a background process whose output goes to the log under stage.
func (e *Engine) StartProc(name, stage string, extraEnv []string, prog string, args ...string) (*Proc, error) {
	e.StopProc(name)
	ctx, cancel := context.WithCancel(context.Background())
	cmd := command(ctx, prog, args...)
	cmd.Env = append(e.Env(), extraEnv...)
	cmd.Dir = e.paths.Root
	hideWindow(cmd)
	emit := func(line string) { e.Log(stage, "out", "["+name+"] "+line) }
	cmd.Stdout = &lineWriter{emit: emit}
	cmd.Stderr = &lineWriter{emit: emit}
	stdin, _ := cmd.StdinPipe()
	e.Log(stage, "cmd", "> "+quoteArgs(prog, args)+"   (background: "+name+")")
	if err := cmd.Start(); err != nil {
		cancel()
		return nil, fmt.Errorf("start %s: %w", name, err)
	}
	p := &Proc{Name: name, Stage: stage, Started: time.Now(), Running: true, cmd: cmd, stdin: stdin,
		cancel: cancel, done: make(chan struct{})}
	e.mu.Lock()
	e.procs[name] = p
	e.mu.Unlock()
	go func() {
		err := cmd.Wait()
		e.mu.Lock()
		p.Running = false
		if err != nil {
			p.Exit = err.Error()
		} else {
			p.Exit = "exited"
		}
		e.mu.Unlock()
		close(p.done)
		e.Log(stage, "info", fmt.Sprintf("[%s] stopped (%s)", name, p.Exit))
		e.publishProcs()
	}()
	e.publishProcs()
	return p, nil
}

// StopProc stops a background process (gracefully first, then kills it).
func (e *Engine) StopProc(name string) {
	e.mu.Lock()
	p := e.procs[name]
	e.mu.Unlock()
	if p == nil || !p.Running {
		return
	}
	interrupt(p.cmd)
	select {
	case <-p.done:
	case <-time.After(4 * time.Second):
		p.cancel()
		<-p.done
	}
}

func (e *Engine) procRunning(name string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	p := e.procs[name]
	return p != nil && p.Running
}

func (e *Engine) publishProcs() {
	e.mu.Lock()
	list := map[string]Proc{}
	for k, p := range e.procs {
		list[k] = Proc{Name: p.Name, Stage: p.Stage, Started: p.Started, Running: p.Running, Exit: p.Exit}
	}
	e.mu.Unlock()
	e.bus.Publish(Event{T: "procs", Data: list})
}
