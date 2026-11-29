package tuya

import (
	"bufio"
	"context"
	"encoding/json"
	"github.com/jose00735/koriot/core/netlog"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var testProfile = Profile{Vendor: "Test", Package: "com.example.app", AppID: "appid0123456789abcde",
	AppSecret: "secret0123456789secret0123456789", CertSHA256: "AA:BB:CC", BMPKey: "bmpkey0123456789bmpkey0123456789",
	AppVersion: "1.0.0", SDKVersion: "7.9.0", Host: "placeholder"}

func TestSignInAndList(t *testing.T) {
	f := NewFakeCloud(testProfile, "jose@example.com", "hunter2")
	srv := httptest.NewServer(f)
	defer srv.Close()
	p := testProfile
	p.Host = srv.URL
	var traces []netlog.Trace
	c := &Client{P: p, DeviceID: NewDeviceID(), Trace: func(t netlog.Trace) { traces = append(traces, t) }}
	ctx := context.Background()
	if err := c.Login(ctx, "jose@example.com", "wrong", "57"); err == nil || !strings.Contains(err.Error(), "Incorrect account") {
		t.Fatalf("wrong password: %v", err)
	}
	if err := c.Login(ctx, "jose@example.com", "hunter2", "57"); err != nil {
		t.Fatal(err)
	}
	if f.Problem != "" {
		t.Fatal(f.Problem)
	}
	homes, err := c.Homes(ctx)
	if err != nil || len(homes) != 1 || homes[0].ID != 42 {
		t.Fatalf("homes %v %v", homes, err)
	}
	devs, err := c.Devices(ctx, homes[0])
	if err != nil || len(devs) != 1 {
		t.Fatalf("devices %v %v", devs, err)
	}
	d := devs[0]
	if d.ID != "eb84f7" || d.LocalKey != "k3y0123456789abc" || d.ProductID != "kmsjeqp6slxdjgyd" || d.Online == nil || !*d.Online || d.Home != "Casa" || d.DPs["1"] != true {
		t.Fatalf("device %+v", d)
	}
	all, _ := json.Marshal(traces)
	if len(traces) < 8 || strings.Contains(string(all), "k3y0123456789abc") || strings.Contains(string(all), "SID1") || strings.Contains(string(all), "TOKEN1") {
		t.Fatalf("traces leak secrets or are missing: %s", all)
	}
	c.Resume(Session{Host: srv.URL, SID: "old"})
	if _, err := c.Homes(ctx); !SessionExpired(err) {
		t.Fatalf("expired session not reported: %v", err)
	}
}

func TestProfileFromSecrets(t *testing.T) {
	key := testProfile.signKey()
	c := &Client{P: Profile{SignKey: key}}
	in := url.Values{"a": {"x"}, "time": {"1"}}
	file := map[string]any{
		"package": "com.example.app", "versionName": "1.2.4", "appId": testProfile.AppID, "appSecret": testProfile.AppSecret,
		"memory": []any{
			map[string]any{"text": "··" + testProfile.AppSecret + "··"},
			map[string]any{"text": "··xx:BB:CC_" + testProfile.BMPKey + "_" + testProfile.AppSecret + "··"},
			map[string]any{"text": "·b·" + key + "_0123456789abcdef··"},
		},
		"signs": []any{map[string]any{"input": "a=x||time=1", "sign": c.sign(in)}},
	}
	b, _ := json.Marshal(file)
	p, err := ProfileFromSecrets(b, Profile{Vendor: "Test", Host: "h", SDKVersion: "7.9.0"})
	if err != nil {
		t.Fatal(err)
	}
	if p.CertSHA256 != "AA:BB:CC" || p.BMPKey != testProfile.BMPKey || p.SignKey != "" || p.AppVersion != "1.2.4" || p.Host != "h" {
		t.Fatalf("profile %+v", p)
	}
	file["memory"] = file["memory"].([]any)[:2]
	b, _ = json.Marshal(file)
	if _, err := ProfileFromSecrets(b, Profile{}); err == nil {
		t.Fatal("a key that doesn't reproduce the app's signatures was accepted")
	}
}

// TestRealCapture checks the recipes against a real app's traffic, on a
// machine that has it: KORIOT_TUYA_SECRETS (the Lab's app-keys file) and
// KORIOT_TUYA_CAPTURE (a capture folder). Nothing secret is printed.
func TestRealCapture(t *testing.T) {
	sf, cap := os.Getenv("KORIOT_TUYA_SECRETS"), os.Getenv("KORIOT_TUYA_CAPTURE")
	if sf == "" || cap == "" {
		t.Skip("set KORIOT_TUYA_SECRETS and KORIOT_TUYA_CAPTURE")
	}
	b, err := os.ReadFile(sf)
	if err != nil {
		t.Fatal(err)
	}
	p, err := ProfileFromSecrets(b, Profile{Host: "h", SDKVersion: "7.9.0"})
	if err != nil {
		t.Fatal(err)
	}
	if p.SignKey != "" {
		t.Errorf("signing key didn't split into its parts")
	}
	ecodes := []string{""}
	if e := os.Getenv("KORIOT_TUYA_ECODES"); e != "" {
		ecodes = append(ecodes, strings.Split(e, ",")...)
	}
	fh, err := os.Open(filepath.Join(cap, "flows.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer fh.Close()
	var n, signs, decs int
	chk := ""
	sc := bufio.NewScanner(fh)
	sc.Buffer(make([]byte, 64<<20), 64<<20)
	for sc.Scan() {
		var f struct {
			Path string
			Req  struct{ Text string }
		}
		if json.Unmarshal(sc.Bytes(), &f) != nil || !strings.HasPrefix(f.Path, "/api.json") || f.Req.Text == "" {
			continue
		}
		q, _ := url.ParseQuery(f.Req.Text)
		sig := q.Get("sign")
		if sig == "" {
			continue
		}
		n++
		q.Del("sign")
		c := &Client{P: p}
		if c.sign(q) == sig {
			signs++
		}
		chk = q.Get("chKey")
		if pd := q.Get("postData"); pd != "" {
			for _, e := range ecodes {
				c.ecode = e
				if _, err := open(c.encKey(q.Get("requestId"), e != ""), pd); err == nil {
					decs++
					break
				}
			}
		}
	}
	t.Logf("%d requests: %d signatures reproduced, %d bodies decrypted", n, signs, decs)
	if n == 0 || signs != n {
		t.Errorf("signatures: %d of %d", signs, n)
	}
	if chk != p.chKey() {
		t.Errorf("chKey doesn't match the app's")
	}
}
