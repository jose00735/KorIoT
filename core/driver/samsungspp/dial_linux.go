//go:build linux && !386

package samsungspp

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"unsafe"
)

// Linux (the Raspberry Pi hub): a BlueZ RFCOMM socket. The speaker must be
// paired first (bluetoothctl pair/trust). BlueZ needs the channel number:
// the MX-T50 announces its serial service on channel 2.
const (
	afBluetooth   = 31
	btprotoRFCOMM = 3
)

type rfcomm struct {
	fd   int
	once sync.Once
}

func (r *rfcomm) Read(p []byte) (int, error) {
	for {
		n, err := syscall.Read(r.fd, p)
		if err == syscall.EINTR {
			continue
		}
		if err != nil {
			return 0, err
		}
		if n == 0 {
			return 0, io.EOF
		}
		return n, nil
	}
}

func (r *rfcomm) Write(p []byte) (int, error) {
	done := 0
	for done < len(p) {
		n, err := syscall.Write(r.fd, p[done:])
		if err == syscall.EINTR {
			continue
		}
		if err != nil {
			return done, err
		}
		done += n
	}
	return done, nil
}

func (r *rfcomm) Close() error {
	r.once.Do(func() {
		syscall.Shutdown(r.fd, syscall.SHUT_RDWR)
		syscall.Close(r.fd)
	})
	return nil
}

func nativeDial(ctx context.Context, mac string, channel int) (io.ReadWriteCloser, error) {
	a, err := ParseMAC(mac)
	if err != nil {
		return nil, err
	}
	if channel <= 0 {
		channel = 2
	}
	fd, err := syscall.Socket(afBluetooth, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, btprotoRFCOMM)
	if err != nil {
		return nil, fmt.Errorf("%w (no Bluetooth adapter? %v)", ErrNoBluetooth, err)
	}
	r := &rfcomm{fd: fd}
	stop := context.AfterFunc(ctx, func() { r.Close() })
	defer stop()
	// struct sockaddr_rc { sa_family_t; bdaddr_t (6 bytes, little endian); uint8_t channel; }
	var sa [10]byte
	sa[0], sa[1] = afBluetooth, 0
	for i := 0; i < 6; i++ {
		sa[2+i] = a[5-i]
	}
	sa[8] = byte(channel)
	for {
		_, _, e := syscall.Syscall(syscall.SYS_CONNECT, uintptr(fd), uintptr(unsafe.Pointer(&sa[0])), uintptr(len(sa)))
		if e == syscall.EINTR {
			continue
		}
		if e != 0 {
			r.Close()
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, fmt.Errorf("Bluetooth connect to %s channel %d: %v", mac, channel, e)
		}
		return r, nil
	}
}

// nativePaired asks BlueZ (bluetoothctl) for the paired devices.
func nativePaired(ctx context.Context) ([]Paired, error) {
	out, err := exec.CommandContext(ctx, "bluetoothctl", "devices", "Paired").Output()
	if err != nil || len(bytes.TrimSpace(out)) == 0 {
		out, err = exec.CommandContext(ctx, "bluetoothctl", "paired-devices").Output()
	}
	if err != nil {
		return nil, fmt.Errorf("%w (bluetoothctl: %v)", ErrNoBluetooth, err)
	}
	return parseBluetoothctl(out), nil
}

// parseBluetoothctl reads lines like "Device 84:D3:52:1A:51:DF [AV] Samsung MX-T50".
func parseBluetoothctl(out []byte) []Paired {
	var ps []Paired
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		f := strings.SplitN(strings.TrimSpace(sc.Text()), " ", 3)
		if len(f) >= 2 && f[0] == "Device" {
			if _, err := ParseMAC(f[1]); err == nil {
				p := Paired{MAC: strings.ToUpper(f[1])}
				if len(f) == 3 {
					p.Name = f[2]
				}
				ps = append(ps, p)
			}
		}
	}
	return ps
}
