package netlog

import (
	"bufio"
	"encoding/binary"
	"io"
	"net"
	"strconv"
)

// WritePCAP writes packets as a classic pcap file (link type RAW: IPv4/IPv6
// packets). The hub sees socket data, not frames, so IP, TCP and UDP headers
// are rebuilt around each chunk, with per-direction TCP sequence numbers so
// Wireshark reassembles the streams.
func WritePCAP(w io.Writer, pkts []Packet) error {
	bw := bufio.NewWriter(w)
	hdr := make([]byte, 24)
	binary.LittleEndian.PutUint32(hdr[0:], 0xa1b2c3d4)
	binary.LittleEndian.PutUint16(hdr[4:], 2)
	binary.LittleEndian.PutUint16(hdr[6:], 4)
	binary.LittleEndian.PutUint32(hdr[16:], 262144)
	binary.LittleEndian.PutUint32(hdr[20:], 101) // LINKTYPE_RAW
	bw.Write(hdr)
	seqs := map[string]uint32{}
	for _, p := range pkts {
		src, dst := p.Local, p.Remote
		if p.Dir == "in" {
			src, dst = p.Remote, p.Local
		}
		sip, sport := splitAddr(src)
		dip, dport := splitAddr(dst)
		if sip == nil || dip == nil {
			continue
		}
		if dip.IsUnspecified() && dip.To4() != nil { // heard on a listening socket: a broadcast
			dip = net.IPv4bcast
		}
		var l4 []byte
		if p.Proto == "udp" {
			l4 = make([]byte, 8+len(p.Data))
			binary.BigEndian.PutUint16(l4[0:], sport)
			binary.BigEndian.PutUint16(l4[2:], dport)
			binary.BigEndian.PutUint16(l4[4:], uint16(len(l4)))
			copy(l4[8:], p.Data)
		} else {
			key, back := src+">"+dst, dst+">"+src
			if _, ok := seqs[key]; !ok {
				seqs[key] = 1
			}
			if _, ok := seqs[back]; !ok {
				seqs[back] = 1
			}
			l4 = make([]byte, 20+len(p.Data))
			binary.BigEndian.PutUint16(l4[0:], sport)
			binary.BigEndian.PutUint16(l4[2:], dport)
			binary.BigEndian.PutUint32(l4[4:], seqs[key])
			binary.BigEndian.PutUint32(l4[8:], seqs[back])
			l4[12] = 5 << 4
			l4[13] = 0x18 // PSH, ACK
			binary.BigEndian.PutUint16(l4[14:], 65535)
			copy(l4[20:], p.Data)
			seqs[key] += uint32(len(p.Data))
		}
		proto := byte(6)
		if p.Proto == "udp" {
			proto = 17
		}
		var pkt []byte
		if s4, d4 := sip.To4(), dip.To4(); s4 != nil && d4 != nil {
			ip := make([]byte, 20)
			ip[0] = 0x45
			binary.BigEndian.PutUint16(ip[2:], uint16(20+len(l4)))
			ip[6] = 0x40 // don't fragment
			ip[8] = 64
			ip[9] = proto
			copy(ip[12:], s4)
			copy(ip[16:], d4)
			binary.BigEndian.PutUint16(ip[10:], checksum(ip, 0))
			setL4Checksum(l4, proto, pseudo4(s4, d4, proto, len(l4)))
			pkt = append(ip, l4...)
		} else {
			s16, d16 := sip.To16(), dip.To16()
			ip := make([]byte, 40)
			ip[0] = 0x60
			binary.BigEndian.PutUint16(ip[4:], uint16(len(l4)))
			ip[6] = proto
			ip[7] = 64
			copy(ip[8:], s16)
			copy(ip[24:], d16)
			setL4Checksum(l4, proto, pseudo6(s16, d16, proto, len(l4)))
			pkt = append(ip, l4...)
		}
		rec := make([]byte, 16)
		binary.LittleEndian.PutUint32(rec[0:], uint32(p.Time.Unix()))
		binary.LittleEndian.PutUint32(rec[4:], uint32(p.Time.Nanosecond()/1000))
		binary.LittleEndian.PutUint32(rec[8:], uint32(len(pkt)))
		binary.LittleEndian.PutUint32(rec[12:], uint32(len(pkt)))
		bw.Write(rec)
		bw.Write(pkt)
	}
	return bw.Flush()
}

func splitAddr(a string) (net.IP, uint16) {
	h, p, err := net.SplitHostPort(a)
	if err != nil {
		return nil, 0
	}
	n, _ := strconv.Atoi(p)
	return net.ParseIP(h), uint16(n)
}

func pseudo4(s, d net.IP, proto byte, n int) uint32 {
	b := make([]byte, 12)
	copy(b, s)
	copy(b[4:], d)
	b[9] = proto
	binary.BigEndian.PutUint16(b[10:], uint16(n))
	return sum(b, 0)
}

func pseudo6(s, d net.IP, proto byte, n int) uint32 {
	b := make([]byte, 40)
	copy(b, s)
	copy(b[16:], d)
	binary.BigEndian.PutUint32(b[32:], uint32(n))
	b[39] = proto
	return sum(b, 0)
}

func setL4Checksum(l4 []byte, proto byte, pseudo uint32) {
	off := 16
	if proto == 17 {
		off = 6
	}
	l4[off], l4[off+1] = 0, 0
	c := checksum(l4, pseudo)
	if proto == 17 && c == 0 {
		c = 0xffff
	}
	binary.BigEndian.PutUint16(l4[off:], c)
}

func sum(b []byte, acc uint32) uint32 {
	for i := 0; i+1 < len(b); i += 2 {
		acc += uint32(b[i])<<8 | uint32(b[i+1])
	}
	if len(b)%2 == 1 {
		acc += uint32(b[len(b)-1]) << 8
	}
	return acc
}

func checksum(b []byte, acc uint32) uint16 {
	acc = sum(b, acc)
	for acc>>16 != 0 {
		acc = acc&0xffff + acc>>16
	}
	return ^uint16(acc)
}
