// Package ewelink talks to the eWeLink (CoolKit) cloud the way the official
// Android app does (v5.30.0, appid Uw83…): signed HTTP calls for the account
// and the device list, and the long-lived websocket that carries switch
// commands and the device's live readings.
//
// Recipe (from the tagged capture, 2026-11-29):
//   - every call: x-ck-appid, x-ck-nonce (8 chars), and Authorization
//     "Sign base64(HMAC-SHA256(appSecret, body))" before sign-in (GET: the
//     query's k=v pairs sorted and joined with &), "Bearer <at>" after.
//   - sign-in body is {"encryptedData": base64(AES-128-CBC(json))} with
//     key = SHA-256(appSecret)[:16] and IV = "00000000"+nonce, plus header
//     x-ck-encryption: true.
package ewelink

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jose00735/koriot/core/netlog"
)

// The official app's identity. Using it makes KorIoT look like the app to the
// cloud (the cloud limits what other app ids may read, e.g. live power).
const (
	AppID      = "Uw83EKZFxdif7XFXEsrpduz5YyjP7nTl"
	AppSecret  = "mXLOjea0woSMvK9gw7Fjsy7YlFO4iSu6"
	AppVersion = "5.30.0"
	Model      = "KorIoT"
	ROM        = "11"
)

// Session is what a sign-in gives; it is enough to use the cloud later.
type Session struct {
	Region string `json:"region"`           // us, eu, as, cn
	AT     string `json:"at"`               // access token
	RT     string `json:"rt"`               // refresh token
	APIKey string `json:"apikey"`           // the account's id
	Email  string `json:"email,omitempty"`  // shown in the UI
	Phone  string `json:"phone,omitempty"`  // shown in the UI
	Since  int64  `json:"since,omitempty"`  // unix time of sign-in or refresh
}

// Client calls the cloud for one account.
type Client struct {
	S      Session
	HTTP   *http.Client
	Trace  func(netlog.Trace)
	Base   func(region string) string // override for tests
	OnAuth func(Session)              // called when tokens are refreshed
	mu     sync.Mutex
}

// Error is an eWeLink error answer.
type Error struct {
	Code int
	Msg  string
}

func (e *Error) Error() string {
	switch e.Code {
	case 10001, 10014:
		return "eWeLink rejected the email/phone or password"
	case 10003:
		return "eWeLink doesn't know this account (check the country)"
	case 401, 402, 406:
		return "the eWeLink session expired, sign in again"
	}
	if e.Msg != "" {
		return fmt.Sprintf("eWeLink: %s (%d)", e.Msg, e.Code)
	}
	return fmt.Sprintf("eWeLink error %d", e.Code)
}

// Expired reports a session that needs a new sign-in or refresh.
func Expired(err error) bool {
	var e *Error
	return errors.As(err, &e) && (e.Code == 401 || e.Code == 402 || e.Code == 406)
}

// APIBase is the HTTPS base of a region.
func APIBase(region string) string {
	switch region {
	case "cn":
		return "https://cn-apia.coolkit.cn"
	case "eu", "as", "us":
		return "https://" + region + "-apia.coolkit.cc"
	}
	return "https://us-apia.coolkit.cc"
}

func (c *Client) base(region string) string {
	if c.Base != nil {
		return c.Base(region)
	}
	return APIBase(region)
}

func (c *Client) hc() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Timeout: 20 * time.Second}
}

// Nonce is 8 lowercase letters and digits, like the app's.
func Nonce() string {
	const abc = "abcdefghijklmnopqrstuvwxyz0123456789"
	b := make([]byte, 8)
	rand.Read(b)
	for i := range b {
		b[i] = abc[int(b[i])%len(abc)]
	}
	return string(b)
}

// Sign is the pre-sign-in Authorization value for a body or a query.
func Sign(msg string) string {
	m := hmac.New(sha256.New, []byte(AppSecret))
	m.Write([]byte(msg))
	return "Sign " + base64.StdEncoding.EncodeToString(m.Sum(nil))
}

