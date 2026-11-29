package tuya

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/md5"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jose00735/koriot/core/netlog"
)

// Client talks to the vendor cloud as the vendor app would.
type Client struct {
	P        Profile
	DeviceID string // stable per install; NewDeviceID makes one
	Lang     string // e.g. en_US
	TimeZone string // IANA, e.g. America/Bogota
	HTTP     *http.Client
	Trace    func(netlog.Trace) // readable account of each request, secrets masked

	host, sid, ecode, uid string
	now                   func() time.Time
	newID                 func() string
}

// Session is what a sign-in returns; it can be kept to skip the next sign-in.
type Session struct {
	Host  string `json:"host"`
	SID   string `json:"sid"`
	Ecode string `json:"ecode"`
	UID   string `json:"uid"`
}

// Home is one home (Tuya "group") in the account.
type Home struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// Device is one device in a home, as the cloud lists it.
type Device struct {
	ID        string         `json:"dev_id"`
	Name      string         `json:"name"`
	LocalKey  string         `json:"-"`
	ProductID string         `json:"product_id"`
	IP        string         `json:"ip,omitempty"` // public IP the cloud saw, not the LAN one
	MAC       string         `json:"mac,omitempty"`
	UUID      string         `json:"uuid,omitempty"`
	Online    *bool          `json:"online,omitempty"` // nil when the cloud didn't say
	Home      string         `json:"home,omitempty"`
	DPs       map[string]any `json:"dps,omitempty"`
	SubDevice bool           `json:"sub_device,omitempty"` // behind a gateway (BLE/Zigbee)
	GatewayID string         `json:"gateway_id,omitempty"`
}

// Error is a refusal from the cloud (wrong password, expired session…).
type Error struct{ Code, Msg string }

func (e *Error) Error() string {
	if e.Msg != "" && e.Code != "" {
		return e.Msg + " (" + e.Code + ")"
	}
	if e.Msg != "" {
		return e.Msg
	}
	return "the vendor cloud refused the request (" + e.Code + ")"
}

// SessionExpired reports whether err means "sign in again".
func SessionExpired(err error) bool {
	var e *Error
	return errors.As(err, &e) && (e.Code == "USER_SESSION_INVALID" || e.Code == "USER_SESSION_LOSS" || e.Code == "SESSION_INVALID")
}

