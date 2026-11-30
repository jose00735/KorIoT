//go:build windows

package samsungspp

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"unsafe"
)

// Windows: a Winsock Bluetooth socket (AF_BTH). The PC must be paired with
// the speaker in Windows' Bluetooth settings. With channel 0 Windows looks the
// serial service up by its UUID.
var (
	ws2         = syscall.NewLazyDLL("ws2_32.dll")
	pStartup    = ws2.NewProc("WSAStartup")
	pSocket     = ws2.NewProc("socket")
	pConnect    = ws2.NewProc("connect")
	pRecv       = ws2.NewProc("recv")
	pSend       = ws2.NewProc("send")
	pClose      = ws2.NewProc("closesocket")
	pLastError  = ws2.NewProc("WSAGetLastError")
	startupOnce sync.Once
)

const (
	afBTH          = 32
	bthprotoRFCOMM = 3
	invalidSocket  = ^uintptr(0)
)

type winSock struct {
	s    uintptr
	once sync.Once
}

func lastErr() error {
	e, _, _ := pLastError.Call()
	return syscall.Errno(e)
}

func (w *winSock) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	n, _, _ := pRecv.Call(w.s, uintptr(unsafe.Pointer(&p[0])), uintptr(len(p)), 0)
	switch int32(n) {
	case 0:
		return 0, io.EOF
	case -1:
		return 0, lastErr()
	}
	return int(int32(n)), nil
}

func (w *winSock) Write(p []byte) (int, error) {
	done := 0
	for done < len(p) {
		n, _, _ := pSend.Call(w.s, uintptr(unsafe.Pointer(&p[done])), uintptr(len(p)-done), 0)
		if int32(n) < 0 {
			return done, lastErr()
		}
		done += int(int32(n))
	}
	return done, nil
}

func (w *winSock) Close() error {
	w.once.Do(func() { pClose.Call(w.s) })
	return nil
}

// guidBytes lays a GUID out as Windows stores it.
func guidBytes(s string) ([16]byte, error) {
	var g [16]byte
	h := strings.ReplaceAll(s, "-", "")
	if len(h) != 32 {
		return g, fmt.Errorf("bad uuid %q", s)
	}
	d1, err1 := strconv.ParseUint(h[0:8], 16, 32)
	d2, err2 := strconv.ParseUint(h[8:12], 16, 16)
	d3, err3 := strconv.ParseUint(h[12:16], 16, 16)
	if err1 != nil || err2 != nil || err3 != nil {
		return g, fmt.Errorf("bad uuid %q", s)
	}
	binary.LittleEndian.PutUint32(g[0:], uint32(d1))
	binary.LittleEndian.PutUint16(g[4:], uint16(d2))
	binary.LittleEndian.PutUint16(g[6:], uint16(d3))
	for i := 0; i < 8; i++ {
		v, err := strconv.ParseUint(h[16+2*i:18+2*i], 16, 8)
		if err != nil {
			return g, fmt.Errorf("bad uuid %q", s)
		}
		g[8+i] = byte(v)
	}
	return g, nil
}

func nativeDial(ctx context.Context, mac string, channel int) (io.ReadWriteCloser, error) {
	a, err := ParseMAC(mac)
	if err != nil {
		return nil, err
	}
	startupOnce.Do(func() {
		var data [512]byte
		pStartup.Call(0x0202, uintptr(unsafe.Pointer(&data[0])))
	})
	s, _, _ := pSocket.Call(afBTH, 1 /* SOCK_STREAM */, bthprotoRFCOMM)
	if s == invalidSocket {
		return nil, fmt.Errorf("%w: %v (is there a Bluetooth adapter on this PC?)", ErrNoBluetooth, lastErr())
	}
	w := &winSock{s: s}
	stop := context.AfterFunc(ctx, func() { w.Close() })
	defer stop()
	// SOCKADDR_BTH (packed): family u16, btAddr u64, serviceClassId GUID, port u32
	var sa [30]byte
	binary.LittleEndian.PutUint16(sa[0:], afBTH)
	var addr uint64
	for _, b := range a {
		addr = addr<<8 | uint64(b)
	}
	binary.LittleEndian.PutUint64(sa[2:], addr)
	if channel > 0 {
		binary.LittleEndian.PutUint32(sa[26:], uint32(channel))
	} else {
		g, _ := guidBytes(SPPUUID)
		copy(sa[10:26], g[:])
	}
	r, _, _ := pConnect.Call(s, uintptr(unsafe.Pointer(&sa[0])), uintptr(len(sa)))
	if int32(r) != 0 {
		e := lastErr()
		w.Close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("Bluetooth connect to %s: %v", mac, e)
	}
	return w, nil
}