// SortedQuery is what GET requests sign.
func SortedQuery(rawQuery string) string {
	if rawQuery == "" {
		return ""
	}
	p := strings.Split(rawQuery, "&")
	sort.Strings(p)
	return strings.Join(p, "&")
}

func loginKey() []byte {
	s := sha256.Sum256([]byte(AppSecret))
	return s[:16]
}

// EncryptLogin builds the sign-in body.
func EncryptLogin(plain []byte, nonce string) (string, error) {
	blk, err := aes.NewCipher(loginKey())
	if err != nil {
		return "", err
	}
	pad := 16 - len(plain)%16
	buf := append(append([]byte{}, plain...), bytes.Repeat([]byte{byte(pad)}, pad)...)
	cipher.NewCBCEncrypter(blk, []byte("00000000"+nonce)).CryptBlocks(buf, buf)
	return base64.StdEncoding.EncodeToString(buf), nil
}

// DecryptLogin undoes EncryptLogin (tests, capture tools).
func DecryptLogin(b64, nonce string) ([]byte, error) {
	ct, err := base64.StdEncoding.DecodeString(b64)
	if err != nil || len(ct) == 0 || len(ct)%16 != 0 {
		return nil, errors.New("bad encryptedData")
	}
	blk, _ := aes.NewCipher(loginKey())
	cipher.NewCBCDecrypter(blk, []byte("00000000"+nonce)).CryptBlocks(ct, ct)
	p := int(ct[len(ct)-1])
	if p < 1 || p > 16 || p > len(ct) {
		return nil, errors.New("bad padding")
	}
	return ct[:len(ct)-p], nil
}

var secretFields = map[string]bool{"at": true, "rt": true, "password": true, "apikey": true, "devicekey": true,
	"email": true, "phoneNumber": true, "encryptedData": true, "staMac": true, "mac": true, "bssid": true, "ssid": true}

// Mask hides secrets in a decoded JSON value for traces.
func Mask(v any) any {
	switch x := v.(type) {
	case map[string]any:
		o := make(map[string]any, len(x))
		for k, vv := range x {
			if secretFields[k] {
				o[k] = "••••"
			} else {
				o[k] = Mask(vv)
			}
		}
		return o
	case []any:
		o := make([]any, len(x))
		for i, vv := range x {
			o[i] = Mask(vv)
		}
		return o
	}
	return v
}

func (c *Client) trace(dir, title string, body []byte, start time.Time, err error) {
	if c.Trace == nil {
		return
	}
	f := map[string]any{}
	if dir == "in" {
		f["ms"] = time.Since(start).Milliseconds()
	}
	var v any
	if len(body) > 0 && json.Unmarshal(body, &v) == nil {
		f["body"] = Mask(v)
	}
	t := netlog.Trace{Dir: dir, Layer: "cloud", Name: "eWeLink", Title: title, Fields: f}
	if err != nil {
		t.Err = err.Error()
	}
	c.Trace(t)
}

