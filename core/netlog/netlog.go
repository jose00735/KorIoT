// Package netlog keeps what the hub says to devices and clouds, in two forms:
// traces (one readable line per instruction, with its decoded details) and
// packets (the bytes on the wire, which can be recorded and saved as a pcap
// file for Wireshark).
package netlog

import (
	"encoding/hex"
	"sync"
	"time"
)

// Trace is one readable step: a command, a frame to or from a device, a
// cloud request.
type Trace struct {
	Seq    uint64         `json:"seq"`
	Time   time.Time      `json:"time"`
	Dir    string         `json:"dir"`              // out, in, note
	Layer  string         `json:"layer"`            // command, device, cloud, discovery
	Device string         `json:"device,omitempty"` // KorIoT device id
	Name   string         `json:"name,omitempty"`   // device or vendor name
	Title  string         `json:"title"`
	Fields map[string]any `json:"fields,omitempty"` // decoded details, secrets masked
	Err    string         `json:"error,omitempty"`
}

// Packet is one chunk of bytes sent or received on a socket.
type Packet struct {
	Seq    uint64    `json:"seq"`
	Time   time.Time `json:"time"`
	Proto  string    `json:"proto"` // tcp, udp
	Dir    string    `json:"dir"`   // out, in
	Local  string    `json:"local"` // ip:port
	Remote string    `json:"remote"`
	Len    int       `json:"len"`
	Info   string    `json:"info,omitempty"` // what the bytes are, decoded where possible
	Device string    `json:"device,omitempty"`
	Hex    string    `json:"hex,omitempty"` // the first bytes, for display
	Data   []byte    `json:"-"`
}

const (
	keepTraces  = 2000
	keepPackets = 5000
	maxRecorded = 200000
	maxRecBytes = 64 << 20
	showBytes   = 96
)

// Status says whether packets are being recorded.
type Status struct {
	Recording bool      `json:"recording"`
	Since     time.Time `json:"since,omitempty"`
	Packets   int       `json:"packets"`
	Bytes     int       `json:"bytes"`
	Full      bool      `json:"full,omitempty"` // the recording hit its size limit
}

// Log is a hub's trace and packet log.
type Log struct {
	mu       sync.Mutex
	seq      uint64
	traces   []Trace
	packets  []Packet
	rec      []Packet
	status   Status
	OnTrace  func(Trace)
	OnPacket func(Packet)
}

// AddTrace stores a trace and passes it on.
func (l *Log) AddTrace(t Trace) {
	if l == nil {
		return
	}
	l.mu.Lock()
	l.seq++
	t.Seq = l.seq
	if t.Time.IsZero() {
		t.Time = time.Now()
	}
	l.traces = append(l.traces, t)
	if len(l.traces) > keepTraces {
		l.traces = append([]Trace(nil), l.traces[len(l.traces)-keepTraces*3/4:]...)
	}
	cb := l.OnTrace
	l.mu.Unlock()
	if cb != nil {
		cb(t)
	}
}

// AddPacket stores a packet (and records it when recording) and passes it on.
func (l *Log) AddPacket(p Packet) {
	if l == nil || len(p.Data) == 0 {
		return
	}
	p.Data = append([]byte(nil), p.Data...)
	p.Len = len(p.Data)
	n := p.Len
	if n > showBytes {
		n = showBytes
	}
	p.Hex = hex.EncodeToString(p.Data[:n])
	l.mu.Lock()
	l.seq++
	p.Seq = l.seq
	if p.Time.IsZero() {
		p.Time = time.Now()
	}
	l.packets = append(l.packets, p)
	if len(l.packets) > keepPackets {
		l.packets = append([]Packet(nil), l.packets[len(l.packets)-keepPackets*3/4:]...)
	}
	if l.status.Recording {
		if len(l.rec) < maxRecorded && l.status.Bytes+p.Len < maxRecBytes {
			l.rec = append(l.rec, p)
			l.status.Packets++
			l.status.Bytes += p.Len
		} else {
			l.status.Full = true
		}
	}
	cb := l.OnPacket
	l.mu.Unlock()
	if cb != nil {
		cb(p)
	}
}

// Recent returns the traces and packets kept in memory.
func (l *Log) Recent() ([]Trace, []Packet) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]Trace(nil), l.traces...), append([]Packet(nil), l.packets...)
}

// Record starts (a new) or stops recording.
func (l *Log) Record(on bool) Status {
	l.mu.Lock()
	defer l.mu.Unlock()
	if on && !l.status.Recording {
		l.rec = nil
		l.status = Status{Recording: true, Since: time.Now()}
	} else if !on {
		l.status.Recording = false
	}
	return l.status
}

// Status reports the recording.
func (l *Log) Status() Status {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.status
}

// Packets returns the recorded packets, or the recent ones when nothing was recorded.
func (l *Log) Packets(recorded bool) []Packet {
	l.mu.Lock()
	defer l.mu.Unlock()
	if recorded && len(l.rec) > 0 {
		return append([]Packet(nil), l.rec...)
	}
	return append([]Packet(nil), l.packets...)
}

// Clear forgets the recent traces and packets (not a recording in progress).
func (l *Log) Clear() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.traces, l.packets = nil, nil
}
