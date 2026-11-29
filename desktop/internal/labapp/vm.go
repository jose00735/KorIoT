package labapp

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const avdName = "koriot-lab"

// Android 11 Google APIs x86_64: the newest x86 image line Google ships with
// ARM-to-x86 translation, which vendor apps that only contain arm64 native code
// (VTA+/Tuya, eWeLink…) need. It is also rootable and still lets the mitmproxy CA
// be installed into /system (Android 14+ moved CAs into an APEX module).
const systemImage = "system-images;android-30;google_apis;x86_64"

// imageDir is systemImage as the AVD config writes it (image.sysdir.1).
var imageDir = "system-images/android-30/google_apis/x86_64/"

// VMState is the emulator as the UI shows it.
type VMState struct {
	State   string   `json:"state"` // off, booting, on
	Serial  string   `json:"serial,omitempty"`
	Android string   `json:"android,omitempty"`
	Root    bool     `json:"root"`
	Phones  []string `json:"phones"`  // real devices connected over USB and authorized
	Pending []string `json:"pending"` // phones waiting for "Allow USB debugging?" (unauthorized/offline)
	Shot    int64    `json:"shot"`    // bumps when a new screenshot is available
}

// adbQuick runs adb without logging (polling, probes).
func (e *Engine) adbQuick(timeout time.Duration, serial string, args ...string) (string, error) {
	if !exists(e.paths.ADB()) {
		return "", errors.New("adb not installed yet")
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	if serial != "" {
		args = append([]string{"-s", serial}, args...)
	}
	cmd := exec.CommandContext(ctx, e.paths.ADB(), args...)
	cmd.Env = e.Env()
	hideWindow(cmd)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	return strings.TrimSpace(out.String()), err
}

func (e *Engine) watchVM() {
	for {
		e.pollVM()
		time.Sleep(2 * time.Second)
	}
}

func (e *Engine) pollVM() {
	vm := VMState{State: "off"}
	out, err := e.adbQuick(5*time.Second, "", "devices")
	if err == nil {
		for _, l := range lines(out)[1:] {
			f := strings.Fields(l)
			if len(f) < 2 {
				continue
			}
			if strings.HasPrefix(f[0], "emulator-") {
				vm.Serial = f[0]
				if f[1] == "device" {
					vm.State = "booting"
				}
			} else if f[1] == "device" {
				vm.Phones = append(vm.Phones, f[0])
			} else {
				vm.Pending = append(vm.Pending, f[0])
			}
		}
	}
	if vm.State == "off" && e.procRunning("emulator") {
		vm.State = "booting"
	}
	if vm.Serial != "" && vm.State == "booting" {
		if b, _ := e.adbQuick(4*time.Second, vm.Serial, "shell", "getprop", "sys.boot_completed"); b == "1" {
			vm.State = "on"
			vm.Android, _ = e.adbQuick(3*time.Second, vm.Serial, "shell", "getprop", "ro.build.version.release")
			id, _ := e.adbQuick(3*time.Second, vm.Serial, "shell", "id", "-u")
			vm.Root = strings.TrimSpace(id) == "0"
		}
	}
	e.mu.Lock()
	booted := vm.State == "on" && e.vm.State != "on"
	vm.Shot = e.vm.Shot
	changed := fmt.Sprint(vm.State, vm.Serial, vm.Android, vm.Root, vm.Phones, vm.Pending) !=
		fmt.Sprint(e.vm.State, e.vm.Serial, e.vm.Android, e.vm.Root, e.vm.Phones, e.vm.Pending)
	if vm.State == "on" {
		vm.Shot = time.Now().Unix()
	}
	e.vm = vm
	e.mu.Unlock()
	if changed || vm.State == "on" {
		e.bus.Publish(Event{T: "vm", Data: vm})
	}
	if booted && (e.flag("rooted") != "" || e.flag("frida") != "") {
		go func() {
			// the CA lives in memory: re-add it after every boot, before apps start talking
			if e.flag("rooted") != "" {
				if _, err := e.injectCA(vm.Serial); err != nil {
					e.Log("vm", "warn", err.Error())
				}
			}
			if e.flag("frida") != "" {
				if err := e.startFridaServer(vm.Serial); err != nil {
					e.Log("vm", "warn", err.Error())
				}
			}
		}()
	}
}

func (e *Engine) VM() VMState {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.vm
}

// Screenshot returns the emulator screen as PNG.
func (e *Engine) Screenshot() ([]byte, error) {
	vm := e.VM()
	if vm.State != "on" {
		return nil, errors.New("emulator is not running")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, e.paths.ADB(), "-s", vm.Serial, "exec-out", "screencap", "-p")
	cmd.Env = e.Env()
	hideWindow(cmd)
	return cmd.Output()
}

// PowerOn boots the lab emulator (no-op when it is already running).
func (e *Engine) PowerOn() error {
	if !exists(e.paths.Emulator()) {
		return errors.New("the Android emulator is not installed yet: run the setup first")
	}
	if !exists(avdIni(e)) {
		return errors.New("the virtual device does not exist yet: run the “Emulator” stage")
	}
	if vm := e.VM(); vm.State != "off" || e.procRunning("emulator") {
		return nil
	}
	s := e.Settings()
	// no -writable-system: the lab never modifies /system any more
	args := []string{"-avd", avdName, "-no-snapshot", "-no-metrics", "-netdelay", "none",
		"-netspeed", "full", "-memory", strconv.Itoa(s.RAMMB), "-gpu", "auto"}
	if s.Bluetooth {
		if err := e.startBridge(); err != nil {
			e.Log("vm", "warn", "Bluetooth bridge: "+err.Error()+" (booting without Bluetooth)")
		} else {
			args = append(args, "-packet-streamer-endpoint", "localhost:8877")
		}
	}
	if s.ProxyMode == "regular" {
		args = append(args, "-http-proxy", "127.0.0.1:8080")
	}
	_, err := e.StartProc("emulator", "vm", nil, e.paths.Emulator(), args...)
	return err
}

// PowerOff asks the emulator to shut down, forcing it if it is frozen.
func (e *Engine) PowerOff() error {
	go e.killEmulator()
	return nil
}

// emulatorGone reports whether no emulator process or adb entry is left.
func (e *Engine) emulatorGone() bool {
	e.pollVM()
	return !e.procRunning("emulator") && e.VM().Serial == ""
}

// killEmulator closes the emulator: politely first, then by force. The
// emulator itself takes up to 20 s to shut down cleanly (it writes the
// writable system image), so it gets 35 s before being forced. Afterwards the
// network helper (netsimd) and stale lock files are cleared: a leftover one
// makes the next start hang on a black screen.
func (e *Engine) killEmulator() {
	if vm := e.VM(); vm.Serial != "" {
		e.Log("vm", "cmd", "> adb -s "+vm.Serial+" emu kill")
		_, _ = e.adbQuick(10*time.Second, vm.Serial, "emu", "kill")
	}
	for i := 0; i < 35 && !e.emulatorGone(); i++ {
		time.Sleep(time.Second)
	}
	if !e.emulatorGone() {
		e.Log("vm", "warn", "the emulator did not close; forcing it")
		e.StopProc("emulator")
	}
	killEmulatorProcesses()
	for i := 0; i < 10 && !e.emulatorGone(); i++ {
		time.Sleep(time.Second)
	}
	time.Sleep(2 * time.Second)
	e.clearAVDLocks()
}

// clearAVDLocks removes lock files a killed emulator leaves in the device folder.
func (e *Engine) clearAVDLocks() {
	dir := filepath.Join(e.paths.AVDHome, avdName+".avd")
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if strings.HasSuffix(strings.ToLower(d.Name()), ".lock") {
			if os.RemoveAll(path) == nil {
				e.Log("vm", "info", "removed stale lock "+d.Name())
			}
			if d.IsDir() {
				return filepath.SkipDir
			}
		}
		return nil
	})
}

