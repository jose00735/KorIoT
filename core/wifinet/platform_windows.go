package wifinet

import (
	"context"
	"os/exec"
	"syscall"
	"time"
)

// platformWiFi reads "netsh wlan show interfaces". Sure: Windows answered
// (no Wi-Fi connected means wired). Windows 11 hides the Wi-Fi's name unless
// location services are on: then nothing is sure.
func platformWiFi(ctx context.Context) (ssid, bssid string, sure bool) {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "netsh", "wlan", "show", "interfaces")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, err := cmd.Output()
	if err != nil {
		return "", "", false
	}
	return parseNetsh(string(out))
}
