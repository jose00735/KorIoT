// Package tuya implements the Tuya local protocol (TCP 6668) for protocol
// versions 3.3, 3.4 and 3.5, and UDP discovery. Framing and crypto follow the
// community documentation of the protocol (tinytuya, localtuya).
//
// Status: 3.3 framing is the long-established format; 3.4 and 3.5 follow the
// documented session-key negotiation. All three are covered by round-trip
// tests against a simulated device, and still need confirming on hardware.
package tuya

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
)

// Commands.
const (
	CmdSessKeyNegStart  = 0x03
	CmdSessKeyNegResp   = 0x04
	CmdSessKeyNegFinish = 0x05
	CmdControl          = 0x07
	CmdStatus           = 0x08
	CmdHeartBeat        = 0x09
	CmdDPQuery          = 0x0a
	CmdControlNew       = 0x0d
	CmdDPQueryNew       = 0x10
	CmdUpdateDPs        = 0x12
)

const (
	prefix55AA = 0x000055AA
	suffix55AA = 0x0000AA55
	prefix6699 = 0x00006699
	suffix6699 = 0x00009966
)

// Message is one protocol frame, decrypted.
type Message struct {
	Seq     uint32
	Cmd     uint32
	RetCode uint32
	HasRet  bool
	Payload []byte
}

// noHeaderCmds never carry the "3.x" version header.
var noHeaderCmds = map[uint32]bool{CmdDPQuery: true, CmdDPQueryNew: true, CmdUpdateDPs: true, CmdHeartBeat: true,
	CmdSessKeyNegStart: true, CmdSessKeyNegResp: true, CmdSessKeyNegFinish: true}

// versionHeader is "3.x" followed by 12 zero bytes.
func versionHeader(version string) []byte {
	h := make([]byte, 15)
	copy(h, version)
	return h
}

// ---------- AES helpers ----------

func pkcs7Pad(b []byte) []byte {
	n := aes.BlockSize - len(b)%aes.BlockSize
	return append(append([]byte{}, b...), bytes.Repeat([]byte{byte(n)}, n)...)
}

func pkcs7Unpad(b []byte) ([]byte, error) {
	if len(b) == 0 || len(b)%aes.BlockSize != 0 {
		return nil, errors.New("bad padded length")
	}
	n := int(b[len(b)-1])
	if n == 0 || n > aes.BlockSize || n > len(b) {
		return nil, errors.New("bad padding")
	}
	for _, x := range b[len(b)-n:] {
		if int(x) != n {
			return nil, errors.New("bad padding")
		}
	}
	return b[:len(b)-n], nil
}

func ecbEncrypt(key, plain []byte, pad bool) ([]byte, error) {
	blk, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	if pad {
		plain = pkcs7Pad(plain)
	}
	if len(plain)%aes.BlockSize != 0 {
		return nil, errors.New("ecb: unaligned input")
	}
	out := make([]byte, len(plain))
	for i := 0; i < len(plain); i += aes.BlockSize {
		blk.Encrypt(out[i:], plain[i:i+aes.BlockSize])
	}
	return out, nil
}

func ecbDecrypt(key, data []byte, unpad bool) ([]byte, error) {
	blk, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	if len(data)%aes.BlockSize != 0 {
		return nil, fmt.Errorf("ecb: %d bytes is not a multiple of 16", len(data))
	}
	out := make([]byte, len(data))
	for i := 0; i < len(data); i += aes.BlockSize {
		blk.Decrypt(out[i:], data[i:i+aes.BlockSize])
	}
	if unpad {
		return pkcs7Unpad(out)
	}
	return out, nil
}

func hmacSHA256(key, data []byte) []byte {
	m := hmac.New(sha256.New, key)
	m.Write(data)
	return m.Sum(nil)
}

// ---------- framing ----------

// Codec packs and unpacks frames for one connection.
type Codec struct {
	Version string // "3.3", "3.4", "3.5"
	Key     []byte // localKey before negotiation, session key after (3.4/3.5)
	// LocalKey stays the device's real key; used to negotiate.
	LocalKey []byte
}

// Pack builds a frame from a plaintext payload (JSON or negotiation bytes).
// The "3.x" version header is added where the protocol expects it: outside the
// encryption for 3.3, inside it for 3.4 and 3.5.
func (c *Codec) Pack(seq, cmd uint32, plain []byte) ([]byte, error) {
	if c.Version != "3.3" && !noHeaderCmds[cmd] {
		plain = append(versionHeader(c.Version), plain...)
	}
	switch c.Version {
	case "3.5":
		return pack6699(c.Key, seq, cmd, plain, nil)
	case "3.4":
		enc, err := ecbEncrypt(c.Key, plain, true)
		if err != nil {
			return nil, err
		}
		return pack55AA(seq, cmd, enc, c.Key), nil
	default: // 3.3 (and 3.1-style unencrypted query not supported)
		enc, err := ecbEncrypt(c.Key, plain, true)
		if err != nil {
			return nil, err
		}
		if !noHeaderCmds[cmd] {
			enc = append(versionHeader(c.Version), enc...)
		}
		return pack55AA(seq, cmd, enc, nil), nil
	}
}

