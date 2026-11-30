// KorIoT desktop: one Mavericks window with two sections. Home runs the
// KorIoT hub on this PC (or controls the one on the Raspberry Pi) with
// dashboards for every device; the Lab sets up an Android emulator,
// intercepts vendor IoT apps and produces capture reports for plugins.
package main

import (
	"flag"
	"fmt"
	kui "github.com/jose00735/koriot/desktop/ui"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"

	"github.com/jose00735/koriot/core/people"
	"github.com/jose00735/koriot/desktop/internal/homeapp"
	"github.com/jose00735/koriot/desktop/internal/labapp"
	"github.com/jose00735/koriot/desktop/internal/web"
)

var version = "0.20.1"

func main() {
	browser := flag.Bool("browser", false, "serve the UI and print its URL instead of opening a window")
	addr := flag.String("addr", "127.0.0.1:0", "listen address (keep it on 127.0.0.1)")
	nativeFrame := flag.Bool("native-frame", false, "keep the Windows title bar and border (by default only the Mavericks window chrome shows)")
	flag.Parse()

	os.Setenv("KORIOT_VERSION", version)
	paths := labapp.DefaultPaths()
	if err := os.MkdirAll(paths.Root, 0o755); err == nil {
		if f, err := os.OpenFile(filepath.Join(paths.Root, "koriot-lab.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
			log.SetOutput(f)
		}
	}
	eng, err := labapp.NewEngine(paths)
	if err != nil {
		fatal("KorIoT could not start", err)
	}
	home, err := homeapp.New(filepath.Join(filepath.Dir(paths.Root), "home"), eng)
	if err != nil {
		fatal("KorIoT could not start its hub", err)
	}
	eng.AddStages(home.PiStages()...)
	// requests waiting for the owner: a Windows notification and a blinking
	// taskbar button, even with the window minimized
	home.WatchApprovals(func(a people.Approval) {
		notify(a.Name+" asks to "+homeapp.ApprovalText(a), "Open KorIoT to allow or deny it (it expires in 2 minutes).")
	})
	srv := web.New(eng, home, kui.FS)
	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		fatal("KorIoT could not open its local port", err)
	}
	go http.Serve(ln, srv)
	url := fmt.Sprintf("http://%s/?t=%s", ln.Addr().String(), srv.Token())
	log.Printf("KorIoT %s listening on %s", version, ln.Addr())
	eng.Log("vm", "info", "KorIoT "+version+" · lab folder "+paths.Root)

	if *browser || !openWindow(url, paths.Root, *nativeFrame || os.Getenv("KORIOT_NATIVE_FRAME") == "1") {
		fmt.Println("KorIoT is running at:", url)
		fmt.Println("Press Ctrl+C to quit.")
		select {}
	}
	home.Stop()
	eng.Shutdown()
}
