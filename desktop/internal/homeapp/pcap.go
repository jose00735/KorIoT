package homeapp

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"time"
)

// SavePCAP saves the active hub's packets (the recording, or the recent ones)
// as a pcap file in the user's Downloads folder.
func (m *Manager) SavePCAP(recorded bool) (string, int, error) {
	q := "?recorded=0"
	if recorded {
		q = "?recorded=1"
	}
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/net/pcap"+q, nil))
	if rec.Code != http.StatusOK {
		return "", 0, errors.New("the hub could not hand over its packets: " + http.StatusText(rec.Code))
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", 0, err
	}
	dir := filepath.Join(home, "Downloads")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", 0, err
	}
	path := filepath.Join(dir, "koriot-"+time.Now().Format("20060102-150405")+".pcap")
	if err := os.WriteFile(path, rec.Body.Bytes(), 0o644); err != nil {
		return "", 0, err
	}
	return path, rec.Body.Len(), nil
}
