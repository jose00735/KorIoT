package tuya

import (
	"crypto/md5"
	"crypto/rand"
	"crypto/rsa"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"sync"
)

// FakeCloud answers like a Tuya vendor cloud, for tests: one account with one
// home ("Casa", id 42) and the devices in Devices. It checks every request's
// signature and encryption; the first problem is kept in Problem.
type FakeCloud struct {
	P       Profile
	Email   string
	Devices []map[string]any

	mu      sync.Mutex
	Problem string
	priv    *rsa.PrivateKey
	pwHash  string
}

// NewFakeCloud makes a fake cloud for profile p and one account.
func NewFakeCloud(p Profile, email, password string) *FakeCloud {
	priv, _ := rsa.GenerateKey(rand.Reader, 1024)
	h := md5.Sum([]byte(password))
	return &FakeCloud{P: p, Email: email, priv: priv, pwHash: hex.EncodeToString(h[:]), Devices: []map[string]any{
		{"devId": "eb84f7", "name": "Moto", "localKey": "k3y0123456789abc", "productId": "kmsjeqp6slxdjgyd",
			"cloudOnline": true, "dataPointInfo": map[string]any{"dps": map[string]any{"1": true, "9": 0}}},
	}}
}

func (f *FakeCloud) problem(s string) {
	f.mu.Lock()
	if f.Problem == "" {
		f.Problem = s
	}
	f.mu.Unlock()
}

func (f *FakeCloud) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	p, _ := url.ParseQuery(string(body))
	c := &Client{P: f.P}
	fail := func(code, msg string) {
		json.NewEncoder(w).Encode(map[string]any{"success": false, "errorCode": code, "errorMsg": msg})
	}
	if sid := p.Get("sid"); sid != "" {
		if sid != "SID1" {
			fail("USER_SESSION_INVALID", "session expired")
			return
		}
		c.sid, c.ecode = sid, "ECODE1"
	}
	a, sig := p.Get("a"), p.Get("sign")
	p.Del("sign")
	if c.sign(p) != sig {
		f.problem(a + ": bad signature")
	}
	key := c.encKey(p.Get("requestId"), c.sid != "")
	var data map[string]any
	if pd := p.Get("postData"); pd != "" {
		plain, err := open(key, pd)
		if err != nil {
			f.problem(a + ": " + err.Error())
			fail("DECRYPT", "bad body")
			return
		}
		json.Unmarshal(plain, &data)
	}
	var result any
	switch a {
	case "smartlife.m.user.username.token.get":
		result = map[string]any{"token": "TOKEN1", "publicKey": f.priv.N.String(), "exponent": "65537"}
	case "smartlife.m.user.email.password.login":
		pwHex, _ := data["passwd"].(string)
		enc, _ := hex.DecodeString(pwHex)
		pw, err := rsa.DecryptPKCS1v15(nil, f.priv, enc)
		if err != nil || string(pw) != f.pwHash || data["token"] != "TOKEN1" || data["email"] != f.Email {
			fail("USER_PASSWD_WRONG", "Incorrect account or password")
			return
		}
		result = map[string]any{"sid": "SID1", "ecode": "ECODE1", "uid": "U1", "domain": map[string]any{"mobileApiUrl": "http://" + r.Host}}
	case "m.life.home.space.list":
		result = []any{map[string]any{"gid": 42, "name": "Casa"}}
	case "m.life.my.group.device.list":
		if p.Get("gid") != "42" || data["gid"] != float64(42) {
			f.problem("device list without the home id")
		}
		result = f.Devices
	default:
		f.problem("unexpected call " + a)
		fail("API_NOT_FOUND", "unknown api")
		return
	}
	inner, _ := json.Marshal(map[string]any{"result": result, "success": true, "status": "ok"})
	enc, _ := seal(key, inner)
	json.NewEncoder(w).Encode(map[string]any{"result": enc, "t": 1, "sign": "x"})
}
