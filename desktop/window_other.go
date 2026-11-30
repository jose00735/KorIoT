//go:build !windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
)

// openWindow opens the system browser (development on Linux/macOS) and keeps serving.
func openWindow(url, _ string, _ bool) bool {
	opener := "xdg-open"
	if runtime.GOOS == "darwin" {
		opener = "open"
	}
	_ = exec.Command(opener, url).Start()
	return false
}

func fatal(msg string, err error) {
	fmt.Fprintln(os.Stderr, msg+":", err)
	os.Exit(1)
}

// notify prints (development builds have no tray).
func notify(title, body string) { fmt.Println("notification:", title, "—", body) }
