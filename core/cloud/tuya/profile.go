// Package tuya signs in to a Tuya-based vendor cloud (VTA+, Smart Life and
// other OEM apps built on the Tuya/Thing SDK) the way the vendor's own app
// does, so KorIoT can list the account's devices and their local keys.
//
// Every request carries an HMAC-SHA256 signature and an AES-GCM encrypted
// body. Both keys come from the app itself (its id and secret, its signing
// certificate and a key shipped inside the APK), which the Lab reads from
// the app running in the emulator; see Profile.
package tuya

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
)

// Profile is what one vendor app needs to talk to its cloud. It is specific
// to that app (not to the user's account) and stays on the user's machine.
type Profile struct {
	Vendor     string `json:"vendor"`             // e.g. "VTA+"
	Package    string `json:"package"`            // Android package, e.g. com.smart.vta
	AppID      string `json:"app_id"`             // the SDK app key ("clientId")
	AppSecret  string `json:"app_secret"`         // the SDK app secret
	CertSHA256 string `json:"cert_sha256"`        // APK signing certificate, AA:BB:… form
	BMPKey     string `json:"bmp_key"`            // key the SDK ships inside the APK
	AppVersion string `json:"app_version"`        // the app's versionName
	SDKVersion string `json:"sdk_version"`        // Thing SDK version
	Host       string `json:"host"`               // API host to start from, e.g. a1-us.iotbing.com
	SignKey    string `json:"sign_key,omitempty"` // overrides the derived signing key
}

// signKey is the HMAC key the SDK signs with: package_cert_bmpkey_secret.
func (p Profile) signKey() string {
	if p.SignKey != "" {
		return p.SignKey
	}
	return p.Package + "_" + p.CertSHA256 + "_" + p.BMPKey + "_" + p.AppSecret
}

// chKey is the 8-character app check value sent with every request.
func (p Profile) chKey() string {
	m := hmac.New(sha256.New, []byte(p.AppID))
	m.Write([]byte(p.Package + "_" + p.CertSHA256))
	return hex.EncodeToString(m.Sum(nil))[8:16]
}

func (p Profile) ttid() string { return "sdk_international@" + p.AppID }

// Ready reports whether the profile has everything a sign-in needs.
func (p Profile) Ready() error {
	switch {
	case p.AppID == "" || p.AppSecret == "":
		return errors.New("the app profile has no app id/secret")
	case p.SignKey == "" && (p.Package == "" || p.CertSHA256 == "" || p.BMPKey == ""):
		return errors.New("the app profile is incomplete (package, certificate or APK key missing)")
	case p.Host == "":
		return errors.New("the app profile has no API host")
	}
	return nil
}

// secretsFile is what the Lab's Frida "secrets" mode writes.
type secretsFile struct {
	Package     string `json:"package"`
	VersionName string `json:"versionName"`
	AppID       string `json:"appId"`
	AppSecret   string `json:"appSecret"`
	Certs       []struct {
		SHA256 string `json:"sha256"`
	} `json:"certs"`
	Memory []struct {
		Text string `json:"text"`
	} `json:"memory"`
	Signs []struct {
		Input string `json:"input"`
		Sign  any    `json:"sign"`
	} `json:"signs"`
}

var keyChars = regexp.MustCompile(`[A-Za-z0-9_.:@\-]+`)

// ProfileFromSecrets builds a profile from the Lab's secrets file. The signing
// key is found among the copies of the app secret in the app's memory and
// checked against signatures the app itself produced, so a wrong guess is
// never saved. base supplies what the file lacks (vendor name, host, SDK).
func ProfileFromSecrets(b []byte, base Profile) (Profile, error) {
	var s secretsFile
	if err := json.Unmarshal(b, &s); err != nil {
		return base, errors.New("that is not a KorIoT app-keys file")
	}
	if s.AppID == "" || s.AppSecret == "" {
		return base, errors.New("the app keys file has no app secret: was the app open and signed in?")
	}
	p := base
	p.AppID, p.AppSecret = s.AppID, s.AppSecret
	if s.Package != "" {
		p.Package = s.Package
	}
	if s.VersionName != "" {
		p.AppVersion = s.VersionName
	}
	var checks [][2]string
	for _, x := range s.Signs {
		if sig, ok := x.Sign.(string); ok && len(sig) == 64 {
			checks = append(checks, [2]string{x.Input, sig})
		}
	}
	if len(checks) == 0 {
		return base, errors.New("the app keys file has no sample signatures to check against")
	}
	verify := func(key string) bool {
		for _, c := range checks {
			m := hmac.New(sha256.New, []byte(key))
			m.Write([]byte(c[0]))
			if hex.EncodeToString(m.Sum(nil)) != c[1] {
				return false
			}
		}
		return true
	}
	for _, mem := range s.Memory {
		for _, run := range keyChars.FindAllString(mem.Text, -1) {
			i := strings.Index(run, "_"+s.AppSecret)
			if i < 0 {
				continue
			}
			run = run[:i+1+len(s.AppSecret)]
			// the copy may start mid-way through other text: try each start
			for j := 0; j < len(run); j++ {
				if j > 0 && run[j-1] != '_' && !strings.HasPrefix(run[j:], p.Package) {
					continue
				}
				cand := run[j:]
				if !verify(cand) {
					continue
				}
				parts := strings.SplitN(cand, "_", 4)
				if len(parts) == 4 && parts[3] == s.AppSecret {
					p.Package, p.CertSHA256, p.BMPKey = parts[0], parts[1], parts[2]
					p.SignKey = ""
					if !verify(p.signKey()) { // keep the exact key if it doesn't split cleanly
						p.SignKey = cand
					}
				} else {
					p.SignKey = cand
				}
				return p, nil
			}
		}
	}
	return base, errors.New("couldn't find the app's signing key in its memory: open the app, sign in, and read the keys again")
}
