package labapp

import (
	"context"
	"crypto/ecdh"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

// TagRec is one line of tags.jsonl (same format as lab/tools/tagger.py).
type TagRec struct {
	Type   string  `json:"type"` // tag, stop, mark
	TS     float64 `json:"ts"`
	Device string  `json:"device,omitempty"`
	Action string  `json:"action,omitempty"`
	Kind   string  `json:"kind,omitempty"`
	Note   string  `json:"note,omitempty"`
}

// Capture is a running capture session.
type Capture struct {
	e          *Engine
	mu         sync.Mutex
	Name       string
	Dir        string
	Package    string
	Started    time.Time
	Frida      bool
	Source     string // emulator, phone, both
	Phone      string // phone adb serial (phone/both)
	offsets    []float64
	pulling    bool
	phoneLog   string
	pullCancel context.CancelFunc
	history    []TagRec
	current    *TagRec
	active     bool
}

// CaptureState is what the UI shows.
type CaptureState struct {
	Name     string         `json:"name"`
	Dir      string         `json:"dir"`
	Package  string         `json:"package"`
	Started  string         `json:"started"`
	Active   bool           `json:"active"`
	Frida    bool           `json:"frida"`
	Source   string         `json:"source"`
	Phone    string         `json:"phone,omitempty"`
	Pulling  bool           `json:"pulling"`
	PhoneLog string         `json:"phone_log,omitempty"`
	Current  *TagRec        `json:"current"`
	History  []TagRec       `json:"history"`
	Counts   map[string]int `json:"counts"`
}

func (c *Capture) State() CaptureState {
	c.mu.Lock()
	defer c.mu.Unlock()
	h := make([]TagRec, len(c.history))
	copy(h, c.history)
	return CaptureState{Name: c.Name, Dir: c.Dir, Package: c.Package, Started: c.Started.Format(time.RFC3339),
		Active: c.active, Frida: c.Frida, Source: c.Source, Phone: c.Phone, Pulling: c.pulling, PhoneLog: c.phoneLog,
		Current: c.current, History: h, Counts: c.counts()}
}

// counts reports how many records each stream has written so far.
func (c *Capture) counts() map[string]int {
	out := map[string]int{}
	for _, n := range []string{"flows", "frida", "ble"} {
		data, err := os.ReadFile(filepath.Join(c.Dir, n+".jsonl"))
		if err == nil {
			out[n] = strings.Count(string(data), "\n")
		}
	}
	return out
}

func (c *Capture) write(rec TagRec) error {
	f, err := os.OpenFile(filepath.Join(c.Dir, "tags.jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	data, _ := json.Marshal(rec)
	_, err = f.Write(append(data, '\n'))
	c.history = append(c.history, rec)
	return err
}

func nowTS() float64 { return float64(time.Now().UnixNano()) / 1e9 }

var safeName = regexp.MustCompile(`[^a-zA-Z0-9._-]+`)

// StartCapture begins recording. source is where the actions happen:
//   - emulator: mitmproxy (WireGuard or proxy) and Frida record the vendor app in the emulator
//   - phone:    the phone's Bluetooth HCI snoop log records Bluetooth; it is pulled at stop
//   - both:     both at once (e.g. pair on the phone while the emulator, same account, sees the cloud side)
func (e *Engine) StartCapture(name, pkg, source string, frida bool) (*CaptureState, error) {
	if source != "phone" && source != "both" {
		source = "emulator"
	}
	useEmu, usePhone := source != "phone", source != "emulator"
	e.mu.Lock()
	if e.capture != nil && e.capture.active {
		e.mu.Unlock()
		return nil, errors.New("a capture is already running")
	}
	e.mu.Unlock()
	if !pythonReady(e) {
		return nil, errors.New("the Python tools are not installed: run the setup first")
	}
	vm := e.VM()
	if useEmu && vm.State != "on" {
		return nil, errors.New("power on the emulator first")
	}
	var phone string
	if usePhone {
		info := e.Phone()
		switch {
		case !info.Connected && info.Pending:
			return nil, errors.New("the phone is connected but has not allowed USB debugging yet: accept the prompt on the phone")
		case !info.Connected:
			return nil, errors.New("no phone connected: plug it in (USB debugging on), or run the “Phone” stage")
		case info.Snoop == "disabled":
			return nil, errors.New("the phone's Bluetooth HCI snoop log is off: run the “Phone” stage")
		case info.Snoop == "filtered":
			return nil, errors.New("the phone's Bluetooth HCI snoop log is set to Filtered: set it to Enabled (run the “Phone” stage)")
		}
		phone = info.Serial
		if info.Xiaomi {
			e.Log("capture", "info", XiaomiTips)
		}
	}
	if pkg == "" {
		pkg = e.Settings().Package
	}
	name = strings.Trim(safeName.ReplaceAllString(name, "-"), "-")
	if name == "" {
		name = "session"
	}
	// a reused name gets its own folder (-2, -3 …): appending to an earlier
	// session's files would mix two recordings in one report
	base := filepath.Join(e.paths.Captures, time.Now().Format("2006-01-02")+"-"+name)
	dir := base
	for n := 2; exists(dir); n++ {
		dir = fmt.Sprintf("%s-%d", base, n)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	c := &Capture{e: e, Name: filepath.Base(dir), Dir: dir, Package: pkg, Started: time.Now(), Frida: useEmu && frida && pkg != "",
		Source: source, Phone: phone, active: true}
	if usePhone {
		if off, err := e.phoneClockOffset(phone); err == nil {
			c.offsets = append(c.offsets, off)
			e.Log("capture", "info", fmt.Sprintf("phone clock offset %.3fs", off))
		} else {
			e.Log("capture", "warn", "could not read the phone clock: "+err.Error())
		}
	}
	if data, err := os.ReadFile(filepath.Join(dir, "tags.jsonl")); err == nil {
		for _, l := range lines(string(data)) {
			var r TagRec
			if json.Unmarshal([]byte(l), &r) == nil {
				c.history = append(c.history, r)
			}
		}
	}
	mode := e.Settings().ProxyMode
	if !useEmu {
		mode = "none"
	}
	args := []string{"-s", e.script("mitm/koriot_recorder.py"), "--set", "koriot_session=" + dir}
	if mode == "wireguard" {
		args = append([]string{"--mode", "wireguard@51820"}, args...)
	} else {
		args = append([]string{"--mode", "regular", "--listen-port", "8080"}, args...)
	}
	if useEmu {
		if _, err := e.StartProc("mitmproxy", "capture", nil, e.paths.VenvBin("mitmdump"), args...); err != nil {
			return nil, err
		}
	}
	if mode == "wireguard" {
		ctx := &Ctx{e: e, stage: "capture", ctx: context.Background()}
		if err := ctx.pushWireGuardConfig(vm.Serial); err != nil {
			e.Log("capture", "warn", "WireGuard config: "+err.Error())
		}
	}
	if c.Frida {
		if e.flag("frida") == "" {
			e.Log("capture", "warn", "frida-server is not installed: capturing without Frida hooks")
			c.Frida = false
		} else {
			// reuse a running frida-server: restarting it right before the app
			// launch can make the launch fail
			if out, _ := e.adbQuick(5*time.Second, vm.Serial, "shell", "pidof", "frida-server"); strings.TrimSpace(out) == "" {
				e.startFridaServer(vm.Serial)
			}
			if _, err := e.StartProc("frida", "capture", nil, e.paths.VenvPython(), e.script("frida/run_frida.py"),
				"--package", pkg, "--session", dir, "--device", vm.Serial); err != nil {
				e.Log("capture", "warn", "Frida: "+err.Error())
				c.Frida = false
			}
		}
	}
	e.mu.Lock()
	e.capture = c
	e.mu.Unlock()
	e.setStage("capture", func(st *StageState) { st.Status, st.Label, st.Error = StRunning, c.Name, "" })
	e.Log("capture", "ok", fmt.Sprintf("capture %s started (%s) → %s", c.Name, source, dir))
	if usePhone {
		e.Log("capture", "info", "do the Bluetooth actions in the vendor app on your phone; keep it connected")
	}
	if mode == "wireguard" {
		e.Log("capture", "info", "switch the koriot tunnel ON in the emulator's WireGuard app now")
	}
	st := c.State()
	e.bus.Publish(Event{T: "capture", Data: st})
	return &st, nil
}

func (e *Engine) currentCapture() (*Capture, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.capture == nil || !e.capture.active {
		return nil, errors.New("no capture is running")
	}
	return e.capture, nil
}

// Tag marks the start of an action ("power on") for a device.
func (e *Engine) Tag(typ, device, action, kind, note string) error {
	c, err := e.currentCapture()
	if err != nil {
		return err
	}
	c.mu.Lock()
	rec := TagRec{Type: typ, TS: nowTS(), Device: device, Action: action, Kind: kind, Note: note}
	err = c.write(rec)
	switch typ {
	case "tag":
		c.current = &rec
	case "stop":
		c.current = nil
	}
	c.mu.Unlock()
	if err != nil {
		return err
	}
	label := map[string]string{"tag": "▶ " + device + " · " + action, "stop": "■ action finished", "mark": "✱ mark " + note}[typ]
	e.Log("capture", "info", label)
	e.bus.Publish(Event{T: "capture", Data: c.State()})
	return nil
}

// StopCapture stops the recorders.
func (e *Engine) StopCapture() (*CaptureState, error) {
	c, err := e.currentCapture()
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	if c.current != nil {
		c.write(TagRec{Type: "stop", TS: nowTS()})
		c.current = nil
	}
	c.active = false
	usePhone := c.Source != "emulator"
	if usePhone {
		c.pulling = true
	}
	c.mu.Unlock()
	e.StopProc("frida")
	e.StopProc("mitmproxy")
	if c.Source != "phone" {
		e.Log("capture", "ok", "capture stopped. Switch the WireGuard tunnel OFF in the emulator (it points at mitmproxy).")
	}
	if !usePhone {
		e.setStage("capture", func(st *StageState) {
			st.Status, st.Label, st.Finished = StDone, c.Name, time.Now().Format(time.RFC3339)
		})
	} else {
		go e.finishPhoneCapture(c)
	}
	st := c.State()
	e.bus.Publish(Event{T: "capture", Data: st})
	return &st, nil
}

// finishPhoneCapture pulls and parses the phone's Bluetooth log after a capture.
func (e *Engine) finishPhoneCapture(c *Capture) {
	if off, err := e.phoneClockOffset(c.Phone); err == nil {
		c.offsets = append(c.offsets, off)
	}
	offset := 0.0
	for _, o := range c.offsets {
		offset += o / float64(len(c.offsets))
	}
	// Android stamps btsnoop records in the phone's local time, not UTC
	// (a Bogotá phone is 5 h behind the tags without this)
	if gmt, err := e.phoneUTCOffset(c.Phone); err == nil {
		offset -= gmt
		e.Log("capture", "info", fmt.Sprintf("phone time zone %+.0f s from UTC", gmt))
	}
	result := ""
	pctx, cancel := context.WithCancel(context.Background())
	c.mu.Lock()
	c.pullCancel = cancel
	c.mu.Unlock()
	e.runOne(pctx, &Stage{ID: "capture", Title: "Phone Bluetooth log", run: func(ctx *Ctx) error {
		n, err := ctx.pullPhoneLog(c.Dir, c.Phone, offset)
		if pctx.Err() != nil {
			result = "stopped"
			return errors.New("you stopped the pull")
		}
		if err != nil {
			result = "failed: " + err.Error()
			return err
		}
		result = fmt.Sprintf("%d Bluetooth events", n)
		return nil
	}})
	cancel()
	if result == "stopped" {
		// a half-written bug report holds personal data: never keep it
		os.Remove(filepath.Join(c.Dir, "phone-bugreport.zip"))
		e.Log("capture", "warn", "stopped pulling the Bluetooth log; Try Again pulls it whenever you want")
	}
	c.mu.Lock()
	c.pulling = false
	c.pullCancel = nil
	c.phoneLog = result
	c.mu.Unlock()
	e.setStage("capture", func(st *StageState) { st.Label = c.Name })
	e.bus.Publish(Event{T: "capture", Data: c.State()})
}

// StopPhonePull stops a running pull of the phone's Bluetooth log (the bug
// report can take minutes, or hang on some phones).
func (e *Engine) StopPhonePull() bool {
	e.mu.Lock()
	c := e.capture
	e.mu.Unlock()
	if c == nil {
		return false
	}
	c.mu.Lock()
	cancel := c.pullCancel
	c.mu.Unlock()
	if cancel == nil {
		return false
	}
	cancel()
	return true
}

// RetryPhoneLog pulls the phone log again for the last capture.
func (e *Engine) RetryPhoneLog() error {
	e.mu.Lock()
	c := e.capture
	e.mu.Unlock()
	if c == nil || c.active || c.Source == "emulator" {
		return errors.New("no stopped phone capture to pull")
	}
	c.mu.Lock()
	if c.pulling {
		c.mu.Unlock()
		return errors.New("already pulling the phone log")
	}
	c.pulling = true
	c.mu.Unlock()
	go e.finishPhoneCapture(c)
	return nil
}

// Session is a capture folder on disk.
type Session struct {
	Name     string `json:"name"`
	Dir      string `json:"dir"`
	Modified string `json:"modified"`
	Report   bool   `json:"report"`
	Tags     int    `json:"tags"`
}

func (e *Engine) Sessions() []Session {
	entries, _ := os.ReadDir(e.paths.Captures)
	out := []Session{}
	for _, en := range entries {
		if !en.IsDir() {
			continue
		}
		dir := filepath.Join(e.paths.Captures, en.Name())
		info, _ := en.Info()
		s := Session{Name: en.Name(), Dir: dir, Report: exists(filepath.Join(dir, "capture-report.md"))}
		if info != nil {
			s.Modified = info.ModTime().Format(time.RFC3339)
		}
		if data, err := os.ReadFile(filepath.Join(dir, "tags.jsonl")); err == nil {
			s.Tags = strings.Count(string(data), `"type": "tag"`) + strings.Count(string(data), `"type":"tag"`)
		}
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Modified > out[j].Modified })
	return out
}

func (e *Engine) sessionDir(name string) (string, error) {
	if name == "" || strings.ContainsAny(name, `/\`) || strings.Contains(name, "..") {
		return "", errors.New("bad session name")
	}
	dir := filepath.Join(e.paths.Captures, name)
	if !exists(dir) {
		return "", errors.New("no such session")
	}
	return dir, nil
}

// BuildReport turns a session into capture-report.md/.json (runs in the background).
func (e *Engine) BuildReport(name string) error {
	dir, err := e.sessionDir(name)
	if err != nil {
		return err
	}
	if !pythonReady(e) {
		return errors.New("the Python tools are not installed")
	}
	e.mu.Lock()
	if e.running != "" {
		e.mu.Unlock()
		return ErrBusy
	}
	e.running = "report"
	e.mu.Unlock()
	go func() {
		defer func() {
			e.mu.Lock()
			e.running = ""
			e.mu.Unlock()
			e.bus.Publish(Event{T: "idle"})
		}()
		e.runOne(context.Background(), &Stage{ID: "report", Title: "Report", run: func(c *Ctx) error {
			return c.buildReport(dir)
		}})
	}()
	return nil
}

func (c *Ctx) buildReport(dir string) error {
	e := c.e
	if log := e.bridgeLogFor(dir); log != "" && !exists(filepath.Join(dir, "ble.jsonl")) {
		c.Info("Bluetooth: parsing %s", filepath.Base(log))
		if _, err := c.Exec(RunOpts{Timeout: 5 * time.Minute}, e.paths.VenvPython(), e.script("ble/btsnoop.py"), log, "--session", dir); err != nil {
			c.Warn("Bluetooth log could not be parsed: %v", err)
		}
	}
	pkg := ""
	e.mu.Lock()
	if e.capture != nil && e.capture.Dir == dir {
		pkg = e.capture.Package
	}
	e.mu.Unlock()
	if pkg == "" {
		pkg = e.Settings().Package
	}
	c.Progress(0.5, "building the report…")
	if _, err := c.Exec(RunOpts{Timeout: 10 * time.Minute}, e.paths.VenvPython(), e.script("tools/build_report.py"), dir, "--app", pkg); err != nil {
		return err
	}
	c.OK("report ready: %s", filepath.Join(dir, "capture-report.md"))
	e.setStage("report", func(st *StageState) { st.Status, st.Label = StDone, filepath.Base(dir) })
	e.bus.Publish(Event{T: "report", Data: map[string]string{"session": filepath.Base(dir)}})
	return nil
}

// bridgeLogFor picks the largest Bumble HCI log written during the session.
func (e *Engine) bridgeLogFor(dir string) string {
	info, err := os.Stat(filepath.Join(dir, "tags.jsonl"))
	if err != nil {
		return ""
	}
	since := info.ModTime().Add(-6 * time.Hour)
	if data, err := os.ReadFile(filepath.Join(dir, "tags.jsonl")); err == nil {
		if l := lines(string(data)); len(l) > 0 {
			var first TagRec
			if json.Unmarshal([]byte(l[0]), &first) == nil && first.TS > 0 {
				since = time.Unix(int64(first.TS), 0).Add(-12 * time.Hour)
			}
		}
	}
	best, size := "", int64(0)
	files, _ := filepath.Glob(filepath.Join(e.paths.Root, "bt", "*-bridge-*.log"))
	for _, f := range files {
		st, err := os.Stat(f)
		if err == nil && st.ModTime().After(since) && st.Size() > size && st.Size() > 16 {
			best, size = f, st.Size()
		}
	}
	return best
}

// ReadReport returns a session's capture-report.md.
func (e *Engine) ReadReport(name string) (string, error) {
	dir, err := e.sessionDir(name)
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(filepath.Join(dir, "capture-report.md"))
	return string(data), err
}

// ---------- WireGuard ----------

// wgFile is the tunnel config pushed to the emulator; its name becomes the tunnel name.
const wgFile = "koriot.conf"

// wireGuardClientConfig derives the client config mitmproxy expects from its key file.
func wireGuardClientConfig(confDir string) (string, error) {
	data, err := os.ReadFile(filepath.Join(confDir, "wireguard.conf"))
	if err != nil {
		return "", err
	}
	var keys struct {
		Server string `json:"server_key"`
		Client string `json:"client_key"`
	}
	if err := json.Unmarshal(data, &keys); err != nil {
		return "", fmt.Errorf("mitmproxy wireguard.conf: %w", err)
	}
	raw, err := base64.StdEncoding.DecodeString(keys.Server)
	if err != nil {
		return "", err
	}
	priv, err := ecdh.X25519().NewPrivateKey(raw)
	if err != nil {
		return "", err
	}
	pub := base64.StdEncoding.EncodeToString(priv.PublicKey().Bytes())
	// 10.0.2.2 is the emulator's alias for the PC's loopback.
	return fmt.Sprintf("[Interface]\nPrivateKey = %s\nAddress = 10.0.0.1/32\nDNS = 10.0.0.53\n\n[Peer]\nPublicKey = %s\nAllowedIPs = 0.0.0.0/0\nEndpoint = 10.0.2.2:51820\n",
		keys.Client, pub), nil
}

func (c *Ctx) pushWireGuardConfig(serial string) error {
	conf := c.e.paths.MitmConf()
	if !exists(filepath.Join(conf, "wireguard.conf")) {
		c.Info("starting mitmproxy in WireGuard mode once to create its keys…")
		if _, err := c.e.StartProc("mitm-init", c.stage, nil, c.e.paths.VenvBin("mitmdump"), "--mode", "wireguard@51820", "--listen-port", "58081"); err != nil {
			return err
		}
		for i := 0; i < 30 && !exists(filepath.Join(conf, "wireguard.conf")); i++ {
			time.Sleep(time.Second)
		}
		c.e.StopProc("mitm-init")
	}
	cfg, err := wireGuardClientConfig(conf)
	if err != nil {
		return err
	}
	// WireGuard for Android names the tunnel after the file and only accepts
	// [a-zA-Z0-9_=+.-]{1,15}, so the file is "koriot.conf" (tunnel "koriot").
	// Android also expects plain LF line endings.
	local := filepath.Join(c.e.paths.Cache, wgFile)
	if err := os.WriteFile(local, []byte(cfg), 0o600); err != nil {
		return err
	}
	c.e.adbQuick(10*time.Second, serial, "shell", "rm", "-f", "/sdcard/Download/koriot-wireguard.conf")
	if _, err := c.adb(serial, "push", local, "/sdcard/Download/"+wgFile); err != nil {
		return err
	}
	c.OK("WireGuard tunnel config copied to the emulator's Downloads (endpoint 10.0.2.2:51820)")
	return nil
}

// ---------- shell & uploads ----------

// Shell runs a command typed in the drop-down terminal, with the lab's PATH.
func (e *Engine) Shell(line string) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()
		c := &Ctx{e: e, stage: "shell", ctx: ctx}
		var err error
		if runtime.GOOS == "windows" {
			_, err = c.Exec(RunOpts{Dir: e.paths.Root}, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", line)
		} else {
			_, err = c.Exec(RunOpts{Dir: e.paths.Root}, "sh", "-c", line)
		}
		if err != nil {
			e.Log("shell", "err", err.Error())
		}
	}()
}

// UploadDir creates a folder for APK uploads.
func (e *Engine) UploadDir() (string, error) {
	dir := filepath.Join(e.paths.Cache, "apks", "upload-"+time.Now().Format("20060102-150405"))
	return dir, os.MkdirAll(dir, 0o755)
}

// OpenPath opens a folder or file with the OS shell.
func (e *Engine) OpenPath(path string) {
	go func() {
		c := &Ctx{e: e, stage: "shell", ctx: context.Background()}
		switch runtime.GOOS {
		case "windows":
			c.Exec(RunOpts{Quiet: true, Timeout: 20 * time.Second}, "explorer.exe", path)
		case "darwin":
			c.Exec(RunOpts{Quiet: true}, "open", path)
		default:
			c.Exec(RunOpts{Quiet: true}, "xdg-open", path)
		}
	}()
}

// OpenInJadx opens the vendor app's base APK in jadx-gui.
func (e *Engine) OpenInJadx() error {
	bin := jadxBin(e)
	if bin == "" {
		return errors.New("jadx is not installed: run the “Decompiler” stage")
	}
	pkg := e.Settings().Package
	apk := filepath.Join(e.paths.Cache, "apks", pkg, "base.apk")
	if !exists(apk) {
		matches, _ := filepath.Glob(filepath.Join(e.paths.Cache, "apks", "*", "*.apk"))
		if len(matches) == 0 {
			return errors.New("no APK pulled yet: run the “Vendor app” stage")
		}
		apk = matches[0]
	}
	_, err := e.StartProc("jadx", "jadx", nil, bin, apk)
	return err
}