func pack55AA(seq, cmd uint32, payload, hmacKey []byte) []byte {
	trailer := 4
	if hmacKey != nil {
		trailer = 32
	}
	var b bytes.Buffer
	binary.Write(&b, binary.BigEndian, []uint32{prefix55AA, seq, cmd, uint32(len(payload) + trailer + 4)})
	b.Write(payload)
	if hmacKey != nil {
		b.Write(hmacSHA256(hmacKey, b.Bytes()))
	} else {
		binary.Write(&b, binary.BigEndian, crc32.ChecksumIEEE(b.Bytes()))
	}
	binary.Write(&b, binary.BigEndian, uint32(suffix55AA))
	return b.Bytes()
}

func pack6699(key []byte, seq, cmd uint32, plain, iv []byte) ([]byte, error) {
	if iv == nil {
		iv = make([]byte, 12)
		if _, err := rand.Read(iv); err != nil {
			return nil, err
		}
	}
	hdr := make([]byte, 18)
	binary.BigEndian.PutUint32(hdr[0:], prefix6699)
	binary.BigEndian.PutUint16(hdr[4:], 0)
	binary.BigEndian.PutUint32(hdr[6:], seq)
	binary.BigEndian.PutUint32(hdr[10:], cmd)
	binary.BigEndian.PutUint32(hdr[14:], uint32(12+len(plain)+16))
	blk, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(blk)
	if err != nil {
		return nil, err
	}
	sealed := gcm.Seal(nil, iv, plain, hdr[4:]) // ciphertext || tag
	out := append(hdr, iv...)
	out = append(out, sealed...)
	return binary.BigEndian.AppendUint32(out, suffix6699), nil
}

// ErrShort means more bytes are needed to complete a frame.
var ErrShort = errors.New("short frame")

// Unpack reads one frame from the start of buf, returning it and the bytes used.
// fromDevice selects whether a return code may follow the header (device replies).
func (c *Codec) Unpack(buf []byte, fromDevice bool) (*Message, int, error) {
	if len(buf) < 4 {
		return nil, 0, ErrShort
	}
	switch binary.BigEndian.Uint32(buf) {
	case prefix55AA:
		return c.unpack55AA(buf, fromDevice)
	case prefix6699:
		return c.unpack6699(buf, fromDevice)
	}
	// resync: skip to the next prefix
	if i := bytes.Index(buf[1:], []byte{0, 0, 0x55, 0xaa}); i >= 0 {
		return nil, i + 1, errors.New("resync: skipped garbage")
	}
	if i := bytes.Index(buf[1:], []byte{0, 0, 0x66, 0x99}); i >= 0 {
		return nil, i + 1, errors.New("resync: skipped garbage")
	}
	return nil, len(buf) - 3, errors.New("resync: no frame prefix")
}

func (c *Codec) unpack55AA(buf []byte, fromDevice bool) (*Message, int, error) {
	if len(buf) < 16 {
		return nil, 0, ErrShort
	}
	seq := binary.BigEndian.Uint32(buf[4:])
	cmd := binary.BigEndian.Uint32(buf[8:])
	n := int(binary.BigEndian.Uint32(buf[12:]))
	if n > 1<<20 {
		return nil, 4, errors.New("frame too long")
	}
	total := 16 + n
	if len(buf) < total {
		return nil, 0, ErrShort
	}
	frame := buf[:total]
	if binary.BigEndian.Uint32(frame[total-4:]) != suffix55AA {
		return nil, 4, errors.New("bad suffix")
	}
	trailer := 4
	if c.Version == "3.4" {
		trailer = 32
	}
	body := frame[16 : total-4-trailer]
	if c.Version == "3.4" {
		if !hmac.Equal(hmacSHA256(c.Key, frame[:total-4-32]), frame[total-4-32:total-4]) {
			return nil, total, errors.New("bad HMAC (wrong key?)")
		}
	} else if crc32.ChecksumIEEE(frame[:total-8]) != binary.BigEndian.Uint32(frame[total-8:]) {
		return nil, total, errors.New("bad CRC")
	}
	m := &Message{Seq: seq, Cmd: cmd}
	if fromDevice && len(body) >= 4 && binary.BigEndian.Uint32(body)&0xFFFFFF00 == 0 {
		m.RetCode, m.HasRet = binary.BigEndian.Uint32(body), true
		body = body[4:]
	}
	if len(body) == 0 {
		return m, total, nil
	}
	if bytes.HasPrefix(body, []byte("3.")) && len(body) >= 15 { // 3.3: clear version header
		body = body[15:]
	}
	plain, err := ecbDecrypt(c.Key, body, true)
	if err != nil {
		if bytes.HasPrefix(body, []byte("{")) { // some replies are plain JSON
			m.Payload = body
			return m, total, nil
		}
		return nil, total, fmt.Errorf("decrypt: %w", err)
	}
	m.Payload = stripVersionHeader(plain)
	return m, total, nil
}

