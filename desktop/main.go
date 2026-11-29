// KorIoT desktop. Today it hosts one section, the Lab: a one-window recipe
// that sets up an Android emulator, intercepts vendor IoT apps and produces
// capture reports for plugin creation.
package main

import (
	"embed"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"

	"github.com/jose00735/koriot/desktop/internal/labapp"
	"github.com/jose00735/koriot/desktop/internal/web"
)

//go:embed ui
var uiFiles embed.FS

var version = "0.3.0"

func main() {
	browser := flag.Bool("browser", false, "serve the UI and print its URL instead of opening a window")
	addr := flag.String("addr", "127.0.0.1:0", "listen address (keep it on 127.0.0.1)")
	nativeFrame := flag.Bool("native-frame", false, "keep the Windows title bar and border (by default only the Mavericks window chrome shows)")
	flag.Parse()

	paths := labapp.DefaultPaths()
	if err := os.MkdirAll(paths.Root, 0o755); err == nil {
		if f, err := os.OpenFile(filepath.Join(paths.Root, "koriot-lab.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
			log.SetOutput(f)
		}
	}
	eng, err := labapp.NewEngine(paths)
	if err != nil {
		fatal("KorIoT Lab could not start", err)
	}
	ui, _ := fs.Sub(uiFiles, "ui")
	srv := web.New(eng, ui)
	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		fatal("KorIoT Lab could not open its local port", err)
	}
	go http.Serve(ln, srv)
	url := fmt.Sprintf("http://%s/?t=%s", ln.Addr().String(), srv.Token())
	log.Printf("KorIoT %s listening on %s", version, ln.Addr())
	eng.Log("vm", "info", "KorIoT Lab "+version+" · lab folder "+paths.Root)

	if *browser || !openWindow(url, paths.Root, *nativeFrame || os.Getenv("KORIOT_NATIVE_FRAME") == "1") {
		fmt.Println("KorIoT Lab is running at:", url)
		fmt.Println("Press Ctrl+C to quit.")
		select {}
	}
	eng.Shutdown()
}