// waitBoot blocks until the emulator reports boot_completed.
func (c *Ctx) waitBoot(timeout time.Duration) (string, error) {
	c.Info("waiting for Android to finish booting…")
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		c.e.pollVM()
		vm := c.e.VM()
		if vm.State == "on" {
			c.OK("Android %s is up on %s", vm.Android, vm.Serial)
			return vm.Serial, nil
		}
		if !c.e.procRunning("emulator") && vm.Serial == "" {
			return "", errors.New("the emulator exited; open the terminal to see why")
		}
		c.Progress(0.5, "booting Android…")
		if err := c.Sleep(3 * time.Second); err != nil {
			return "", err
		}
	}
	return "", errors.New("Android did not finish booting in time")
}

// adb runs adb against serial, logging the command and output.
func (c *Ctx) adb(serial string, args ...string) (string, error) {
	if serial != "" {
		args = append([]string{"-s", serial}, args...)
	}
	return c.Exec(RunOpts{Timeout: 3 * time.Minute}, c.e.paths.ADB(), args...)
}

func avdIni(e *Engine) string { return filepath.Join(e.paths.AVDHome, avdName+".ini") }

// startBridge runs the Bumble HCI bridge (emulator <-> USB dongle), logging all HCI traffic.
func (e *Engine) startBridge() error {
	if e.procRunning("bt-bridge") {
		return nil
	}
	bin := e.paths.VenvBin("bumble-hci-bridge")
	if !exists(bin) {
		return errors.New("Bumble is not installed")
	}
	dir := filepath.Join(e.paths.Root, "bt")
	os.MkdirAll(dir, 0o755)
	snoop := filepath.Join(dir, time.Now().Format("20060102-150405")+"-bridge-{instance}.log")
	_, err := e.StartProc("bt-bridge", "bt", []string{"BUMBLE_SNOOPER=btsnoop:file:" + snoop},
		bin, "android-netsim:_:8877,mode=controller", e.Settings().USB)
	if err == nil {
		time.Sleep(2 * time.Second)
	}
	return err
}
