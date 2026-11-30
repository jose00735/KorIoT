//go:build windows

package main

import (
	"os"
	"path/filepath"
	"syscall"
	"unsafe"

	webview2 "github.com/jchv/go-webview2"
)

var (
	user32            = syscall.NewLazyDLL("user32.dll")
	dwmapi            = syscall.NewLazyDLL("dwmapi.dll")
	procShowWindow    = user32.NewProc("ShowWindow")
	procIsZoomed      = user32.NewProc("IsZoomed")
	procReleaseCap    = user32.NewProc("ReleaseCapture")
	procSendMessage   = user32.NewProc("SendMessageW")
	procSetWindowLong = user32.NewProc("SetWindowLongPtrW")
	procCallWndProc   = user32.NewProc("CallWindowProcW")
	procSetWindowPos  = user32.NewProc("SetWindowPos")
	procMonFromWnd    = user32.NewProc("MonitorFromWindow")
	procGetMonInfo    = user32.NewProc("GetMonitorInfoW")
	procMessageBox    = user32.NewProc("MessageBoxW")
	procDwmExtend     = dwmapi.NewProc("DwmExtendFrameIntoClientArea")
)

const (
	swMaximize      = 3
	swMinimize      = 6
	swRestore       = 9
	wmNCCalcSize    = 0x0083
	wmNCLButtonDown = 0x00A1
	htCaption       = 2
	gwlpWndProc     = ^uintptr(3) // -4
	swpFrameChanged = 0x0020
	swpNoMove       = 0x0002
	swpNoSize       = 0x0001
	swpNoZOrder     = 0x0004
	monitorNearest  = 2
)

type rect struct{ Left, Top, Right, Bottom int32 }

type monitorInfo struct {
	Size    uint32
	Monitor rect
	Work    rect
	Flags   uint32
}

// Resize edges the page can start (Win32 hit-test codes).
var hitCodes = map[string]uintptr{"l": 10, "r": 11, "t": 12, "tl": 13, "tr": 14, "b": 15, "bl": 16, "br": 17}

var origWndProc uintptr

// framelessProc removes the Windows title bar and border (the page draws the
// Mavericks window instead) while keeping the real window styles, so snapping,
// the shadow, minimize/maximize animations and Windows 11 rounded corners stay.
func framelessProc(hwnd, msg, wp, lp uintptr) uintptr {
	if trayMessage(hwnd, msg, lp) {
		return 0
	}
	if msg == wmNCCalcSize && wp != 0 {
		if z, _, _ := procIsZoomed.Call(hwnd); z != 0 {
			// A maximized window would overflow the screen by its invisible frame:
			// clamp the client area to the monitor's work area (keeps the taskbar visible).
			mon, _, _ := procMonFromWnd.Call(hwnd, monitorNearest)
			mi := monitorInfo{Size: uint32(unsafe.Sizeof(monitorInfo{}))}
			if ok, _, _ := procGetMonInfo.Call(mon, uintptr(unsafe.Pointer(&mi))); ok != 0 {
				*(*rect)(unsafe.Add(nil, lp)) = mi.Work // NCCALCSIZE_PARAMS.rgrc[0]
			}
		}
		return 0
	}
	r, _, _ := procCallWndProc.Call(origWndProc, hwnd, msg, wp, lp)
	return r
}

// openWindow shows the UI in a native WebView2 window and blocks until it closes.
// By default the window is frameless: the Mavericks traffic lights are its only
// close/minimize/zoom controls. nativeFrame keeps the Windows title bar.
func openWindow(url, dataRoot string, nativeFrame bool) bool {
	// Smooth animations: use the GPU even on drivers Edge is unsure about, and
	// rasterize on it (the sheets, the console and the terminal slide on
	// their own GPU layers).
	if os.Getenv("WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS") == "" {
		os.Setenv("WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS", "--ignore-gpu-blocklist --enable-gpu-rasterization --enable-zero-copy")
	}
	w := webview2.NewWithOptions(webview2.WebViewOptions{
		Debug:     false,
		AutoFocus: true,
		DataPath:  filepath.Join(dataRoot, "webview"),
		WindowOptions: webview2.WindowOptions{
			Title: "KorIoT", Width: 1400, Height: 900, Center: true,
			IconId: 2, // resource 2 = icon group (1 is the manifest)
		},
	})
	if w == nil {
		messageBox("KorIoT needs the Microsoft Edge WebView2 Runtime.\n\nInstall it from https://go.microsoft.com/fwlink/p/?LinkId=2124703 and start KorIoT again.\n\nUntil then, KorIoT will open in your browser.")
		return false
	}
	defer w.Destroy()
	hwnd := uintptr(w.Window())
	w.SetSize(1080, 720, webview2.HintMin)

	// Bound functions run inside a WebView2 event; anything that starts a modal
	// Win32 loop (move/size) is deferred to the message loop with Dispatch.
	w.Bind("koriotWindow", func(action string) {
		w.Dispatch(func() {
			switch action {
			case "close":
				w.Terminate()
			case "minimize":
				procShowWindow.Call(hwnd, swMinimize)
			case "zoom":
				if z, _, _ := procIsZoomed.Call(hwnd); z != 0 {
					procShowWindow.Call(hwnd, swRestore)
				} else {
					procShowWindow.Call(hwnd, swMaximize)
				}
			}
		})
	})
	if !nativeFrame {
		w.Bind("koriotDrag", func() {
			w.Dispatch(func() {
				procReleaseCap.Call()
				procSendMessage.Call(hwnd, wmNCLButtonDown, htCaption, 0)
			})
		})
		w.Bind("koriotResize", func(edge string) {
			code, ok := hitCodes[edge]
			if !ok {
				return
			}
			w.Dispatch(func() {
				procReleaseCap.Call()
				procSendMessage.Call(hwnd, wmNCLButtonDown, code, 0)
			})
		})
		w.Init("window.koriotFrameless = true;")
		origWndProc, _, _ = procSetWindowLong.Call(hwnd, gwlpWndProc, syscall.NewCallback(framelessProc))
		margins := [4]int32{1, 1, 1, 1} // keeps the DWM drop shadow
		procDwmExtend.Call(hwnd, uintptr(unsafe.Pointer(&margins)))
		procSetWindowPos.Call(hwnd, 0, 0, 0, 0, 0, swpFrameChanged|swpNoMove|swpNoSize|swpNoZOrder)
	}
	trayStart(hwnd)
	defer trayStop()
	w.Navigate(url)
	w.Run()
	return true
}

func messageBox(text string) {
	t, _ := syscall.UTF16PtrFromString(text)
	c, _ := syscall.UTF16PtrFromString("KorIoT")
	procMessageBox.Call(0, uintptr(unsafe.Pointer(t)), uintptr(unsafe.Pointer(c)), 0x40)
}

func fatal(msg string, err error) {
	messageBox(msg + ":\n\n" + err.Error())
	panic(err)
}
