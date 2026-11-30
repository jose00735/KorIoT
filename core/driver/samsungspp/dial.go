package samsungspp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"time"
)

// SPPUUID is the serial port profile the speaker's "GAIA" service uses.
const SPPUUID = "00001101-0000-1000-8000-00805f9b34fb"

// Dialer opens the speaker's serial channel. channel 0 means "look it up
// by the SPP service" (where the platform can).
type Dialer func(ctx context.Context, mac string, channel int) (io.ReadWriteCloser, error)

// dial is replaced in tests.
var dial Dialer = defaultDial

// ErrNoBluetooth is returned where this build can't open Bluetooth links.
var ErrNoBluetooth = errors.New("this hub can't open Bluetooth links")

// On Android the Go core can't open Bluetooth sockets itself: the app runs a
// small bridge on 127.0.0.1 (KORIOT_BT_BRIDGE=host:port, KORIOT_BT_TOKEN) that
// opens the RFCOMM link with Android's Bluetooth API and pipes the bytes.
func defaultDial(ctx context.Context, mac string, channel int) (io.ReadWriteCloser, error) {
	if addr := os.Getenv("KORIOT_BT_BRIDGE"); addr != "" {
		return bridgeDial(ctx, addr, os.Getenv("KORIOT_BT_TOKEN"), mac, channel)
	}
	return nativeDial(ctx, mac, channel)
}

func bridgeCall(ctx context.Context, addr, token, line string) (net.Conn, *bufio.Reader, string, error) {
	var d net.Dialer
	c, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, nil, "", fmt.Errorf("the app's Bluetooth bridge: %w", err)
	}
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	if _, err := fmt.Fprintf(c, "%s %s\n", token, line); err != nil {
		c.Close()
		return nil, nil, "", err
	}
	br := bufio.NewReader(c)
	c.SetReadDeadline(time.Now().Add(20 * time.Second))
	ans, err := br.ReadString('\n')
	c.SetReadDeadline(time.Time{})
	if err != nil {
		c.Close()
		return nil, nil, "", fmt.Errorf("the app's Bluetooth bridge: %w", err)
	}
	ans = strings.TrimSpace(ans)
	if rest, ok := strings.CutPrefix(ans, "err "); ok {
		c.Close()
		return nil, nil, "", errors.New(rest)
	}
	if !strings.HasPrefix(ans, "ok") {
		c.Close()
		return nil, nil, "", fmt.Errorf("the app's Bluetooth bridge answered %q", ans)
	}
	return c, br, strings.TrimSpace(strings.TrimPrefix(ans, "ok")), nil
}

type bridged struct {
	net.Conn
	r *bufio.Reader
}

func (b bridged) Read(p []byte) (int, error) { return b.r.Read(p) }

func bridgeDial(ctx context.Context, addr, token, mac string, channel int) (io.ReadWriteCloser, error) {
	c, br, _, err := bridgeCall(ctx, addr, token, "connect "+mac+" "+strconv.Itoa(channel))
	if err != nil {
		return nil, err
	}
	return bridged{c, br}, nil
}

// Paired is a Bluetooth device the hub's machine is paired with.
type Paired struct {
	Name      string `json:"name"`
	MAC       string `json:"mac"`
	Connected bool   `json:"connected,omitempty"`
}

// PairedDevices lists the Bluetooth devices this machine is paired with:
// through the app's bridge on Android, Windows' Bluetooth API on a PC,
// bluetoothctl on the Raspberry Pi.
func PairedDevices(ctx context.Context) ([]Paired, error) {
	addr := os.Getenv("KORIOT_BT_BRIDGE")
	if addr == "" {
		return nativePaired(ctx)
	}
	c, _, rest, err := bridgeCall(ctx, addr, os.Getenv("KORIOT_BT_TOKEN"), "paired")
	if err != nil {
		return nil, err
	}
	c.Close()
	var out []Paired
	if err := json.Unmarshal([]byte(rest), &out); err != nil {
		return nil, fmt.Errorf("the app's Bluetooth bridge: %w", err)
	}
	return out, nil
}

// ParseMAC reads "84:D3:52:1A:51:DF" (or with dashes) into bytes, most
// significant first.
func ParseMAC(s string) ([6]byte, error) {
	var out [6]byte
	parts := strings.FieldsFunc(s, func(r rune) bool { return r == ':' || r == '-' })
	if len(parts) != 6 {
		return out, fmt.Errorf("%q isn't a Bluetooth address (like 84:D3:52:1A:51:DF)", s)
	}
	for i, p := range parts {
		v, err := strconv.ParseUint(p, 16, 8)
		if err != nil || len(p) != 2 {
			return out, fmt.Errorf("%q isn't a Bluetooth address (like 84:D3:52:1A:51:DF)", s)
		}
		out[i] = byte(v)
	}
	return out, nil
}
