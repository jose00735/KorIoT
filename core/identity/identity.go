// Package identity gives every KorIoT peer (phone, PC, Pi) its own keys and
// the signed documents peers exchange: membership and hub certificates,
// grants, leases, orders. Standard library only (ECDSA/ECDH P-256, HKDF,
// AES-256-GCM), so the same code runs on Windows, the Pi and Android.
//
// On Android the private keys live in the Keystore and never reach Go: the
// app implements Signer itself and Go only verifies. On the PC and the Pi a
// SoftKey is kept in a 0600 file.
package identity

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base32"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"os"
	"strings"
)

// Signer signs digests (SHA-256) with a P-256 key: a SoftKey here, the
// Android Keystore in the app.
type Signer interface {
	Public() []byte                      // uncompressed P-256 point (65 bytes)
	SignDigest(d []byte) ([]byte, error) // r||s, 64 bytes
}

// SoftKey is a P-256 key pair kept in memory (and a file).
type SoftKey struct {
	priv *ecdsa.PrivateKey
}

// NewSoftKey makes a fresh key.
func NewSoftKey() (*SoftKey, error) {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	return &SoftKey{priv: k}, nil
}

// LoadOrCreate reads a key file, or creates it (0600).
func LoadOrCreate(path string) (*SoftKey, error) {
	if b, err := os.ReadFile(path); err == nil {
		k, err := x509.ParseECPrivateKey(b)
		if err != nil {
			return nil, fmt.Errorf("key %s: %w", path, err)
		}
		return &SoftKey{priv: k}, nil
	}
	k, err := NewSoftKey()
	if err != nil {
		return nil, err
	}
	der, _ := x509.MarshalECPrivateKey(k.priv)
	if err := os.WriteFile(path, der, 0o600); err != nil {
		return nil, err
	}
	return k, nil
}

func (k *SoftKey) Public() []byte {
	pk, _ := k.priv.PublicKey.ECDH()
	return pk.Bytes()
}

func (k *SoftKey) SignDigest(d []byte) ([]byte, error) {
	r, s, err := ecdsa.Sign(rand.Reader, k.priv, d)
	if err != nil {
		return nil, err
	}
	out := make([]byte, 64)
	r.FillBytes(out[:32])
	s.FillBytes(out[32:])
	return out, nil
}

// ECDH is the agreement half of the key (sealing to this peer).
func (k *SoftKey) ECDH() (*ecdh.PrivateKey, error) { return k.priv.ECDH() }

// PeerID is the short, self-certifying name of a public key: "kp-" + base32
// of the first 10 bytes of its SHA-256.
func PeerID(pub []byte) string {
	h := sha256.Sum256(pub)
	return "kp-" + strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(h[:10]))
}

// Verify checks an r||s signature over a digest.
func Verify(pub, digest, sig []byte) bool {
	if len(sig) != 64 {
		return false
	}
	pk, err := ecdh.P256().NewPublicKey(pub)
	if err != nil {
		return false
	}
	b := pk.Bytes()
	x, y := new(big.Int).SetBytes(b[1:33]), new(big.Int).SetBytes(b[33:])
	return ecdsa.Verify(&ecdsa.PublicKey{Curve: elliptic.P256(), X: x, Y: y}, digest,
		new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:]))
}

// ---- signed documents ----

// B64 is bytes as base64url in JSON.
type B64 []byte

func (b B64) MarshalJSON() ([]byte, error) {
	return json.Marshal(base64.RawURLEncoding.EncodeToString(b))
}

func (b *B64) UnmarshalJSON(d []byte) error {
	var s string
	if err := json.Unmarshal(d, &s); err != nil {
		return err
	}
	v, err := base64.RawURLEncoding.DecodeString(s)
	*b = v
	return err
}

// Signed wraps any document with who signed it and the signature. The
// signature covers the document's exact JSON bytes, so verifiers never
// re-serialise.
type Signed struct {
	Doc json.RawMessage `json:"doc"`
	By  string          `json:"by"` // signer's peer ID
	Sig B64             `json:"sig"`
}

// Sign makes a Signed document.
func Sign(s Signer, doc any) (Signed, error) {
	b, err := json.Marshal(doc)
	if err != nil {
		return Signed{}, err
	}
	d := sha256.Sum256(b)
	sig, err := s.SignDigest(d[:])
	if err != nil {
		return Signed{}, err
	}
	return Signed{Doc: b, By: PeerID(s.Public()), Sig: sig}, nil
}

