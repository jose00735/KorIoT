//go:build !windows

package labapp

import (
	"os/exec"
	"syscall"
)

// hideWindow puts the child in its own process group so cancellation reaches
// grandchildren (e.g. java started by the sdkmanager wrapper script).
func hideWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process != nil {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
		return nil
	}
}

func interrupt(cmd *exec.Cmd) {
	if cmd.Process != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGINT)
	}
}

// killEmulatorProcesses force-closes emulator processes the lab may not own.
func killEmulatorProcesses() {
	_ = exec.Command("pkill", "-9", "-f", "qemu-system-").Run()
	_ = exec.Command("pkill", "-9", "-x", "netsimd").Run()
}
