//go:build windows

package main

import (
	"path/filepath"
	"syscall"
	"unsafe"

	webview2 "github.com/jchv/go-webview2"
)

var (
	user32           = syscall.NewLazyDLL("user32.dll")
	procShowWindow   = user32.NewProc("ShowWindow")
	procIsZoomed     = user32.NewProc("IsZoomed")
	procReleaseCap   = user32.NewProc("ReleaseCapture")
	procSendMessage  = user32.NewProc("SendMessageW")
	procGetWindowLng = user32.NewProc("GetWindowLongPtrW")
	procSetWindowLng = user32.NewProc("SetWindowLongPtrW")
	procSetWindowPos = user32.NewProc("SetWindowPos")
	procMessageBox   = user32.NewProc("MessageBoxW")
)

const (
	swMaximize      = 3
	swMinimize      = 6
	swRestore       = 9
	wmNCLButtonDown = 0x00A1
	htCaption       = 2
	gwlStyle        = ^uintptr(15) // -16
	wsCaption       = 0x00C00000
	swpFrameChanged = 0x0020
	swpNoMove       = 0x0002
	swpNoSize       = 0x0001
	swpNoZOrder     = 0x0004
)

// openWindow shows the UI in a native WebView2 window and blocks until it closes.
// The Mavericks traffic lights drive the real window; with macFrame the Windows
// title bar is removed so only the Mavericks chrome shows (drag by the toolbar).
func openWindow(url, dataRoot string, macFrame bool) bool {
	w := webview2.NewWithOptions(webview2.WebViewOptions{
		Debug:     false,
		AutoFocus: true,
		DataPath:  filepath.Join(dataRoot, "webview"),
		WindowOptions: webview2.WindowOptions{
			Title: "KorIoT Lab", Width: 1400, Height: 900, IconId: 2, Center: true, // resource 2 = icon group (1 is the manifest)
		},
	})
	if w == nil {
		messageBox("KorIoT Lab needs the Microsoft Edge WebView2 Runtime.\n\nInstall it from https://go.microsoft.com/fwlink/p/?LinkId=2124703 and start KorIoT Lab again.\n\nUntil then, KorIoT Lab will open in your browser.")
		return false
	}
	defer w.Destroy()
	hwnd := uintptr(w.Window())
	w.SetSize(1150, 760, webview2.HintMin)

	w.Bind("koriotWindow", func(action string) {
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
	if macFrame {
		style, _, _ := procGetWindowLng.Call(hwnd, gwlStyle)
		procSetWindowLng.Call(hwnd, gwlStyle, style&^wsCaption)
		procSetWindowPos.Call(hwnd, 0, 0, 0, 0, 0, swpFrameChanged|swpNoMove|swpNoSize|swpNoZOrder)
		w.Bind("koriotDrag", func() {
			procReleaseCap.Call()
			procSendMessage.Call(hwnd, wmNCLButtonDown, htCaption, 0)
		})
	}
	w.Navigate(url)
	w.Run()
	return true
}

func messageBox(text string) {
	t, _ := syscall.UTF16PtrFromString(text)
	c, _ := syscall.UTF16PtrFromString("KorIoT Lab")
	procMessageBox.Call(0, uintptr(unsafe.Pointer(t)), uintptr(unsafe.Pointer(c)), 0x40)
}

func fatal(msg string, err error) {
	messageBox(msg + ":\n\n" + err.Error())
	panic(err)
}
