//go:build !windows

package wifinet

import (
	"context"
	"os/exec"
	"strings"
	"time"
)

// platformWiFi asks iwgetid when it's there (Raspberry Pi OS, most Linux).
func platformWiFi(ctx context.Context) (ssid, bssid string, sure bool) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if _, err := exec.LookPath("iwgetid"); err != nil {
		return "", "", false
	}
	out, err := exec.CommandContext(ctx, "iwgetid", "-r").Output()
	ssid = strings.TrimSpace(string(out))
	sure = err == nil || ssid == "" // iwgetid fails when no Wi-Fi is connected
	if out, err := exec.CommandContext(ctx, "iwgetid", "-a", "-r").Output(); err == nil {
		bssid = strings.TrimSpace(string(out))
	}
	return ssid, bssid, sure
}
