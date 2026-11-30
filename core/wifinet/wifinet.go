// Package wifinet tells which network this machine is on (Wi-Fi name and
// access point, subnet) and whether a device seen on some networks can be
// reached from here.
package wifinet

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/jose00735/koriot/core/model"
)

var (
	cacheMu  sync.Mutex
	cached   model.WiFi
	cachedAt time.Time
)

// Current is this machine's network now (cached for 15 s).
func Current(ctx context.Context) (model.WiFi, error) {
	cacheMu.Lock()
	if time.Since(cachedAt) < 15*time.Second {
		w := cached
		cacheMu.Unlock()
		return w, nil
	}
	cacheMu.Unlock()
	w, err := current(ctx)
	if err != nil {
		return w, err
	}
	w.BSSID = strings.ToLower(w.BSSID)
	cacheMu.Lock()
	cached, cachedAt = w, time.Now()
	cacheMu.Unlock()
	return w, nil
}

// Forget drops the cached answer (the network may have changed).
func Forget() {
	cacheMu.Lock()
	cachedAt = time.Time{}
	cacheMu.Unlock()
}

func current(ctx context.Context) (model.WiFi, error) {
	if addr := os.Getenv("KORIOT_BT_BRIDGE"); addr != "" { // Android: the app's bridge knows
		return fromBridge(ctx, addr, os.Getenv("KORIOT_BT_TOKEN"))
	}
	w := model.WiFi{Subnet: localSubnet()}
	ssid, bssid, sure := platformWiFi(ctx)
	if ssid != "" || bssid != "" {
		w.SSID, w.BSSID, w.OnWiFi = ssid, bssid, true
	} else if sure && w.Subnet != "" {
		w.Wired = true // no Wi-Fi connected, and the system said so
	}
	return w, nil
}

func fromBridge(ctx context.Context, addr, token string) (model.WiFi, error) {
	var w model.WiFi
	d := net.Dialer{Timeout: 2 * time.Second}
	c, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return w, err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := c.Write([]byte(token + " wifi\n")); err != nil {
		return w, err
	}
	line, err := bufio.NewReader(c).ReadString('\n')
	if err != nil {
		return w, err
	}
	line = strings.TrimSpace(line)
	if !strings.HasPrefix(line, "ok ") {
		return w, errors.New(strings.TrimPrefix(line, "err "))
	}
	var b struct {
		WiFi     bool   `json:"wifi"`
		Cellular bool   `json:"cellular"`
		SSID     string `json:"ssid"`
		BSSID    string `json:"bssid"`
		IP       string `json:"ip"`
		Prefix   int    `json:"prefix"`
	}
	if err := json.Unmarshal([]byte(line[3:]), &b); err != nil {
		return w, err
	}
	w = model.WiFi{SSID: b.SSID, BSSID: b.BSSID, OnWiFi: b.WiFi, Cellular: b.Cellular}
	if ip := net.ParseIP(b.IP); ip != nil && b.Prefix > 0 {
		n := net.IPNet{IP: ip.Mask(net.CIDRMask(b.Prefix, 32)), Mask: net.CIDRMask(b.Prefix, 32)}
		w.Subnet = n.String()
	}
	return w, nil
}

// localSubnet is the first private IPv4 network of an interface that is up.
func localSubnet() string {
	ifs, err := net.Interfaces()
	if err != nil {
		return ""
	}
	for _, i := range ifs {
		if i.Flags&net.FlagUp == 0 || i.Flags&net.FlagLoopback != 0 {
			continue
		}
		n := strings.ToLower(i.Name)
		if strings.Contains(n, "vmnet") || strings.Contains(n, "virtual") || strings.Contains(n, "docker") || strings.HasPrefix(n, "veth") || strings.Contains(n, "vethernet") {
			continue
		}
		as, _ := i.Addrs()
		for _, a := range as {
			if ipn, ok := a.(*net.IPNet); ok && ipn.IP.To4() != nil && ipn.IP.IsPrivate() {
				return (&net.IPNet{IP: ipn.IP.Mask(ipn.Mask), Mask: ipn.Mask}).String()
			}
		}
	}
	return ""
}

// Verdicts of Place.
const (
	Here    = "here"    // on a network where the device was seen
	Away    = "away"    // somewhere else: don't try
	Unknown = "unknown" // can't tell: try it
)

// Place says whether a device seen on these networks (and at this address)
// can be reached from the network this machine is on, and the most recent
// place it was seen.
func Place(seen []model.Seen, cur model.WiFi, addr string) (string, *model.Seen) {
	var last *model.Seen
	for i := range seen {
		if last == nil || seen[i].At > last.At {
			last = &seen[i]
		}
	}
	host := addr
	if h, _, err := net.SplitHostPort(addr); err == nil {
		host = h
	}
	ip := net.ParseIP(host)
	if host != "" && ip == nil {
		return Unknown, last // a MAC or a name (Bluetooth, mDNS): only a try tells
	}
	if cur.Cellular && !cur.OnWiFi && !cur.Wired {
		return Away, last // mobile data: no device's Wi-Fi
	}
	cb := strings.ToLower(cur.BSSID)
	for i := range seen {
		s := seen[i]
		if (cb != "" && strings.ToLower(s.BSSID) == cb) || (cur.SSID != "" && s.SSID == cur.SSID) {
			return Here, &seen[i]
		}
	}
	inSubnet := false
	if _, n, err := net.ParseCIDR(cur.Subnet); err == nil && ip != nil {
		inSubnet = n.Contains(ip)
	}
	named := false
	for _, s := range seen {
		named = named || s.SSID != "" || s.BSSID != ""
	}
	switch {
	case named && (cur.SSID != "" || cb != ""):
		return Away, last // its Wi-Fi has a name and this isn't it
	case inSubnet:
		return Unknown, last
	case cur.Subnet != "" && addr != "":
		return Away, last
	}
	return Unknown, last
}
