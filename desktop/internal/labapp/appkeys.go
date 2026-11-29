package labapp

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// AppKeysPath is where ReadAppKeys writes an app's keys.
func (e *Engine) AppKeysPath(pkg string) string {
	return filepath.Join(e.paths.Cache, "vendors", pkg+".json")
}

// ReadAppKeys has Frida read, from the vendor app running in the emulator,
// what the app signs and encrypts its cloud requests with (its app id and
// secret, its certificate, and a few signatures to check them against), and
// writes it to AppKeysPath. The app is started if it isn't running.
func (e *Engine) ReadAppKeys(ctx context.Context, pkg string) (string, error) {
	if !pythonReady(e) {
		return "", errors.New("the Lab's Python tools are not installed: run the Lab setup first")
	}
	if e.flag("frida") == "" {
		return "", errors.New("Frida is not set up in the emulator: run the Lab's “Frida & VPN” step first")
	}
	vm := e.VM()
	if vm.State != "on" {
		return "", errors.New("start the Lab's emulator first (with the app installed and signed in)")
	}
	if out, _ := e.adbQuick(5*time.Second, vm.Serial, "shell", "pidof", "frida-server"); strings.TrimSpace(out) == "" {
		if err := e.startFridaServer(vm.Serial); err != nil {
			return "", err
		}
	}
	if out, _ := e.adbQuick(10*time.Second, vm.Serial, "shell", "pm", "path", pkg); !strings.Contains(out, "package:") {
		return "", errors.New("the app (" + pkg + ") is not installed in the Lab's emulator")
	}
	dst := e.AppKeysPath(pkg)
	os.MkdirAll(filepath.Dir(dst), 0o700)
	tmp, err := os.MkdirTemp("", "koriot-keys-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	cmd := command(ctx, e.paths.VenvPython(), e.script("frida/run_frida.py"),
		"--package", pkg, "--device", vm.Serial, "--session", tmp, "--secrets", dst)
	cmd.Env = e.Env()
	hideWindow(cmd)
	e.Log("vm", "info", "reading "+pkg+"'s cloud keys with Frida…")
	out, err := cmd.CombinedOutput()
	last := strings.TrimSpace(string(out))
	if i := strings.LastIndex(last, "\n"); i >= 0 {
		last = last[i+1:]
	}
	if err != nil {
		if last == "" {
			last = err.Error()
		}
		e.Log("vm", "err", "reading app keys: "+last)
		return "", errors.New("Frida couldn't read the app: " + last)
	}
	e.Log("vm", "ok", last)
	return dst, nil
}