// Open verifies a Signed document against the expected public key and
// decodes it into v.
func (sd Signed) Open(pub []byte, v any) error {
	if PeerID(pub) != sd.By {
		return errors.New("signed by someone else")
	}
	d := sha256.Sum256(sd.Doc)
	if !Verify(pub, d[:], sd.Sig) {
		return errors.New("bad signature")
	}
	if v != nil {
		return json.Unmarshal(sd.Doc, v)
	}
	return nil
}

// ---- sealing: only the holder of a key can read ----

// Sealed is a message only the recipient can open.
type Sealed struct {
	Eph   B64 `json:"eph"`   // sender's one-time P-256 public key
	Nonce B64 `json:"nonce"` // 12 bytes
	Box   B64 `json:"box"`   // AES-256-GCM ciphertext + tag
}

func boxKey(shared, eph, recipient []byte) ([]byte, error) {
	info := append(append([]byte("koriot-seal-v1"), eph...), recipient...)
	return hkdf.Key(sha256.New, shared, nil, string(info), 32)
}

// Seal encrypts plain for the holder of recipient's key (ECDH P-256 →
// HKDF-SHA256 → AES-256-GCM, a fresh key every time).
func Seal(recipient []byte, plain []byte) (Sealed, error) {
	rpk, err := ecdh.P256().NewPublicKey(recipient)
	if err != nil {
		return Sealed{}, err
	}
	eph, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return Sealed{}, err
	}
	shared, err := eph.ECDH(rpk)
	if err != nil {
		return Sealed{}, err
	}
	key, err := boxKey(shared, eph.PublicKey().Bytes(), recipient)
	if err != nil {
		return Sealed{}, err
	}
	return sealWith(key, plain, eph.PublicKey().Bytes())
}

func sealWith(key, plain, eph []byte) (Sealed, error) {
	blk, _ := aes.NewCipher(key)
	g, _ := cipher.NewGCM(blk)
	nonce := make([]byte, 12)
	rand.Read(nonce)
	return Sealed{Eph: eph, Nonce: nonce, Box: g.Seal(nil, nonce, plain, eph)}, nil
}

// Unseal opens a Sealed message with the recipient's private key.
func Unseal(priv *ecdh.PrivateKey, s Sealed) ([]byte, error) {
	epk, err := ecdh.P256().NewPublicKey(s.Eph)
	if err != nil {
		return nil, err
	}
	shared, err := priv.ECDH(epk)
	if err != nil {
		return nil, err
	}
	key, err := boxKey(shared, s.Eph, priv.PublicKey().Bytes())
	if err != nil {
		return nil, err
	}
	return openWith(key, s)
}

func openWith(key []byte, s Sealed) ([]byte, error) {
	blk, _ := aes.NewCipher(key)
	g, _ := cipher.NewGCM(blk)
	if len(s.Nonce) != 12 {
		return nil, errors.New("bad nonce")
	}
	p, err := g.Open(nil, s.Nonce, s.Box, s.Eph)
	if err != nil {
		return nil, errors.New("can't open: wrong key or tampered")
	}
	return p, nil
}

// SiteKey is a symmetric key shared by the members allowed to see a site.
type SiteKey struct {
	ID  string `json:"kid"`
	Key B64    `json:"key"` // 32 bytes
}

// NewSiteKey makes a site key.
func NewSiteKey(id string) SiteKey {
	k := make([]byte, 32)
	rand.Read(k)
	return SiteKey{ID: id, Key: k}
}

// SealSite encrypts for everyone holding the site key.
func (k SiteKey) Seal(plain []byte) (Sealed, error) { return sealWith(k.Key, plain, []byte(k.ID)) }

// Open decrypts a site message.
func (k SiteKey) Open(s Sealed) ([]byte, error) {
	if string(s.Eph) != k.ID {
		return nil, fmt.Errorf("sealed with site key %q, not %q", s.Eph, k.ID)
	}
	return openWith(k.Key, s)
}

func sha256Sum(b []byte) []byte {
	d := sha256.Sum256(b)
	return d[:]
}
