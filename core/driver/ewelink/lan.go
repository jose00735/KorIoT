package ewelink

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/md5"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ---- eWeLink LAN mode: AES-128-CBC with key = MD5(devicekey) ----

func lanKey(devicekey string) []byte {
	k := md5.Sum([]byte(devicekey))
	return k[:]
}

// LANEncrypt returns base64 ciphertext and IV.
func LANEncrypt(plain []byte, devicekey string) (data, iv string, err error) {
	blk, err := aes.NewCipher(lanKey(devicekey))
	if err != nil {
		return "", "", err
	}
	ivb := make([]byte, 16)
	rand.Read(ivb)
	pad := 16 - len(plain)%16
	buf := append(append([]byte{}, plain...), bytes.Repeat([]byte{byte(pad)}, pad)...)
	cipher.NewCBCEncrypter(blk, ivb).CryptBlocks(buf, buf)
	return base64.StdEncoding.EncodeToString(buf), base64.StdEncoding.EncodeToString(ivb), nil
}

// LANDecrypt opens what LANEncrypt (or a device) produced.
func LANDecrypt(data, iv, devicekey string) ([]byte, error) {
	ct, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		return nil, err
	}
	ivb, err := base64.StdEncoding.DecodeString(iv)
	if err != nil || len(ivb) != 16 || len(ct) == 0 || len(ct)%16 != 0 {
		return nil, errors.New("bad LAN payload")
	}
	blk, _ := aes.NewCipher(lanKey(devicekey))
	cipher.NewCBCDecrypter(blk, ivb).CryptBlocks(ct, ct)
	p := int(ct[len(ct)-1])
	if p < 1 || p > 16 {
		return nil, errors.New("wrong devicekey (bad padding)")
	}
	return ct[:len(ct)-p], nil
}

// lanPost sends one /zeroconf command and returns the decrypted answer data
// (nil when the device answered without data).
func lanPost(ctx context.Context, host, deviceID, devicekey, cmd string, params map[string]any) (map[string]any, error) {
	if !strings.Contains(host, ":") {
		host += ":8081"
	}
	if params == nil {
		params = map[string]any{}
	}
	plain, _ := json.Marshal(params)
	data, iv, err := LANEncrypt(plain, devicekey)
	if err != nil {
		return nil, err
	}
	body, _ := json.Marshal(map[string]any{"sequence": strconv.FormatInt(time.Now().UnixMilli(), 10),
		"deviceid": deviceID, "selfApikey": "123", "iv": iv, "encrypt": true, "data": data})
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+host+"/zeroconf/"+cmd, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Close = true // the device serves one request at a time
	var resp *http.Response
	for try := 0; try < 5; try++ {
		resp, err = http.DefaultClient.Do(req.Clone(ctx))
		if err == nil || !strings.Contains(err.Error(), "reset") {
			break
		}
		time.Sleep(150 * time.Millisecond)
	}
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var r struct {
		Error int    `json:"error"`
		Data  any    `json:"data"`
		IV    string `json:"iv"`
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return nil, fmt.Errorf("device answered %s", resp.Status)
	}
	if r.Error != 0 {
		return nil, fmt.Errorf("device refused %s (error %d)", cmd, r.Error)
	}
	if s, ok := r.Data.(string); ok && s != "" && r.IV != "" {
		p, err := LANDecrypt(s, r.IV, devicekey)
		if err != nil {
			return nil, err
		}
		var m map[string]any
		json.Unmarshal(p, &m)
		return m, nil
	}
	if m, ok := r.Data.(map[string]any); ok {
		return m, nil
	}
	return nil, nil
}

// ---- mDNS: devices announce _ewelink._tcp with their state in TXT ----

// Announce is one device announcement.
type Announce struct {
	DeviceID string
	Host     string // ip:port
	TXT      map[string]string
}

