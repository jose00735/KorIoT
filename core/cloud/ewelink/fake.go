package ewelink

import (
	"bufio"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
)

// FakeCloud is a stand-in eWeLink cloud for tests and demos: it checks the
// signature and the sign-in encryption exactly like the real one would and
// serves one POWR3 ("Casa POWR3", deviceid 1000000001).
type FakeCloud struct {
	Srv      *httptest.Server
	Email    string
	Password string
	mu       sync.Mutex
	Params   map[string]any
	Hours    string // hoursKwhData, newest hour first
	Updates  []map[string]any
	conns    []*wsConn
	LoggedIn bool
}

const FakeDevice = "1000000001"
const FakeDeviceKey = "0f4e7a1c-3b2d-4c5e-9a8b-7d6c5b4a3f21"

// NewFakeCloud starts the server.
func NewFakeCloud(email, password string) *FakeCloud {
	f := &FakeCloud{Email: email, Password: password, Params: map[string]any{
		"switches": []any{map[string]any{"switch": "on", "outlet": float64(0)}},
		"configure": []any{map[string]any{"startup": "off", "outlet": float64(0)}},
		"power": float64(104817), "voltage": float64(11979), "current": float64(875),
		"dayKwh": float64(500), "monthKwh": float64(30000), "fwVersion": "1.2.0",
	}}
	f.Srv = httptest.NewServer(http.HandlerFunc(f.serve))
	return f
}

// Base is for Client.Base.
func (f *FakeCloud) Base(string) string { return f.Srv.URL }

// WSURL is the socket address.
func (f *FakeCloud) WSURL() string { return "ws" + strings.TrimPrefix(f.Srv.URL, "http") + "/api/ws" }

func reply(w http.ResponseWriter, code int, data any) {
	json.NewEncoder(w).Encode(map[string]any{"error": code, "msg": "", "data": data})
}

func (f *FakeCloud) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	if r.URL.Path == "/api/ws" {
		f.ws(w, r)
		return
	}
	if r.Header.Get("x-ck-appid") != AppID || len(r.Header.Get("x-ck-nonce")) != 8 {
		reply(w, 400, nil)
		return
	}
	auth := r.Header.Get("Authorization")
	bearer := auth == "Bearer fake-at"
	switch r.URL.Path {
	case "/v2/utils/get-region":
		if auth != Sign(SortedQuery(r.URL.RawQuery)) {
			reply(w, 401, nil)
			return
		}
		reply(w, 0, map[string]any{"region": "us"})
	case "/v2/user/login":
		if auth != Sign(string(body)) || r.Header.Get("x-ck-encryption") != "true" {
			reply(w, 401, nil)
			return
		}
		var outer struct {
			EncryptedData string `json:"encryptedData"`
		}
		json.Unmarshal(body, &outer)
		plain, err := DecryptLogin(outer.EncryptedData, r.Header.Get("x-ck-nonce"))
		var in map[string]any
		if err != nil || json.Unmarshal(plain, &in) != nil {
			reply(w, 400, nil)
			return
		}
		if in["email"] != f.Email || in["password"] != f.Password {
			reply(w, 10001, nil)
			return
		}
		f.mu.Lock()
		f.LoggedIn = true
		f.mu.Unlock()
		reply(w, 0, map[string]any{"at": "fake-at", "rt": "fake-rt", "region": "us",
			"user": map[string]any{"apikey": "fake-apikey", "email": f.Email}})
	case "/v2/user/refresh":
		reply(w, 0, map[string]any{"at": "fake-at", "rt": "fake-rt"})
	case "/v2/user/logout":
		if !bearer {
			reply(w, 401, nil)
			return
		}
		reply(w, 0, map[string]any{})
	case "/v2/homepage", "/v2/device/thing":
		if !bearer {
			reply(w, 401, nil)
			return
		}
		if r.URL.Path == "/v2/homepage" {
			var in map[string]any
			json.Unmarshal(body, &in)
			if _, bad := in["appVersion"]; bad {
				json.NewEncoder(w).Encode(map[string]any{"error": 400, "msg": `"appVersion" is not allowed`, "data": map[string]any{}})
				return
			}
			if ci, _ := in["clientInfo"].(map[string]any); ci["appVersion"] == nil {
				reply(w, 400, nil)
				return
			}
		}
		f.mu.Lock()
		params := clone(f.Params)
		f.mu.Unlock()
		item := map[string]any{"itemType": 1, "itemData": map[string]any{
			"name": "Casa POWR3", "deviceid": FakeDevice, "apikey": "fake-apikey", "devicekey": FakeDeviceKey,
			"online": true, "brandName": "SONOFF", "productModel": "POWR320D",
			"extra": map[string]any{"uiid": 190, "model": "SN-ESP32D0-POWR3-01"},
			"family": map[string]any{"familyid": "h1", "roomid": "r1"}, "params": params}}
		if r.URL.Path == "/v2/device/thing" {
			reply(w, 0, map[string]any{"thingList": []any{item}})
			return
		}
		reply(w, 0, map[string]any{
			"familyInfo": map[string]any{"familyList": []any{map[string]any{"id": "h1", "name": "My Home",
				"roomList": []any{map[string]any{"id": "r1", "name": "Livingroom"}}}}},
			"thingInfo": map[string]any{"thingList": []any{item}}})
	case "/v2/device/update-info":
		reply(w, 0, map[string]any{})
	case "/dispatch/app":
		json.NewEncoder(w).Encode(map[string]any{"error": 0, "reason": "ok", "domain": strings.TrimPrefix(f.Srv.URL, "http://"), "port": 0})
	default:
		reply(w, 404, nil)
	}
}