func (c *Codec) unpack6699(buf []byte, fromDevice bool) (*Message, int, error) {
	if len(buf) < 18 {
		return nil, 0, ErrShort
	}
	seq := binary.BigEndian.Uint32(buf[6:])
	cmd := binary.BigEndian.Uint32(buf[10:])
	n := int(binary.BigEndian.Uint32(buf[14:]))
	if n > 1<<20 || n < 28 {
		return nil, 4, errors.New("bad 6699 length")
	}
	total := 18 + n + 4
	if len(buf) < total {
		return nil, 0, ErrShort
	}
	if binary.BigEndian.Uint32(buf[total-4:]) != suffix6699 {
		return nil, 4, errors.New("bad suffix")
	}
	iv := buf[18:30]
	sealed := buf[30 : 18+n]
	blk, err := aes.NewCipher(c.Key)
	if err != nil {
		return nil, total, err
	}
	gcm, err := cipher.NewGCM(blk)
	if err != nil {
		return nil, total, err
	}
	plain, err := gcm.Open(nil, iv, sealed, buf[4:18])
	if err != nil {
		return nil, total, errors.New("bad GCM tag (wrong key?)")
	}
	m := &Message{Seq: seq, Cmd: cmd}
	if fromDevice && len(plain) >= 4 && plain[0] == 0 && plain[1] == 0 && plain[2] == 0 && plain[3] < 0x20 {
		m.RetCode, m.HasRet = binary.BigEndian.Uint32(plain), true
		plain = plain[4:]
	}
	m.Payload = stripVersionHeader(plain)
	return m, total, nil
}

func stripVersionHeader(b []byte) []byte {
	if len(b) >= 15 && b[0] == '3' && b[1] == '.' && b[3] == 0 {
		return b[15:]
	}
	return b
}

// ---------- session key negotiation (3.4 / 3.5) ----------

func xor16(a, b []byte) []byte {
	out := make([]byte, 16)
	for i := range out {
		out[i] = a[i] ^ b[i]
	}
	return out
}

// SessionKey derives the session key from both nonces, as the device does.
func SessionKey(version string, localKey, localNonce, remoteNonce []byte) ([]byte, error) {
	x := xor16(localNonce, remoteNonce)
	if version == "3.5" {
		blk, err := aes.NewCipher(localKey)
		if err != nil {
			return nil, err
		}
		gcm, err := cipher.NewGCM(blk)
		if err != nil {
			return nil, err
		}
		return gcm.Seal(nil, localNonce[:12], x, nil)[:16], nil
	}
	return ecbEncrypt(localKey, x, false)
}

// ---------- UDP discovery ----------

// udpKey is the published key devices use to encrypt their broadcasts.
var udpKey = func() []byte { s := md5.Sum([]byte("yGAdlopoPVldABfn")); return s[:] }()

// DecodeBroadcast decodes a discovery datagram (ports 6666, 6667, 7000).
func DecodeBroadcast(pkt []byte) ([]byte, error) {
	for _, v := range []string{"3.3", "3.5"} {
		c := &Codec{Version: v, Key: udpKey}
		m, _, err := c.Unpack(pkt, true)
		if err == nil && m != nil {
			return m.Payload, nil
		}
	}
	// 6666: unencrypted JSON inside a 55AA frame
	if len(pkt) > 24 && binary.BigEndian.Uint32(pkt) == prefix55AA {
		body := pkt[16 : len(pkt)-8]
		if i := bytes.IndexByte(body, '{'); i >= 0 {
			return body[i:], nil
		}
	}
	return nil, errors.New("not a Tuya broadcast")
}

// EncodeBroadcast builds a discovery datagram as a device sends it (for tests
// and simulators): 3.5 devices use the 6699 framing, older ones 55AA.
func EncodeBroadcast(payload []byte, version string) []byte {
	ret := []byte{0, 0, 0, 0}
	if version == "3.5" {
		f, _ := pack6699(udpKey, 0, 0x13, append(ret, payload...), nil)
		return f
	}
	enc, _ := ecbEncrypt(udpKey, payload, true)
	return pack55AA(0, 0x13, append(ret, enc...), nil)
}
