package netlog

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestRecordAndPCAP(t *testing.T) {
	var got []Trace
	l := &Log{OnTrace: func(tr Trace) { got = append(got, tr) }}
	l.AddTrace(Trace{Dir: "out", Layer: "device", Title: "CONTROL {\"20\":true}"})
	l.AddPacket(Packet{Proto: "tcp", Dir: "out", Local: "192.168.1.10:50000", Remote: "192.168.1.50:6668", Data: []byte{0, 0, 0x55, 0xaa}})
	if st := l.Record(true); !st.Recording {
		t.Fatal("not recording")
	}
	l.AddPacket(Packet{Proto: "tcp", Dir: "out", Local: "192.168.1.10:50000", Remote: "192.168.1.50:6668", Data: []byte("hello")})
	l.AddPacket(Packet{Proto: "tcp", Dir: "in", Local: "192.168.1.10:50000", Remote: "192.168.1.50:6668", Data: []byte("world!")})
	l.AddPacket(Packet{Proto: "udp", Dir: "in", Local: "0.0.0.0:6667", Remote: "192.168.1.50:49154", Data: []byte("bcast")})
	l.AddPacket(Packet{Proto: "tcp", Dir: "out", Local: "[fe80::1]:50001", Remote: "[fe80::2]:6668", Data: []byte("v6")})
	st := l.Record(false)
	if st.Packets != 4 || st.Recording || len(got) != 1 {
		t.Fatalf("status %+v traces %d", st, len(got))
	}
	var buf bytes.Buffer
	if err := WritePCAP(&buf, l.Packets(true)); err != nil {
		t.Fatal(err)
	}
	b := buf.Bytes()
	if binary.LittleEndian.Uint32(b) != 0xa1b2c3d4 || binary.LittleEndian.Uint32(b[20:]) != 101 {
		t.Fatal("bad header")
	}
	// walk the records
	off, n := 24, 0
	var first []byte
	for off < len(b) {
		incl := int(binary.LittleEndian.Uint32(b[off+8:]))
		pkt := b[off+16 : off+16+incl]
		if n == 0 {
			first = pkt
		}
		off += 16 + incl
		n++
	}
	if n != 4 || off != len(b) {
		t.Fatalf("%d records, %d/%d bytes", n, off, len(b))
	}
	// first: IPv4/TCP from 192.168.1.10:50000, payload "hello", valid IP checksum
	if first[0] != 0x45 || first[9] != 6 || !bytes.Equal(first[12:16], []byte{192, 168, 1, 10}) || string(first[40:]) != "hello" {
		t.Fatalf("first packet % x", first)
	}
	if checksum(first[:20], 0) != 0 {
		t.Fatal("bad IPv4 checksum")
	}
	if checksum(first[20:], pseudo4(first[12:16], first[16:20], 6, len(first)-20)) != 0 {
		t.Fatal("bad TCP checksum")
	}
	if len(l.Packets(true)) != 4 {
		t.Fatal("recorded packets")
	}
}
