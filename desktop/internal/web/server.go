// Package web serves the embedded UI and the lab's JSON/SSE API on 127.0.0.1.
package web

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jose00735/koriot/desktop/internal/homeapp"
	"github.com/jose00735/koriot/desktop/internal/labapp"
)

type Server struct {
	eng   *labapp.Engine
	home  *homeapp.Manager
	ui    fs.FS
	token string
	mux   *http.ServeMux
}

func New(eng *labapp.Engine, home *homeapp.Manager, ui fs.FS) *Server {
	b := make([]byte, 24)
	rand.Read(b)
	s := &Server{eng: eng, home: home, ui: ui, token: hex.EncodeToString(b), mux: http.NewServeMux()}
	s.routes()
	return s
}

// SetToken replaces the session token (the Android app chooses it and passes it in).
func (s *Server) SetToken(t string) {
	if len(t) >= 16 {
		s.token = t
	}
}

// Token must be passed once as ?t= in the start URL; it is then kept in a cookie.
func (s *Server) Token() string { return s.token }

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if t := r.URL.Query().Get("t"); t != "" && subtle.ConstantTimeCompare([]byte(t), []byte(s.token)) == 1 {
		http.SetCookie(w, &http.Cookie{Name: "koriot", Value: s.token, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode})
		http.Redirect(w, r, r.URL.Path, http.StatusFound)
		return
	}
	c, err := r.Cookie("koriot")
	if err != nil || subtle.ConstantTimeCompare([]byte(c.Value), []byte(s.token)) != 1 {
		http.Error(w, "KorIoT Lab: open the app window (this page needs its session token)", http.StatusUnauthorized)
		return
	}
	if r.Method != http.MethodGet && r.Header.Get("X-KorIoT") != "1" {
		http.Error(w, "missing X-KorIoT header", http.StatusForbidden)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	s.mux.ServeHTTP(w, r)
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, err error) {
	w.Header().Set("Content-Type", "application/json")
	code := http.StatusBadRequest
	if errors.Is(err, labapp.ErrBusy) {
		code = http.StatusConflict
	}
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
}

func decode(r *http.Request, v any) error {
	return json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(v)
}

