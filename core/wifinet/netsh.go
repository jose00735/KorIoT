package wifinet

import "strings"

// parseNetsh reads the connected interface's SSID and BSSID from
// "netsh wlan show interfaces" (English or Spanish Windows). Sure is false
// when Windows hid them (location services off on Windows 11).
func parseNetsh(out string) (ssid, bssid string, sure bool) {
	low := strings.ToLower(out)
	if strings.Contains(low, "location") || strings.Contains(low, "ubicación") {
		return "", "", false
	}
	connected := false
	for _, l := range strings.Split(out, "\n") {
		k, v, ok := strings.Cut(l, ":")
		if !ok {
			continue
		}
		k, v = strings.ToLower(strings.TrimSpace(k)), strings.TrimSpace(v)
		switch {
		case k == "state" || k == "estado":
			lv := strings.ToLower(v)
			connected = strings.HasPrefix(lv, "connected") || strings.HasPrefix(lv, "conectado")
		case k == "ssid" && connected && ssid == "":
			ssid = v
		case strings.Contains(k, "bssid") && connected && bssid == "":
			bssid = strings.TrimSpace(l[strings.Index(l, ":")+1:])
		}
	}
	return ssid, bssid, true
}