func clone(m map[string]any) map[string]any {
	b, _ := json.Marshal(m)
	var o map[string]any
	json.Unmarshal(b, &o)
	return o
}

func (f *FakeCloud) ws(w http.ResponseWriter, r *http.Request) {
	key := r.Header.Get("Sec-WebSocket-Key")
	hj, ok := w.(http.Hijacker)
	if !ok || key == "" {
		http.Error(w, "no", 400)
		return
	}
	c, brw, err := hj.Hijack()
	if err != nil {
		return
	}
	h := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	fmt.Fprintf(brw, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\n\r\n",
		base64.StdEncoding.EncodeToString(h[:]))
	brw.Flush()
	ws := &wsConn{c: c, br: bufio.NewReader(brw), server: true}
	f.mu.Lock()
	f.conns = append(f.conns, ws)
	f.mu.Unlock()
	defer c.Close()
	for {
		msg, err := ws.read()
		if err != nil {
			return
		}
		if string(msg) == "ping" {
			ws.write(1, []byte("pong"))
			continue
		}
		var m map[string]any
		json.Unmarshal(msg, &m)
		switch m["action"] {
		case "userOnline":
			code := 0
			if m["at"] != "fake-at" {
				code = 401
			}
			b, _ := json.Marshal(map[string]any{"error": code, "apikey": "fake-apikey", "config": map[string]any{"hb": 1, "hbInterval": 145}, "sequence": m["sequence"]})
			ws.write(1, b)
		case "update":
			p, _ := m["params"].(map[string]any)
			f.mu.Lock()
			f.Updates = append(f.Updates, p)
			resp := map[string]any{"error": 0, "deviceid": m["deviceid"], "sequence": m["sequence"]}
			if q, ok := p["getHoursKwh"].(map[string]any); ok {
				s, _ := q["start"].(float64)
				e, _ := q["end"].(float64)
				data := ""
				for i := int(s); i <= int(e); i++ {
					if 3*i+3 <= len(f.Hours) {
						data += f.Hours[3*i : 3*i+3]
					} else {
						data += "000"
					}
				}
				resp["config"] = map[string]any{"hoursKwhData": data}
			}
			var push map[string]any
			if sw, ok := p["switches"]; ok {
				f.Params["switches"] = sw
				push = map[string]any{"switches": sw}
			}
			if _, ok := p["uiActive"]; ok {
				push = map[string]any{"power": f.Params["power"], "voltage": f.Params["voltage"], "current": f.Params["current"],
					"dayKwh": f.Params["dayKwh"], "monthKwh": f.Params["monthKwh"]}
			}
			f.mu.Unlock()
			b, _ := json.Marshal(resp)
			ws.write(1, b)
			if push != nil {
				b, _ := json.Marshal(map[string]any{"action": "update", "deviceid": m["deviceid"], "userAgent": "device", "params": push})
				ws.write(1, b)
			}
		}
	}
}

// Push sends a device update to every connected socket (as if the device reported).
func (f *FakeCloud) Push(params map[string]any) {
	b, _ := json.Marshal(map[string]any{"action": "update", "deviceid": FakeDevice, "userAgent": "device", "params": params})
	f.mu.Lock()
	conns := append([]*wsConn{}, f.conns...)
	f.mu.Unlock()
	for _, c := range conns {
		c.write(1, b)
	}
}

// Close stops the server.
func (f *FakeCloud) Close() {
	f.mu.Lock()
	for _, c := range f.conns {
		c.c.Close()
	}
	f.mu.Unlock()
	f.Srv.Close()
}
