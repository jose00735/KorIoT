package ewelink

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

func TestLoginKeyMatchesCapture(t *testing.T) {
	// the AES key Frida saw the app use for the sign-in body
	if got := "fe0806fa55c58c06ada7654b4b55053f"; got != hexs(loginKey()) {
		t.Fatalf("login key %s", hexs(loginKey()))
	}
	enc, _ := EncryptLogin([]byte(`{"a":1}`), "p17wgvgs")
	plain, err := DecryptLogin(enc, "p17wgvgs")
	if err != nil || string(plain) != `{"a":1}` {
		t.Fatal(err, string(plain))
	}
}

func hexs(b []byte) string {
	const h = "0123456789abcdef"
	out := make([]byte, 0, len(b)*2)
	for _, x := range b {
		out = append(out, h[x>>4], h[x&15])
	}
	return string(out)
}

func TestSortedQuerySign(t *testing.T) {
	if SortedQuery("b=2&a=1&c=x%20y") != "a=1&b=2&c=x%20y" {
		t.Fatal(SortedQuery("b=2&a=1&c=x%20y"))
	}
}

func TestFakeCloudFlow(t *testing.T) {
	f := NewFakeCloud("me@example.com", "secret123")
	defer f.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c := &Client{Base: f.Base}
	if _, err := c.Login(ctx, "me@example.com", "wrong", "+57"); err == nil {
		t.Fatal("wrong password accepted")
	}
	s, err := c.Login(ctx, "me@example.com", "secret123", "+57")
	if err != nil || s.AT != "fake-at" || s.APIKey != "fake-apikey" || s.Region != "us" {
		t.Fatal(s, err)
	}
	devs, err := c.Devices(ctx)
	if err != nil || len(devs) != 1 || devs[0].UIID != 190 || devs[0].DeviceKey != FakeDeviceKey || devs[0].Room != "Livingroom" {
		t.Fatal(devs, err)
	}
	k := &Socket{C: c, URL: f.WSURL()}
	k.Start()
	defer k.Close()
	got := make(chan map[string]any, 8)
	k.Subscribe(FakeDevice, func(p map[string]any, _ *bool) {
		if p != nil {
			got <- p
		}
	})
	if _, err := k.Update(ctx, FakeDevice, s.APIKey, map[string]any{"switches": []any{map[string]any{"switch": "off", "outlet": 0}}}); err != nil {
		t.Fatal(err)
	}
	select {
	case p := <-got:
		b, _ := json.Marshal(p)
		if string(b) != `{"switches":[{"outlet":0,"switch":"off"}]}` {
			t.Fatal(string(b))
		}
	case <-ctx.Done():
		t.Fatal("no update")
	}
	f.Hours = "031101098"
	r, err := k.Update(ctx, FakeDevice, s.APIKey, map[string]any{"getHoursKwh": map[string]any{"start": 0, "end": 3}})
	if err != nil {
		t.Fatal(err)
	}
	if r["config"].(map[string]any)["hoursKwhData"] != "031101098000" {
		t.Fatal(r)
	}
	if err := c.Logout(ctx); err != nil {
		t.Fatal(err)
	}
}