// Paired devices from Windows' Bluetooth API (bthprops.cpl).
var (
	bth        = syscall.NewLazyDLL("bthprops.cpl")
	pFindFirst = bth.NewProc("BluetoothFindFirstDevice")
	pFindNext  = bth.NewProc("BluetoothFindNextDevice")
	pFindClose = bth.NewProc("BluetoothFindDeviceClose")
)

func nativePaired(ctx context.Context) ([]Paired, error) {
	if err := bth.Load(); err != nil {
		return nil, fmt.Errorf("%w (%v)", ErrNoBluetooth, err)
	}
	// BLUETOOTH_DEVICE_SEARCH_PARAMS: dwSize, fReturnAuthenticated, fReturnRemembered,
	// fReturnUnknown, fReturnConnected, fIssueInquiry (DWORDs), cTimeoutMultiplier
	// (a byte), then hRadio, a HANDLE aligned to its size: 40 bytes on 64-bit
	// Windows, 32 on 32-bit. A wrong dwSize answers ERROR_REVISION_MISMATCH.
	var sp [40]byte
	spSize := 40 // handle at offset 32
	if unsafe.Sizeof(uintptr(0)) == 4 {
		spSize = 32 // handle at offset 28
	}
	binary.LittleEndian.PutUint32(sp[0:], uint32(spSize))
	binary.LittleEndian.PutUint32(sp[4:], 1)  // authenticated (paired)
	binary.LittleEndian.PutUint32(sp[8:], 1)  // remembered
	binary.LittleEndian.PutUint32(sp[16:], 1) // connected
	// BLUETOOTH_DEVICE_INFO: dwSize, Address (at 8), class, connected, remembered,
	// authenticated, two SYSTEMTIMEs, then szName (WCHAR[248]) at 64
	var info [560]byte
	binary.LittleEndian.PutUint32(info[0:], uint32(len(info)))
	h, _, e := pFindFirst.Call(uintptr(unsafe.Pointer(&sp[0])), uintptr(unsafe.Pointer(&info[0])))
	if h == 0 {
		if errno, ok := e.(syscall.Errno); ok && errno == 259 { // ERROR_NO_MORE_ITEMS
			return []Paired{}, nil
		}
		if errno, ok := e.(syscall.Errno); ok && (errno == 1168 || errno == 6 || errno == 1167) { // not found / no radio
			return nil, fmt.Errorf("%w: this PC has no Bluetooth adapter turned on", ErrNoBluetooth)
		}
		return nil, fmt.Errorf("Windows couldn't list the Bluetooth devices: %v", e)
	}
	defer pFindClose.Call(h)
	var out []Paired
	for {
		addr := binary.LittleEndian.Uint64(info[8:])
		name := make([]uint16, 0, 248)
		for i := 64; i+1 < len(info); i += 2 {
			c := binary.LittleEndian.Uint16(info[i:])
			if c == 0 {
				break
			}
			name = append(name, c)
		}
		out = append(out, Paired{Name: syscall.UTF16ToString(name), Connected: binary.LittleEndian.Uint32(info[20:]) != 0, MAC: fmt.Sprintf("%02X:%02X:%02X:%02X:%02X:%02X",
			byte(addr>>40), byte(addr>>32), byte(addr>>24), byte(addr>>16), byte(addr>>8), byte(addr))})
		info = [560]byte{}
		binary.LittleEndian.PutUint32(info[0:], uint32(len(info)))
		if ok, _, _ := pFindNext.Call(h, uintptr(unsafe.Pointer(&info[0]))); ok == 0 {
			break
		}
		if ctx.Err() != nil {
			break
		}
	}
	return out, nil
}