// do sends one call. auth: "sign" (pre sign-in) or "bearer".
func (c *Client) do(ctx context.Context, method, region, path string, body any, auth string, encrypt bool) (json.RawMessage, error) {
	u := c.base(region) + path
	nonce := Nonce()
	var raw []byte
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		if encrypt {
			enc, err := EncryptLogin(b, nonce)
			if err != nil {
				return nil, err
			}
			b, _ = json.Marshal(map[string]string{"encryptedData": enc})
		}
		raw = b
	}
	req, err := http.NewRequestWithContext(ctx, method, u, bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-ck-appid", AppID)
	req.Header.Set("x-ck-nonce", nonce)
	req.Header.Set("User-Agent", "eWeLink_Android/v"+AppVersion)
	req.Header.Set("package-name", "com.coolkit")
	if encrypt {
		req.Header.Set("x-ck-encryption", "true")
	}
	if auth == "bearer" {
		c.mu.Lock()
		at := c.S.AT
		c.mu.Unlock()
		req.Header.Set("Authorization", "Bearer "+at)
	} else if method == http.MethodGet {
		req.Header.Set("Authorization", Sign(SortedQuery(req.URL.RawQuery)))
	} else {
		req.Header.Set("Authorization", Sign(string(raw)))
	}
	start := time.Now()
	title := method + " " + strings.SplitN(path, "?", 2)[0]
	if encrypt {
		c.trace("out", title, nil, start, nil) // the body holds the password
	} else {
		c.trace("out", title, raw, start, nil)
	}
	resp, err := c.hc().Do(req)
	if err != nil {
		c.trace("in", title, nil, start, err)
		return nil, fmt.Errorf("couldn't reach eWeLink: %w", err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if resp.StatusCode != 200 {
		e := fmt.Errorf("eWeLink answered %s", resp.Status)
		c.trace("in", title, nil, start, e)
		return nil, e
	}
	var out struct {
		Error int             `json:"error"`
		Msg   string          `json:"msg"`
		Data  json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(b, &out); err != nil {
		c.trace("in", title, nil, start, err)
		return nil, fmt.Errorf("eWeLink sent something unexpected: %w", err)
	}
	if out.Error != 0 {
		e := &Error{Code: out.Error, Msg: out.Msg}
		c.trace("in", title, b, start, e)
		return out.Data, e
	}
	c.trace("in", title, b, start, nil)
	if len(out.Data) == 0 { // some answers (dispatch) put everything at the top level
		return b, nil
	}
	return out.Data, nil
}

// call is a bearer call that refreshes the session once if it expired.
func (c *Client) call(ctx context.Context, method, path string, body any) (json.RawMessage, error) {
	data, err := c.do(ctx, method, c.S.Region, path, body, "bearer", false)
	if Expired(err) && c.S.RT != "" {
		if c.Refresh(ctx) == nil {
			return c.do(ctx, method, c.S.Region, path, body, "bearer", false)
		}
	}
	return data, err
}

func clientInfo(m map[string]any) map[string]any {
	m["os"], m["model"], m["romVersion"], m["appVersion"] = "Android", Model, ROM, AppVersion
	return m
}

// Region asks which region an account's country lives in ("57" for Colombia).
func (c *Client) Region(ctx context.Context, countryCode string) (string, error) {
	q := url.Values{}
	q.Set("countryCode", strings.TrimPrefix(countryCode, "+"))
	q.Set("os", "Android")
	q.Set("model", Model)
	q.Set("romVersion", ROM)
	q.Set("appVersion", AppVersion)
	base := "https://apia.coolkit.cn"
	if c.Base != nil {
		base = c.Base("")
	}
	saved := c.Base
	c.Base = func(string) string { return base }
	data, err := c.do(ctx, http.MethodGet, "", "/v2/utils/get-region?"+q.Encode(), nil, "sign", false)
	c.Base = saved
	if err != nil {
		return "", err
	}
	var r struct {
		Region string `json:"region"`
	}
	json.Unmarshal(data, &r)
	if r.Region == "" {
		return "", errors.New("eWeLink didn't say which region this country uses")
	}
	return r.Region, nil
}

// Login signs in with an email (or a phone number starting with +) and a
// password. countryCode is like "+57". The password is never stored.
func (c *Client) Login(ctx context.Context, account, password, countryCode string) (Session, error) {
	if !strings.HasPrefix(countryCode, "+") {
		countryCode = "+" + countryCode
	}
	region := c.S.Region
	if region == "" {
		if r, err := c.Region(ctx, countryCode); err == nil {
			region = r
		} else {
			region = "us"
		}
	}
	body := clientInfo(map[string]any{"lang": "en", "countryCode": countryCode, "password": password})
	phone := strings.HasPrefix(account, "+")
	if phone {
		body["phoneNumber"] = account
	} else {
		body["email"] = account
	}
	var data json.RawMessage
	var err error
	for try := 0; try < 2; try++ {
		data, err = c.do(ctx, http.MethodPost, region, "/v2/user/login", body, "sign", true)
		var e *Error
		if errors.As(err, &e) && e.Code == 10004 { // wrong region: the answer names the right one
			var r struct {
				Region string `json:"region"`
			}
			if json.Unmarshal(data, &r) == nil && r.Region != "" && r.Region != region {
				region = r.Region
				continue
			}
		}
		break
	}
	if err != nil {
		return Session{}, err
	}
	var r struct {
		AT     string `json:"at"`
		RT     string `json:"rt"`
		Region string `json:"region"`
		User   struct {
			APIKey string `json:"apikey"`
			Email  string `json:"email"`
		} `json:"user"`
	}
	if err := json.Unmarshal(data, &r); err != nil || r.AT == "" {
		return Session{}, errors.New("eWeLink accepted the sign-in but sent no session")
	}
	if r.Region != "" {
		region = r.Region
	}
	s := Session{Region: region, AT: r.AT, RT: r.RT, APIKey: r.User.APIKey, Since: time.Now().Unix()}
	if phone {
		s.Phone = account
	} else {
		s.Email = account
	}
	c.mu.Lock()
	c.S = s
	c.mu.Unlock()
	return s, nil
}

// Refresh trades the refresh token for new tokens.
func (c *Client) Refresh(ctx context.Context) error {
	data, err := c.do(ctx, http.MethodPost, c.S.Region, "/v2/user/refresh", map[string]string{"rt": c.S.RT}, "bearer", false)
	if err != nil {
		return err
	}
	var r struct {
		AT string `json:"at"`
		RT string `json:"rt"`
	}
	if json.Unmarshal(data, &r) != nil || r.AT == "" {
		return errors.New("eWeLink didn't refresh the session")
	}
	c.mu.Lock()
	c.S.AT, c.S.RT, c.S.Since = r.AT, r.RT, time.Now().Unix()
	s := c.S
	c.mu.Unlock()
	if c.OnAuth != nil {
		c.OnAuth(s)
	}
	return nil
}

// Logout ends the session on the cloud.
func (c *Client) Logout(ctx context.Context) error {
	_, err := c.do(ctx, http.MethodDelete, c.S.Region, "/v2/user/logout", nil, "bearer", false)
	return err
}

// Device is one eWeLink device in the account.
type Device struct {
	ID           string         `json:"deviceid"`
	Name         string         `json:"name"`
	APIKey       string         `json:"apikey"`    // the owner's account id (needed in commands)
	DeviceKey    string         `json:"devicekey"` // LAN encryption key
	UIID         int            `json:"uiid"`
	Model        string         `json:"model"`         // e.g. SN-ESP32D0-POWR3-01
	ProductModel string         `json:"product_model"` // e.g. POWR320D
	Brand        string         `json:"brand"`
	Online       bool           `json:"online"`
	Room         string         `json:"room,omitempty"`
	Home         string         `json:"home,omitempty"`
	Firmware     string         `json:"firmware,omitempty"`
	Params       map[string]any `json:"params"`
}

type thing struct {
	ItemType int `json:"itemType"`
	ItemData struct {
		Name      string `json:"name"`
		DeviceID  string `json:"deviceid"`
		APIKey    string `json:"apikey"`
		DeviceKey string `json:"devicekey"`
		Online    bool   `json:"online"`
		Brand     string `json:"brandName"`
		Product   string `json:"productModel"`
		Extra     struct {
			UIID  int    `json:"uiid"`
			Model string `json:"model"`
		} `json:"extra"`
		Family struct {
			FamilyID string `json:"familyid"`
			RoomID   string `json:"roomid"`
		} `json:"family"`
		Params map[string]any `json:"params"`
	} `json:"itemData"`
}

func (t thing) device(homes map[string]string, rooms map[string]string) Device {
	d := t.ItemData
	dev := Device{ID: d.DeviceID, Name: d.Name, APIKey: d.APIKey, DeviceKey: d.DeviceKey, UIID: d.Extra.UIID,
		Model: d.Extra.Model, ProductModel: d.Product, Brand: d.Brand, Online: d.Online, Params: d.Params,
		Home: homes[d.Family.FamilyID], Room: rooms[d.Family.RoomID]}
	if fw, ok := d.Params["fwVersion"].(string); ok {
		dev.Firmware = fw
	}
	return dev
}

// Devices lists the account's devices (all homes the app shows).
func (c *Client) Devices(ctx context.Context) ([]Device, error) {
	// homepage wants the app details nested in clientInfo (and rejects them
	// at the top level: "appVersion is not allowed")
	imei := sha256.Sum256([]byte("koriot-" + c.S.APIKey))
	data, err := c.call(ctx, http.MethodPost, "/v2/homepage", map[string]any{
		"clientInfo": clientInfo(map[string]any{"imei": hexs(imei[:8])}),
		"lang":       "en", "getFamily": map[string]any{}, "getThing": map[string]any{"num": 300},
	})
	if err != nil {
		return nil, err
	}
	var r struct {
		FamilyInfo struct {
			FamilyList []struct {
				ID       string `json:"id"`
				Name     string `json:"name"`
				RoomList []struct {
					ID   string `json:"id"`
					Name string `json:"name"`
				} `json:"roomList"`
			} `json:"familyList"`
		} `json:"familyInfo"`
		ThingInfo struct {
			ThingList []thing `json:"thingList"`
		} `json:"thingInfo"`
	}
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, fmt.Errorf("eWeLink device list: %w", err)
	}
	homes, rooms := map[string]string{}, map[string]string{}
	for _, f := range r.FamilyInfo.FamilyList {
		homes[f.ID] = f.Name
		for _, rm := range f.RoomList {
			rooms[rm.ID] = rm.Name
		}
	}
	var out []Device
	for _, t := range r.ThingInfo.ThingList {
		if t.ItemType == 1 || t.ItemType == 2 { // 1 own, 2 shared with this account
			out = append(out, t.device(homes, rooms))
		}
	}
	return out, nil
}

// Device fetches one device's current state.
func (c *Client) Device(ctx context.Context, id string) (Device, error) {
	data, err := c.call(ctx, http.MethodPost, "/v2/device/thing", clientInfo(map[string]any{
		"thingList": []map[string]any{{"itemType": 1, "id": id}},
	}))
	if err != nil {
		return Device{}, err
	}
	var r struct {
		ThingList []thing `json:"thingList"`
	}
	json.Unmarshal(data, &r)
	for _, t := range r.ThingList {
		if t.ItemData.DeviceID == id {
			return t.device(nil, nil), nil
		}
	}
	return Device{}, fmt.Errorf("eWeLink doesn't list device %s in this account", id)
}

// Rename changes the device's name in the account.
func (c *Client) Rename(ctx context.Context, id, name string) error {
	_, err := c.call(ctx, http.MethodPost, "/v2/device/update-info", clientInfo(map[string]any{"deviceid": id, "name": name}))
	return err
}

// Dispatch says which websocket server to use.
func (c *Client) Dispatch(ctx context.Context) (string, error) {
	host := "https://" + c.S.Region + "-dispa.coolkit.cc"
	if c.S.Region == "cn" {
		host = "https://cn-dispa.coolkit.cn"
	}
	if c.Base != nil {
		host = c.Base(c.S.Region)
	}
	saved := c.Base
	c.Base = func(string) string { return host }
	data, err := c.do(ctx, http.MethodPost, c.S.Region, "/dispatch/app", clientInfo(map[string]any{}), "bearer", false)
	c.Base = saved
	if err != nil {
		return "", err
	}
	var r struct {
		Domain string `json:"domain"`
		Port   int    `json:"port"`
	}
	json.Unmarshal(data, &r)
	if r.Domain == "" {
		return "", errors.New("eWeLink gave no websocket server")
	}
	if r.Port == 0 {
		r.Port = 443
	}
	return fmt.Sprintf("wss://%s:%d/api/ws", r.Domain, r.Port), nil
}

func hexs(b []byte) string {
	const h = "0123456789abcdef"
	out := make([]byte, 0, len(b)*2)
	for _, x := range b {
		out = append(out, h[x>>4], h[x&15])
	}
	return string(out)
}