func (s *Server) routes() {
	m := s.mux
	m.Handle("GET /", http.FileServer(http.FS(s.ui)))
	if s.home != nil {
		// one pattern per method: a method-less "/api/home/" would conflict with "GET /"
		homeH, deskH := http.StripPrefix("/api/home", s.home.Handler()), http.StripPrefix("/api/desk", s.home.DeskHandler())
		for _, meth := range []string{"GET", "POST", "PUT", "PATCH", "DELETE"} {
			m.Handle(meth+" /api/home/", homeH)
			m.Handle(meth+" /api/desk/", deskH)
		}
	}

	if s.eng == nil {
		s.phoneRoutes()
		return
	}

	m.HandleFunc("GET /api/state", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, s.eng.Snapshot())
	})

	m.HandleFunc("GET /api/events", func(w http.ResponseWriter, r *http.Request) {
		fl, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "streaming unsupported", 500)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Connection", "keep-alive")
		ch, cancel := s.eng.Bus().Subscribe()
		defer cancel()
		tick := time.NewTicker(15 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-r.Context().Done():
				return
			case ev := <-ch:
				data, _ := json.Marshal(ev)
				fmt.Fprintf(w, "data: %s\n\n", data)
				fl.Flush()
			case <-tick.C:
				fmt.Fprint(w, ": ping\n\n")
				fl.Flush()
			}
		}
	})

	m.HandleFunc("POST /api/run", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Stages []string `json:"stages"`
			Setup  bool     `json:"setup"`
			Force  bool     `json:"force"`
		}
		if err := decode(r, &req); err != nil {
			fail(w, err)
			return
		}
		ids := req.Stages
		if req.Setup {
			ids = labapp.SetupStages()
		}
		if err := s.eng.RunStages(ids, req.Force); err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, map[string]bool{"ok": true})
	})

	m.HandleFunc("POST /api/cancel", func(w http.ResponseWriter, r *http.Request) {
		s.eng.Cancel()
		writeJSON(w, map[string]bool{"ok": true})
	})

	m.HandleFunc("POST /api/prompt/{id}", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Answer string `json:"answer"`
		}
		if err := decode(r, &req); err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, map[string]bool{"ok": s.eng.Answer(r.PathValue("id"), req.Answer)})
	})

	m.HandleFunc("POST /api/upload", func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(64 << 20); err != nil {
			fail(w, err)
			return
		}
		dir, err := s.eng.UploadDir()
		if err != nil {
			fail(w, err)
			return
		}
		n := 0
		for _, fh := range r.MultipartForm.File["apk"] {
			name := filepath.Base(fh.Filename)
			if !strings.HasSuffix(strings.ToLower(name), ".apk") {
				continue
			}
			src, err := fh.Open()
			if err != nil {
				fail(w, err)
				return
			}
			dst, err := os.Create(filepath.Join(dir, name))
			if err != nil {
				src.Close()
				fail(w, err)
				return
			}
			_, err = io.Copy(dst, src)
			src.Close()
			dst.Close()
			if err != nil {
				fail(w, err)
				return
			}
			n++
		}
		if id := r.FormValue("prompt"); id != "" {
			s.eng.Answer(id, dir)
		}
		writeJSON(w, map[string]any{"dir": dir, "files": n})
	})

	m.HandleFunc("POST /api/settings", func(w http.ResponseWriter, r *http.Request) {
		var st labapp.Settings
		if err := decode(r, &st); err != nil {
			fail(w, err)
			return
		}
		s.eng.UpdateSettings(st)
		writeJSON(w, s.eng.Settings())
	})

	m.HandleFunc("POST /api/vm/{action}", func(w http.ResponseWriter, r *http.Request) {
		var err error
		switch r.PathValue("action") {
		case "on":
			err = s.eng.PowerOn()
		case "off":
			err = s.eng.PowerOff()
		case "jadx":
			err = s.eng.OpenInJadx()
		default:
			err = errors.New("unknown action")
		}
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, map[string]bool{"ok": true})
	})

	m.HandleFunc("GET /api/screen.png", func(w http.ResponseWriter, r *http.Request) {
		png, err := s.eng.Screenshot()
		if err != nil {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		w.Write(png)
	})

	m.HandleFunc("POST /api/capture/start", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Name    string `json:"name"`
			Package string `json:"package"`
			Source  string `json:"source"`
			Frida   bool   `json:"frida"`
		}
		if err := decode(r, &req); err != nil {
			fail(w, err)
			return
		}
		st, err := s.eng.StartCapture(req.Name, req.Package, req.Source, req.Frida)
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, st)
	})

	m.HandleFunc("POST /api/capture/stop", func(w http.ResponseWriter, r *http.Request) {
		st, err := s.eng.StopCapture()
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, st)
	})

	m.HandleFunc("POST /api/capture/stop-pull", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]bool{"stopped": s.eng.StopPhonePull()})
	})
	m.HandleFunc("POST /api/capture/tag", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Type, Device, Action, Kind, Note string
		}
		if err := decode(r, &req); err != nil {
			fail(w, err)
			return
		}
		if req.Type == "" {
			req.Type = "tag"
		}
		if err := s.eng.Tag(req.Type, req.Device, req.Action, req.Kind, req.Note); err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, map[string]bool{"ok": true})
	})

	m.HandleFunc("GET /api/phone", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, s.eng.Phone())
	})

	m.HandleFunc("POST /api/capture/pull-phone", func(w http.ResponseWriter, r *http.Request) {
		if err := s.eng.RetryPhoneLog(); err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, map[string]bool{"ok": true})
	})

	m.HandleFunc("GET /api/sessions", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, s.eng.Sessions())
	})

	m.HandleFunc("POST /api/report/{session}", func(w http.ResponseWriter, r *http.Request) {
		if err := s.eng.BuildReport(r.PathValue("session")); err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, map[string]bool{"ok": true})
	})

	m.HandleFunc("GET /api/report/{session}", func(w http.ResponseWriter, r *http.Request) {
		md, err := s.eng.ReadReport(r.PathValue("session"))
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, map[string]string{"markdown": md})
	})

	m.HandleFunc("POST /api/open", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			What    string `json:"what"` // captures, session, lab, cache
			Session string `json:"session"`
		}
		if err := decode(r, &req); err != nil {
			fail(w, err)
			return
		}
		p := s.eng.Paths()
		home, _ := os.UserHomeDir()
		target := map[string]string{"captures": p.Captures, "lab": p.Root, "cache": p.Cache, "downloads": filepath.Join(home, "Downloads")}[req.What]
		if req.What == "session" {
			if strings.ContainsAny(req.Session, `/\`) || strings.Contains(req.Session, "..") {
				fail(w, errors.New("bad session"))
				return
			}
			target = filepath.Join(p.Captures, req.Session)
		}
		if target == "" {
			fail(w, errors.New("unknown folder"))
			return
		}
		s.eng.OpenPath(target)
		writeJSON(w, map[string]bool{"ok": true})
	})

	m.HandleFunc("POST /api/open-url", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			URL string `json:"url"`
		}
		if err := decode(r, &req); err != nil || !strings.HasPrefix(req.URL, "https://") || strings.ContainsAny(req.URL, " \"'`") {
			fail(w, errors.New("only https links can be opened"))
			return
		}
		s.eng.OpenPath(req.URL)
		writeJSON(w, map[string]bool{"ok": true})
	})

	m.HandleFunc("POST /api/shell", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Cmd string `json:"cmd"`
		}
		if err := decode(r, &req); err != nil || strings.TrimSpace(req.Cmd) == "" {
			fail(w, errors.New("empty command"))
			return
		}
		s.eng.Log("shell", "cmd", "PS koriot-lab> "+req.Cmd)
		s.eng.Shell(req.Cmd)
		writeJSON(w, map[string]bool{"ok": true})
	})
}

// phoneRoutes serves the shell without the Lab (the Android app, the Pi's web
// page): an empty lab state that tells the UI which shell it is in, and an
// event stream that only keeps the connection alive (Home has its own).
func (s *Server) phoneRoutes() {
	shell := os.Getenv("KORIOT_SHELL")
	if shell == "" {
		shell = "phone"
	}
	if shell == "pcdev" { // korphone -shell pc: the PC's interface, for development
		shell = ""
	}
	s.mux.HandleFunc("GET /api/state", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"stages": []any{}, "running": "", "settings": map[string]any{}, "prompts": []any{},
			"procs": map[string]any{}, "vm": map[string]any{"state": "off"}, "capture": nil, "paths": map[string]any{},
			"flags": map[string]any{}, "os": "android", "logs": []any{}, "apps": []any{}, "shell": shell})
	})
	s.mux.HandleFunc("GET /api/events", func(w http.ResponseWriter, r *http.Request) {
		fl, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "streaming unsupported", 500)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		tick := time.NewTicker(20 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-r.Context().Done():
				return
			case <-tick.C:
				fmt.Fprint(w, ": ping\n\n")
				fl.Flush()
			}
		}
	})
}
