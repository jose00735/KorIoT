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