// Params decrypts the announcement's state.
func (a Announce) Params(devicekey string) (map[string]any, error) {
	raw := a.TXT["data1"] + a.TXT["data2"] + a.TXT["data3"] + a.TXT["data4"]
	if raw == "" {
		return nil, nil
	}
	var b []byte
	if a.TXT["encrypt"] == "true" {
		var err error
		if b, err = LANDecrypt(raw, a.TXT["iv"], devicekey); err != nil {
			return nil, err
		}
	} else {
		b = []byte(raw)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	return m, nil
}

type browser struct {
	mu    sync.Mutex
	subs  map[string]map[int]func(Announce)
	n     int
	last  map[string]Announce
	start sync.Once
	Heard func(from string, b []byte) // packet tap for the console
}

var mdns = &browser{subs: map[string]map[int]func(Announce){}, last: map[string]Announce{}}

func (b *browser) subscribe(id string, fn func(Announce)) func() {
	b.start.Do(func() { go b.run() })
	b.mu.Lock()
	if b.subs[id] == nil {
		b.subs[id] = map[int]func(Announce){}
	}
	b.n++
	n := b.n
	b.subs[id][n] = fn
	last, ok := b.last[id]
	b.mu.Unlock()
	if ok {
		go fn(last)
	}
	return func() { b.mu.Lock(); delete(b.subs[id], n); b.mu.Unlock() }
}

var mdnsGroup = &net.UDPAddr{IP: net.IPv4(224, 0, 0, 251), Port: 5353}

func (b *browser) run() {
	for {
		c, err := net.ListenMulticastUDP("udp4", nil, mdnsGroup)
		if err != nil {
			time.Sleep(time.Minute)
			continue
		}
		q := mdnsQuery("_ewelink._tcp.local")
		go func() {
			for i := 0; ; i++ {
				if _, err := c.WriteToUDP(q, mdnsGroup); err != nil {
					return
				}
				d := time.Minute
				if i < 3 {
					d = 5 * time.Second
				}
				time.Sleep(d)
			}
		}()
		buf := make([]byte, 9000)
		for {
			n, from, err := c.ReadFromUDP(buf)
			if err != nil {
				break
			}
			if b.Heard != nil {
				b.Heard(from.String(), append([]byte{}, buf[:n]...))
			}
			for _, a := range parseAnnounces(buf[:n], from.IP) {
				b.mu.Lock()
				if old, ok := b.last[a.DeviceID]; ok && a.Host == "" {
					a.Host = old.Host
				}
				b.last[a.DeviceID] = a
				var fns []func(Announce)
				for _, f := range b.subs[a.DeviceID] {
					fns = append(fns, f)
				}
				b.mu.Unlock()
				for _, f := range fns {
					f(a)
				}
			}
		}
		c.Close()
	}
}

func mdnsQuery(name string) []byte {
	m := make([]byte, 12)
	binary.BigEndian.PutUint16(m[4:], 1) // one question
	m = append(m, encodeName(name)...)
	m = binary.BigEndian.AppendUint16(m, 12) // PTR
	m = binary.BigEndian.AppendUint16(m, 1)  // IN
	return m
}

func encodeName(n string) []byte {
	var out []byte
	for _, l := range strings.Split(strings.TrimSuffix(n, "."), ".") {
		out = append(out, byte(len(l)))
		out = append(out, l...)
	}
	return append(out, 0)
}

func readName(m []byte, off int) (string, int, error) {
	var labels []string
	end := -1
	for hops := 0; hops < 32; hops++ {
		if off >= len(m) {
			return "", 0, errors.New("short name")
		}
		l := int(m[off])
		switch {
		case l == 0:
			if end < 0 {
				end = off + 1
			}
			return strings.Join(labels, "."), end, nil
		case l&0xc0 == 0xc0:
			if off+1 >= len(m) {
				return "", 0, errors.New("short pointer")
			}
			if end < 0 {
				end = off + 2
			}
			off = int(binary.BigEndian.Uint16(m[off:]) & 0x3fff)
		default:
			if off+1+l > len(m) {
				return "", 0, errors.New("short label")
			}
			labels = append(labels, string(m[off+1:off+1+l]))
			off += 1 + l
		}
	}
	return "", 0, errors.New("name loop")
}

// parseAnnounces reads an mDNS answer packet into device announcements.
func parseAnnounces(m []byte, from net.IP) []Announce {
	if len(m) < 12 || m[2]&0x80 == 0 { // answers only
		return nil
	}
	qd := int(binary.BigEndian.Uint16(m[4:]))
	rr := int(binary.BigEndian.Uint16(m[6:])) + int(binary.BigEndian.Uint16(m[8:])) + int(binary.BigEndian.Uint16(m[10:]))
	off := 12
	for i := 0; i < qd; i++ {
		_, o, err := readName(m, off)
		if err != nil {
			return nil
		}
		off = o + 4
	}
	type inst struct {
		txt  map[string]string
		port int
		host string
	}
	insts := map[string]*inst{}
	get := func(n string) *inst {
		if insts[n] == nil {
			insts[n] = &inst{}
		}
		return insts[n]
	}
	addrs := map[string]string{}
	targets := map[string]string{}
	for i := 0; i < rr && off < len(m); i++ {
		name, o, err := readName(m, off)
		if err != nil || o+10 > len(m) {
			break
		}
		typ := binary.BigEndian.Uint16(m[o:])
		rdl := int(binary.BigEndian.Uint16(m[o+8:]))
		rd := o + 10
		if rd+rdl > len(m) {
			break
		}
		data := m[rd : rd+rdl]
		switch typ {
		case 16: // TXT
			t := map[string]string{}
			for j := 0; j < len(data); {
				l := int(data[j])
				if j+1+l > len(data) {
					break
				}
				kv := string(data[j+1 : j+1+l])
				if k, v, ok := strings.Cut(kv, "="); ok {
					t[k] = v
				}
				j += 1 + l
			}
			get(name).txt = t
		case 33: // SRV
			if len(data) >= 6 {
				get(name).port = int(binary.BigEndian.Uint16(data[4:]))
				if tg, _, err := readName(m, rd+6); err == nil {
					targets[name] = tg
				}
			}
		case 1: // A
			if len(data) == 4 {
				addrs[name] = net.IP(data).String()
			}
		}
		off = rd + rdl
	}
	var out []Announce
	for name, in := range insts {
		low := strings.ToLower(name)
		if !strings.HasPrefix(low, "ewelink_") || !strings.Contains(low, "._ewelink._tcp") || in.txt == nil {
			continue
		}
		id := in.txt["id"]
		if id == "" {
			id = strings.SplitN(name[8:], ".", 2)[0]
		}
		ip := addrs[targets[name]]
		if ip == "" && from != nil {
			ip = from.String()
		}
		port := in.port
		if port == 0 {
			port = 8081
		}
		a := Announce{DeviceID: id, TXT: in.txt}
		if ip != "" {
			a.Host = net.JoinHostPort(ip, strconv.Itoa(port))
		}
		out = append(out, a)
	}
	return out
}
