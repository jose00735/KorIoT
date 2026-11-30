//go:build windows

package main

import (
	"sync"
	"syscall"
	"unsafe"
)

// Windows notifications: a KorIoT icon in the notification area shows a
// notification (Windows 10/11 turn it into a toast) and the taskbar button
// blinks until the window is used. Clicking the notification brings the
// window up.

var (
	shell32           = syscall.NewLazyDLL("shell32.dll")
	kernel32          = syscall.NewLazyDLL("kernel32.dll")
	procShellNotify   = shell32.NewProc("Shell_NotifyIconW")
	procLoadImage     = user32.NewProc("LoadImageW")
	procFlashWindowEx = user32.NewProc("FlashWindowEx")
	procSetForeground = user32.NewProc("SetForegroundWindow")
	procGetModule     = kernel32.NewProc("GetModuleHandleW")
)

const (
	wmTray             = 0x8000 + 1 // WM_APP + 1
	nimAdd             = 0
	nimModify          = 1
	nimDelete          = 2
	nifMessage         = 0x1
	nifIcon            = 0x2
	nifTip             = 0x4
	nifInfo            = 0x10
	niifUser           = 0x4
	niifLargeIcon      = 0x20
	ninBalloonClick    = 0x405
	wmLButtonUp        = 0x202
	flashwAll          = 0x3
	flashwTimerNoFG    = 0xC
	imageIcon          = 1
	lrDefaultSizeShare = 0x40 | 0x8000
)

type notifyIconData struct {
	CbSize           uint32
	HWnd             uintptr
	UID              uint32
	UFlags           uint32
	UCallbackMessage uint32
	HIcon            uintptr
	SzTip            [128]uint16
	DwState          uint32
	DwStateMask      uint32
	SzInfo           [256]uint16
	UVersion         uint32
	SzInfoTitle      [64]uint16
	DwInfoFlags      uint32
	GuidItem         [16]byte
	HBalloonIcon     uintptr
}

type flashInfo struct {
	CbSize    uint32
	Hwnd      uintptr
	DwFlags   uint32
	UCount    uint32
	DwTimeout uint32
}

var tray struct {
	sync.Mutex
	hwnd uintptr
	icon uintptr
}

func copyUTF16(dst []uint16, s string) {
	u, _ := syscall.UTF16FromString(s)
	if len(u) > len(dst) {
		u = append(u[:len(dst)-1], 0)
	}
	copy(dst, u)
}

func (n *notifyIconData) base() {
	n.CbSize = uint32(unsafe.Sizeof(*n))
	n.HWnd = tray.hwnd
	n.UID = 1
}

// trayStart puts KorIoT's icon in the notification area.
func trayStart(hwnd uintptr) {
	tray.Lock()
	defer tray.Unlock()
	tray.hwnd = hwnd
	mod, _, _ := procGetModule.Call(0)
	tray.icon, _, _ = procLoadImage.Call(mod, 2, imageIcon, 0, 0, lrDefaultSizeShare) // resource 2: the app icon
	var n notifyIconData
	n.base()
	n.UFlags = nifMessage | nifIcon | nifTip
	n.UCallbackMessage = wmTray
	n.HIcon = tray.icon
	copyUTF16(n.SzTip[:], "KorIoT")
	procShellNotify.Call(nimAdd, uintptr(unsafe.Pointer(&n)))
}

func trayStop() {
	tray.Lock()
	defer tray.Unlock()
	if tray.hwnd == 0 {
		return
	}
	var n notifyIconData
	n.base()
	procShellNotify.Call(nimDelete, uintptr(unsafe.Pointer(&n)))
	tray.hwnd = 0
}

// notify shows a Windows notification and blinks the taskbar button.
func notify(title, body string) {
	tray.Lock()
	defer tray.Unlock()
	if tray.hwnd == 0 {
		return
	}
	var n notifyIconData
	n.base()
	n.UFlags = nifInfo
	copyUTF16(n.SzInfoTitle[:], title)
	copyUTF16(n.SzInfo[:], body)
	n.DwInfoFlags = niifUser | niifLargeIcon
	n.HBalloonIcon = tray.icon
	procShellNotify.Call(nimModify, uintptr(unsafe.Pointer(&n)))
	fi := flashInfo{Hwnd: tray.hwnd, DwFlags: flashwAll | flashwTimerNoFG}
	fi.CbSize = uint32(unsafe.Sizeof(fi))
	procFlashWindowEx.Call(uintptr(unsafe.Pointer(&fi)))
}

// trayMessage handles clicks on the notification or the icon: show the window.
func trayMessage(hwnd, msg, lp uintptr) bool {
	if msg != wmTray {
		return false
	}
	if lp == ninBalloonClick || lp == wmLButtonUp {
		procShowWindow.Call(hwnd, swRestore)
		procSetForeground.Call(hwnd)
	}
	return true
}