// NewDeviceID makes a random install id like the app's (44 characters).
func NewDeviceID() string {
	b := make([]byte, 22)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func uuid4() string {
	b := make([]byte, 16)
	rand.Read(b)
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	h := hex.EncodeToString(b)
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

// Resume reuses a saved session.
func (c *Client) Resume(s Session) { c.host, c.sid, c.ecode, c.uid = s.Host, s.SID, s.Ecode, s.UID }

// Session returns the current session (empty before Login).
func (c *Client) Session() Session { return Session{c.host, c.sid, c.ecode, c.uid} }

// signed request parameters, in the SDK's whitelist
var signed = map[string]bool{"a": true, "v": true, "lat": true, "lon": true, "lang": true, "deviceId": true,
	"appVersion": true, "ttid": true, "isH5": true, "h5Token": true, "os": true, "clientId": true, "postData": true,
	"time": true, "requestId": true, "et": true, "n4h5": true, "sid": true, "chKey": true, "sp": true}

func (c *Client) sign(params url.Values) string {
	keys := make([]string, 0, len(params))
	for k := range params {
		if signed[k] && params.Get(k) != "" {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	parts := make([]string, len(keys))
	for i, k := range keys {
		v := params.Get(k)
		if k == "postData" {
			h := md5.Sum([]byte(v))
			s := hex.EncodeToString(h[:])
			v = s[8:16] + s[0:8] + s[24:32] + s[16:24]
		}
		parts[i] = k + "=" + v
	}
	m := hmac.New(sha256.New, []byte(c.P.signKey()))
	m.Write([]byte(strings.Join(parts, "||")))
	return hex.EncodeToString(m.Sum(nil))
}

// encKey is the per-request AES key: HMAC-SHA256 keyed by the request id
// over the signing key (plus the session's ecode once signed in).
func (c *Client) encKey(requestID string, session bool) []byte {
	msg := c.P.signKey()
	if session {
		msg += "_" + c.ecode
	}
	m := hmac.New(sha256.New, []byte(requestID))
	m.Write([]byte(msg))
	return []byte(hex.EncodeToString(m.Sum(nil))[:16])
}

func seal(key, plain []byte) (string, error) {
	blk, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	g, _ := cipher.NewGCM(blk)
	iv := make([]byte, 12)
	rand.Read(iv)
	return base64.StdEncoding.EncodeToString(append(iv, g.Seal(nil, iv, plain, nil)...)), nil
}

func open(key []byte, b64 string) ([]byte, error) {
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil || len(raw) < 12+16 {
		return nil, errors.New("unexpected reply from the vendor cloud")
	}
	blk, _ := aes.NewCipher(key)
	g, _ := cipher.NewGCM(blk)
	out, err := g.Open(nil, raw[:12], raw[12:], nil)
	if err != nil {
		return nil, errors.New("couldn't decrypt the vendor cloud's reply (the app profile may be wrong)")
	}
	if len(out) > 2 && out[0] == 0x1f && out[1] == 0x8b {
		if zr, err := gzip.NewReader(bytes.NewReader(out)); err == nil {
			if b, err := io.ReadAll(zr); err == nil {
				out = b
			}
		}
	}
	return out, nil
}

// Call makes one API request and returns its decoded "result".
func (c *Client) Call(ctx context.Context, api, ver string, data any, extra map[string]string) (json.RawMessage, error) {
	if err := c.P.Ready(); err != nil {
		return nil, err
	}
	session := c.sid != ""
	now, newID := c.now, c.newID
	if now == nil {
		now = time.Now
	}
	if newID == nil {
		newID = uuid4
	}
	host := c.host
	if host == "" {
		host = c.P.Host
	}
	lang, tz := c.Lang, c.TimeZone
	if lang == "" {
		lang = "en_US"
	}
	if tz == "" {
		tz = "UTC"
	}
	rid := newID()
	p := url.Values{}
	set := func(k, v string) {
		if v != "" {
			p.Set(k, v)
		}
	}
	set("a", api)
	set("v", ver)
	set("time", strconv.FormatInt(now().Unix(), 10))
	set("requestId", rid)
	set("clientId", c.P.AppID)
	set("ttid", c.P.ttid())
	set("lang", lang)
	set("os", "Android")
	set("osSystem", "11")
	set("platform", "KorIoT")
	set("appVersion", c.P.AppVersion)
	set("sdkVersion", c.P.SDKVersion)
	set("deviceCoreVersion", c.P.SDKVersion)
	set("deviceId", c.DeviceID)
	set("timeZoneId", tz)
	set("chKey", c.P.chKey())
	set("channel", "oem")
	set("nd", "1")
	set("cp", "gzip")
	set("et", "3")
	set("bizData", `{"customDomainSupport":"1","nd":"1"}`)
	if session {
		set("sid", c.sid)
	}
	for k, v := range extra {
		set(k, v)
	}
	if data != nil {
		plain, err := json.Marshal(data)
		if err != nil {
			return nil, err
		}
		enc, err := seal(c.encKey(rid, session), plain)
		if err != nil {
			return nil, err
		}
		p.Set("postData", enc)
	}
	p.Set("sign", c.sign(p))

	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 20 * time.Second}
	}
	if !strings.Contains(host, "://") {
		host = "https://" + host
	}
	req, err := http.NewRequestWithContext(ctx, "POST", strings.TrimRight(host, "/")+"/api.json", strings.NewReader(p.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("User-Agent", "Thing-UA=APP/Android/"+c.P.AppVersion+"/SDK/"+c.P.SDKVersion)
	start := time.Now()
	if c.Trace != nil {
		f := map[string]any{"host": strings.TrimPrefix(host, "https://"), "api": api, "version": ver, "signed_in": session,
			"encryption": "AES-128-GCM (et=3), HMAC-SHA256 signature"}
		if data != nil {
			f["body"] = mask(data)
		}
		c.Trace(netlog.Trace{Dir: "out", Layer: "cloud", Name: c.P.Vendor, Title: "POST " + api + " v" + ver, Fields: f})
	}
	resp, err := hc.Do(req)
	if err != nil {
		c.trace(api, start, nil, err)
		return nil, fmt.Errorf("couldn't reach the vendor cloud: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("the vendor cloud answered %s", resp.Status)
	}
	var outer struct {
		Result    json.RawMessage `json:"result"`
		Success   *bool           `json:"success"`
		ErrorCode string          `json:"errorCode"`
		ErrorMsg  string          `json:"errorMsg"`
	}
	if err := json.Unmarshal(body, &outer); err != nil {
		return nil, errors.New("unexpected reply from the vendor cloud")
	}
	if outer.ErrorCode != "" || (outer.Success != nil && !*outer.Success) {
		e := &Error{outer.ErrorCode, outer.ErrorMsg}
		c.trace(api, start, nil, e)
		return nil, e
	}
	inner := []byte(outer.Result)
	var enc string
	if json.Unmarshal(outer.Result, &enc) == nil && enc != "" {
		if inner, err = open(c.encKey(rid, session), enc); err != nil {
			return nil, err
		}
	}
	var res struct {
		Result    json.RawMessage `json:"result"`
		Success   *bool           `json:"success"`
		ErrorCode string          `json:"errorCode"`
		ErrorMsg  string          `json:"errorMsg"`
	}
	if err := json.Unmarshal(inner, &res); err != nil {
		return nil, errors.New("unexpected reply from the vendor cloud")
	}
	if res.ErrorCode != "" || (res.Success != nil && !*res.Success) {
		e := &Error{res.ErrorCode, res.ErrorMsg}
		c.trace(api, start, nil, e)
		return nil, e
	}
	if res.Success == nil && res.Result == nil { // already the bare result
		c.trace(api, start, inner, nil)
		return inner, nil
	}
	c.trace(api, start, res.Result, nil)
	return res.Result, nil
}

func (c *Client) trace(api string, start time.Time, result json.RawMessage, err error) {
	if c.Trace == nil {
		return
	}
	t := netlog.Trace{Dir: "in", Layer: "cloud", Name: c.P.Vendor, Title: api,
		Fields: map[string]any{"ms": time.Since(start).Milliseconds()}}
	if err != nil {
		t.Err = err.Error()
		t.Title += " failed"
	} else {
		var v any
		if json.Unmarshal(result, &v) == nil {
			t.Fields["result"] = mask(v)
		}
		t.Title += " ok"
	}
	c.Trace(t)
}

// secret fields never shown in the console
var secretKeys = map[string]bool{"passwd": true, "password": true, "localKey": true, "local_key": true, "secKey": true,
	"sid": true, "ecode": true, "token": true, "pbKey": true, "publicKey": true, "accessToken": true, "refreshToken": true}

func mask(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			if secretKeys[k] {
				out[k] = "••••"
			} else {
				out[k] = mask(val)
			}
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = mask(val)
		}
		return out
	default:
		b, err := json.Marshal(v)
		if err != nil {
			return v
		}
		var g any
		if json.Unmarshal(b, &g) == nil {
			if _, isMap := g.(map[string]any); isMap {
				return mask(g)
			}
			if _, isArr := g.([]any); isArr {
				return mask(g)
			}
		}
		return v
	}
}

// Login signs in with the account's email and password. The password is
// RSA-encrypted with a one-time key from the cloud and never stored.
func (c *Client) Login(ctx context.Context, email, password, countryCode string) error {
	c.sid, c.ecode, c.uid = "", "", ""
	raw, err := c.Call(ctx, "smartlife.m.user.username.token.get", "2.0",
		map[string]any{"countryCode": countryCode, "isUid": false, "username": email}, nil)
	if err != nil {
		return err
	}
	var tok struct{ Exponent, PublicKey, Token string }
	if err := json.Unmarshal(raw, &tok); err != nil || tok.Token == "" {
		return errors.New("the vendor cloud didn't hand out a sign-in token")
	}
	pw, err := encryptPassword(tok.PublicKey, tok.Exponent, password)
	if err != nil {
		return err
	}
	raw, err = c.Call(ctx, "smartlife.m.user.email.password.login", "3.0", map[string]any{
		"countryCode": countryCode, "email": email, "ifencrypt": 1, "options": `{"group": 1}`,
		"passwd": pw, "token": tok.Token}, nil)
	if err != nil {
		return err
	}
	var u struct {
		SID, Ecode, UID string
		Domain          struct {
			MobileAPIURL string `json:"mobileApiUrl"`
		}
	}
	if err := json.Unmarshal(raw, &u); err != nil || u.SID == "" {
		return errors.New("the sign-in didn't return a session")
	}
	c.sid, c.ecode, c.uid = u.SID, u.Ecode, u.UID
	if h := u.Domain.MobileAPIURL; h != "" {
		c.host = h
	}
	return nil
}

func encryptPassword(modulus, exponent, password string) (string, error) {
	n, ok := new(big.Int).SetString(modulus, 10)
	if !ok {
		return "", errors.New("the vendor cloud sent an unreadable sign-in key")
	}
	e, err := strconv.Atoi(exponent)
	if err != nil || e <= 1 {
		e = 65537
	}
	h := md5.Sum([]byte(password))
	out, err := rsa.EncryptPKCS1v15(rand.Reader, &rsa.PublicKey{N: n, E: e}, []byte(hex.EncodeToString(h[:])))
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(out), nil
}

// Homes lists the account's homes.
func (c *Client) Homes(ctx context.Context) ([]Home, error) {
	raw, err := c.Call(ctx, "m.life.home.space.list", "1.0", nil, nil)
	if err != nil {
		return nil, err
	}
	var hs []struct {
		GID  int64 `json:"gid"`
		Name string
	}
	if err := json.Unmarshal(raw, &hs); err != nil {
		return nil, errors.New("unexpected home list from the vendor cloud")
	}
	out := make([]Home, len(hs))
	for i, h := range hs {
		out[i] = Home{h.GID, h.Name}
	}
	return out, nil
}

type rawDevice struct {
	DevID, Name, LocalKey, ProductID, IP, MAC, UUID string
	CloudOnline                                     *bool
	IsOnline                                        *bool
	DPs                                             map[string]any
	DataPointInfo                                   struct{ DPs map[string]any }
	DeviceTopo                                      struct {
		ParentDevID string `json:"parentDevId"`
	}
}

// Devices lists the devices of one home, with their local keys.
func (c *Client) Devices(ctx context.Context, h Home) ([]Device, error) {
	gid := strconv.FormatInt(h.ID, 10)
	raw, err := c.Call(ctx, "m.life.my.group.device.list", "2.2", map[string]any{"gid": h.ID}, map[string]string{"gid": gid})
	if err != nil {
		raw, err = c.Call(ctx, "tuya.m.my.group.device.list", "1.0", nil, map[string]string{"gid": gid})
		if err != nil {
			return nil, err
		}
	}
	var rs []rawDevice
	if err := json.Unmarshal(raw, &rs); err != nil {
		return nil, errors.New("unexpected device list from the vendor cloud")
	}
	out := make([]Device, 0, len(rs))
	for _, r := range rs {
		d := Device{ID: r.DevID, Name: r.Name, LocalKey: r.LocalKey, ProductID: r.ProductID, IP: r.IP,
			MAC: r.MAC, UUID: r.UUID, Home: h.Name, DPs: r.DataPointInfo.DPs, GatewayID: r.DeviceTopo.ParentDevID}
		if d.DPs == nil {
			d.DPs = r.DPs
		}
		d.SubDevice = d.GatewayID != ""
		if r.CloudOnline != nil {
			d.Online = r.CloudOnline
		} else if r.IsOnline != nil {
			d.Online = r.IsOnline
		}
		out = append(out, d)
	}
	return out, nil
}
