// Package verbose keeps a detailed, bounded record of what this KorIoT is
// doing, in three streams, for the diagnostics panel and the log captures:
//
//   - Broker: the message bus. Connections, logins, subscriptions and every
//     message in and out (topic, size, retained; never the content, which is
//     sealed anyway, nor passwords).
//   - Process: what the app decides and does inside: hosting, direct
//     control, the Wi-Fi checks, permissions, requests waiting for the owner.
//   - Hub: the link between a phone and its hub: each request, its answer
//     and how long it took, the live event stream, and what phones ask a hub.
//
// Recording is cheap (the last 1500 lines of each stream) and can be turned
// off and on; the panel downloads the streams as a zip of three files.
package verbose

import (
	"archive/zip"
	"fmt"
	"io"
	"sync"
	"time"
)

// The streams.
const (
	Broker  = "broker"
	Process = "process"
	Hub     = "hub"
)

// Streams lists them in the order the panel shows them.
var Streams = []string{Broker, Process, Hub}

// Line is one recorded line.
type Line struct {
	Seq    int64  `json:"seq"`
	Time   int64  `json:"t"` // unix milliseconds
	Stream string `json:"stream"`
	Level  string `json:"level"` // info, warn, error
	Text   string `json:"text"`
}

const keep = 1500

var (
	mu    sync.Mutex
	seq   int64
	rings = map[string][]Line{}
	off   bool
)

// SetEnabled turns recording on or off (what was recorded stays).
func SetEnabled(on bool) {
	mu.Lock()
	off = !on
	mu.Unlock()
}

// Enabled reports whether lines are being recorded.
func Enabled() bool {
	mu.Lock()
	defer mu.Unlock()
	return !off
}

func add(stream, level, f string, a ...any) {
	mu.Lock()
	o := off
	mu.Unlock()
	if o {
		return
	}
	text := f
	if len(a) > 0 {
		text = fmt.Sprintf(f, a...)
	}
	mu.Lock()
	seq++
	r := append(rings[stream], Line{Seq: seq, Time: time.Now().UnixMilli(), Stream: stream, Level: level, Text: text})
	if len(r) > keep {
		r = append([]Line(nil), r[len(r)-keep:]...)
	}
	rings[stream] = r
	mu.Unlock()
}

// Logf records an ordinary line.
func Logf(stream, f string, a ...any) { add(stream, "info", f, a...) }

// Warnf records something that went wrong but may recover.
func Warnf(stream, f string, a ...any) { add(stream, "warn", f, a...) }

// Errorf records a failure.
func Errorf(stream, f string, a ...any) { add(stream, "error", f, a...) }

// Since returns the lines of a stream ("" = all) after seq, oldest first.
func Since(stream string, after int64) []Line {
	mu.Lock()
	defer mu.Unlock()
	var out []Line
	for _, s := range Streams {
		if stream != "" && s != stream {
			continue
		}
		for _, l := range rings[s] {
			if l.Seq > after {
				out = append(out, l)
			}
		}
	}
	if stream == "" { // interleave by time
		for i := 1; i < len(out); i++ {
			for j := i; j > 0 && out[j].Seq < out[j-1].Seq; j-- {
				out[j], out[j-1] = out[j-1], out[j]
			}
		}
	}
	return out
}

// Clear empties a stream ("" = all).
func Clear(stream string) {
	mu.Lock()
	defer mu.Unlock()
	for _, s := range Streams {
		if stream == "" || s == stream {
			rings[s] = nil
		}
	}
}

// Text renders lines as plain text, one per line.
func Text(ls []Line) string {
	var b []byte
	for _, l := range ls {
		b = append(b, time.UnixMilli(l.Time).Format("15:04:05.000")...)
		b = append(b, ' ')
		b = append(b, fmt.Sprintf("%-7s %-5s ", l.Stream, l.Level)...)
		b = append(b, l.Text...)
		b = append(b, '\n')
	}
	return string(b)
}

// Zip writes the three streams as broker.log, process.log and hub.log.
func Zip(w io.Writer, header string) error {
	z := zip.NewWriter(w)
	for _, st := range Streams {
		f, err := z.Create(st + ".log")
		if err != nil {
			return err
		}
		io.WriteString(f, header)
		io.WriteString(f, Text(Since(st, 0)))
	}
	return z.Close()
}
