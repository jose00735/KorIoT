package homeapp

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"time"

	"github.com/jose00735/koriot/core/identity"
	"github.com/jose00735/koriot/core/verbose"
)

// The verbose panel (Hubs › Verbose on the PC; Volume up, down, up on
// phones): the three streams of core/verbose, turned off and on, downloaded
// as a zip of three files. A family member's zip is sealed to the hub, like
// Capture Logs.

type verboseSettings struct {
	Off bool `json:"off"`
}

func (m *Manager) verbosePath() string { return filepath.Join(m.dir, "verbose.json") }

func (m *Manager) loadVerbose() {
	var v verboseSettings
	if b, err := os.ReadFile(m.verbosePath()); err == nil {
		json.Unmarshal(b, &v)
	}
	verbose.SetEnabled(!v.Off)
}

// verboseZip is the three streams, with a header saying whose they are.
func (m *Manager) verboseZip() []byte {
	ds := m.snapshot()
	head := fmt.Sprintf("KorIoT verbose log\napp %s · %s/%s · this device %s (%s)\nactive hub %s · recording %v\nsaved %s\n\n",
		appVersion(), runtime.GOOS, runtime.GOARCH, localName(), ds.LocalID, ds.Active, verbose.Enabled(), time.Now().Format(time.RFC3339))
	var buf bytes.Buffer
	verbose.Zip(&buf, head)
	return buf.Bytes()
}

func appVersion() string {
	if v := os.Getenv("KORIOT_VERSION"); v != "" {
		return v
	}
	return "?"
}

func (m *Manager) verboseRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /verbose", func(w http.ResponseWriter, r *http.Request) {
		after, _ := strconv.ParseInt(r.URL.Query().Get("since"), 10, 64)
		ls := verbose.Since(r.URL.Query().Get("stream"), after)
		if ls == nil {
			ls = []verbose.Line{}
		}
		if len(ls) > 800 {
			ls = ls[len(ls)-800:]
		}
		writeJSON(w, map[string]any{"enabled": verbose.Enabled(), "lines": ls})
	})
	mux.HandleFunc("PUT /verbose", func(w http.ResponseWriter, r *http.Request) {
		var b struct {
			Enabled bool `json:"enabled"`
		}
		if err := decode(r, &b); err != nil {
			fail(w, err)
			return
		}
		data, _ := json.Marshal(verboseSettings{Off: !b.Enabled})
		os.WriteFile(m.verbosePath(), data, 0o600)
		if b.Enabled {
			verbose.SetEnabled(true)
			verbose.Logf(verbose.Process, "verbose recording turned on")
		} else {
			verbose.Logf(verbose.Process, "verbose recording turned off")
			verbose.SetEnabled(false)
		}
		writeJSON(w, map[string]bool{"enabled": verbose.Enabled()})
	})
	mux.HandleFunc("POST /verbose/clear", func(w http.ResponseWriter, r *http.Request) {
		var b struct{ Stream string }
		decode(r, &b)
		verbose.Clear(b.Stream)
		writeJSON(w, map[string]bool{"ok": true})
	})
	// the zip: plain on hubs, sealed to the hub on a family member's phone
	mux.HandleFunc("POST /verbose/zip", func(w http.ResponseWriter, r *http.Request) {
		z := m.verboseZip()
		now := time.Now()
		rem, member := m.activeMember()
		if !member {
			writeJSON(w, map[string]any{"name": "koriot-verbose-" + now.Format("2006-01-02-1504") + ".zip", "b64": base64.StdEncoding.EncodeToString(z)})
			return
		}
		if len(rem.HubKey) == 0 {
			fail(w, errors.New("this app isn't joined to a home whose hub can read logs: join with a new invite first"))
			return
		}
		sealed, err := identity.Seal(rem.HubKey, z)
		if err != nil {
			fail(w, err)
			return
		}
		f := LogFile{Kind: "verbose/1", Hub: rem.ID, Person: rem.Person, Time: now.Unix(), Sealed: sealed}
		data, _ := json.Marshal(f)
		writeJSON(w, map[string]any{"name": "koriot-verbose-" + now.Format("2006-01-02-1504") + ".korlog", "b64": base64.StdEncoding.EncodeToString(data), "sealed": true})
	})
}
