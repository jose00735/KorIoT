//go:build windows

package labapp

import (
	"os/exec"
	"strconv"
	"syscall"
)

const createNoWindow = 0x08000000

// hideWindow stops console programs from flashing a console window (GUI
// programs such as the emulator still show their own windows) and makes
// cancellation kill the whole process tree, not just a wrapper .bat.
func hideWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
	cmd.Cancel = func() error { killTree(cmd); return nil }
}

func killTree(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	k := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(cmd.Process.Pid))
	k.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
	if k.Run() != nil {
		_ = cmd.Process.Kill()
	}
}

// interrupt: Windows has no SIGINT for other processes, so the tree is
// killed. Recorders flush every line, so nothing captured is lost.
func interrupt(cmd *exec.Cmd) { killTree(cmd) }
