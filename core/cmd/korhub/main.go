// korhub is the headless KorIoT hub: the core with its HTTP API and no window.
// It is what runs on the Raspberry Pi (deployed from the PC app) and can also
// run on any Linux or Windows machine.
//
//	korhub [-data DIR] [-addr :8737] [-name NAME]   run the hub
//	korhub pair [-data DIR] [-addr :8737]           print the pairing link
package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	keys "github.com/jose00735/koriot/core/identity"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/jose00735/koriot/core/actlog"
	"github.com/jose00735/koriot/core/api"
	"github.com/jose00735/koriot/core/bus"
	"github.com/jose00735/koriot/core/hub"
	"github.com/jose00735/koriot/core/people"
	"github.com/jose00735/koriot/core/plugin"
	"github.com/jose00735/koriot/core/wifinet"
	"github.com/jose00735/koriot/plugins"
)

// DefaultPort is the hub API port.
const DefaultPort = 8737

type identity struct {
	ID    string `json:"id"`
	Token string `json:"token"`
	Name  string `json:"name"`
}

func defaultData() string {
	if runtime.GOOS == "windows" {
		return filepath.Join(os.Getenv("LOCALAPPDATA"), "KorIoT", "hub")
	}
	if os.Geteuid() == 0 {
		return "/var/lib/koriot"
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "share", "koriot")
}

func loadIdentity(dir, name string) (identity, error) {
	p := filepath.Join(dir, "hub.json")
	var id identity
	if data, err := os.ReadFile(p); err == nil {
		if err := json.Unmarshal(data, &id); err != nil {
			return id, err
		}
		if name != "" && name != id.Name {
			id.Name = name
		} else {
			return id, nil
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return id, err
	}
	if id.ID == "" {
		b := make([]byte, 24)
		rand.Read(b)
		id.ID = "hub-" + hex.EncodeToString(b[:4])
		id.Token = hex.EncodeToString(b[4:])
	}
	if id.Name == "" {
		id.Name = name
	}
	if id.Name == "" {
		h, _ := os.Hostname()
		id.Name = h
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return id, err
	}
	data, _ := json.MarshalIndent(id, "", "  ")
	return id, os.WriteFile(p, data, 0o600)
}

func lanIP() string {
	c, err := net.Dial("udp4", "192.0.2.1:9") // no packet is sent; picks the outgoing interface
	if err == nil {
		defer c.Close()
		return c.LocalAddr().(*net.UDPAddr).IP.String()
	}
	return "127.0.0.1"
}

func pairLink(id identity, addr string) string {
	host, port, err := net.SplitHostPort(addr)
	if err != nil || host == "" || host == "0.0.0.0" || host == "::" {
		host = lanIP()
	}
	if port == "" {
		port = fmt.Sprint(DefaultPort)
	}
	q := url.Values{"hub": {id.ID}, "name": {id.Name}, "addr": {net.JoinHostPort(host, port)}, "secret": {id.Token}}
	return "koriot://pair?" + q.Encode()
}

func main() {
	pair := len(os.Args) > 1 && os.Args[1] == "pair"
	args := os.Args[1:]
	if pair {
		args = args[1:]
	}
	fs := flag.NewFlagSet("korhub", flag.ExitOnError)
	data := fs.String("data", defaultData(), "data folder (config, history, identity)")
	addr := fs.String("addr", fmt.Sprintf(":%d", DefaultPort), "listen address")
	name := fs.String("name", "", "hub name shown in the apps")
	fs.Parse(args)

	id, err := loadIdentity(*data, *name)
	if err != nil {
		log.Fatalf("identity: %v", err)
	}
	if pair {
		fmt.Println(pairLink(id, *addr))
		return
	}

	ms, errs := plugin.LoadFS(plugins.FS, "built-in")
	extra, errs2 := plugin.LoadDir(filepath.Join(*data, "plugins"))
	for k, v := range extra {
		ms[k] = v // installed plugins override built-in ones
	}
	for _, e := range append(errs, errs2...) {
		if !strings.Contains(e.Error(), "no such file") {
			log.Printf("plugin: %v", e)
		}
	}
	h, err := hub.New(hub.Options{DataDir: *data, Plugins: ms, ID: id.ID, Name: id.Name, Role: "leader", WiFi: wifinet.Current,
		Logf: func(f string, a ...any) { log.Printf(f, a...) }})
	if err != nil {
		log.Fatalf("hub: %v", err)
	}
	h.Start()
	mux := http.NewServeMux()
	ppl, err := people.Open(*data)
	if err != nil {
		log.Fatalf("people: %v", err)
	}
	alog, err := actlog.Open(filepath.Join(*data, "activity.jsonl"))
	if err != nil {
		log.Printf("activity log: %v", err)
	}
	guard := &people.Guard{H: h, People: ppl, Log: alog}
	stopGuard := make(chan struct{})
	go guard.Watch(stopGuard)
	hb := &bus.HubBus{H: h, People: ppl, Guard: guard, Token: id.Token, Dir: *data}
	if err := hb.Start(); err != nil {
		log.Printf("bus: %v", err)
		hb = nil
	}
	_, port, _ := net.SplitHostPort(*addr)
	hk, err := keys.LoadOrCreate(filepath.Join(*data, "hub-key.json"))
	if err != nil {
		log.Fatalf("hub key: %v", err)
	}
	srv := &api.Server{H: h, Token: id.Token, People: ppl, Guard: guard, Log: alog,
		JoinAddr: func() string { return net.JoinHostPort(lanIP(), port) },
		Bus:      func() *bus.HubBus { return hb },
		HubKey:   hk.Public}
	mux.Handle("/api/", http.StripPrefix("/api", srv.Handler()))
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "KorIoT hub %s (%s) %s. Open it from the KorIoT app.\n", id.Name, id.ID, hub.Version)
	})
	hs := &http.Server{Addr: *addr, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		log.Printf("KorIoT hub %s %s listening on %s (%d plugins, data in %s)", id.Name, hub.Version, *addr, len(ms), *data)
		log.Printf("pair the apps with: korhub pair")
		if err := hs.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("listen: %v", err)
		}
	}()
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	<-sig
	log.Printf("stopping: saving history")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	hs.Shutdown(ctx)
	h.Stop()
}
