// korphone is KorIoT inside the Android app: the same Home (devices,
// energy, automations, hubs, vendor accounts) and the same Mavericks skin as
// the Windows app, without the Lab. The app's foreground service starts it;
// the app's WebView shows it.
//
// The phone keeps its own hub (it controls devices on the Wi-Fi directly)
// and, once paired with the PC's hub, works through it while the PC is on
// and keeps a copy of its configuration to take over when it isn't.
//
//	korphone -data DIR -addr 127.0.0.1:8710 -token T [-dns 192.168.1.1:53]
package main

import (
	"context"
	"flag"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/jose00735/koriot/desktop/internal/homeapp"
	"github.com/jose00735/koriot/desktop/internal/web"
	kui "github.com/jose00735/koriot/desktop/ui"
)

// version is set by the Android build (-X main.version).
var version = "dev"

func main() {
	os.Setenv("KORIOT_VERSION", "android "+version)
	data := flag.String("data", "", "data folder (the app's private files)")
	addr := flag.String("addr", "127.0.0.1:8710", "where the app's WebView connects")
	token := flag.String("token", "", "session token chosen by the app")
	dns := flag.String("dns", "", "DNS servers from Android, comma separated (ip or ip:port)")
	shell := flag.String("shell", "phone", "which app this is: phone, or pc to try the PC's interface (development)")
	flag.Parse()
	if *data == "" {
		log.Fatal("-data is required")
	}
	os.MkdirAll(*data, 0o700)
	if *dns != "" {
		useDNS(strings.Split(*dns, ","))
	}
	if *shell == "pc" {
		os.Setenv("KORIOT_SHELL", "pcdev")
	} else {
		os.Setenv("KORIOT_SHELL", "phone")
	}
	home, err := homeapp.New(filepath.Join(*data, "home"), nil)
	if err != nil {
		log.Fatal(err)
	}
	srv := web.New(nil, home, kui.FS)
	srv.SetToken(*token)
	hs := &http.Server{Addr: *addr, Handler: srv, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		if err := hs.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatal(err)
		}
	}()
	log.Printf("korphone on %s", *addr)
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	<-sig
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	hs.Shutdown(ctx)
	home.Stop()
}

// useDNS points Go's resolver at Android's DNS servers: Android has no
// /etc/resolv.conf, and Go built without cgo would otherwise ask 127.0.0.1.
func useDNS(servers []string) {
	var list []string
	for _, s := range servers {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if _, _, err := net.SplitHostPort(s); err != nil {
			s = net.JoinHostPort(strings.Trim(s, "[]"), "53")
		}
		list = append(list, s)
	}
	list = append(list, "1.1.1.1:53", "8.8.8.8:53")
	net.DefaultResolver = &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
		var d net.Dialer
		var last error
		for _, s := range list {
			c, err := d.DialContext(ctx, network, s)
			if err == nil {
				return c, nil
			}
			last = err
		}
		return nil, last
	}}
}
