package bus

import (
	"context"
	"encoding/json"
	"strconv"
	"testing"

	"github.com/jose00735/koriot/core/hub"
	"github.com/jose00735/koriot/core/people"
	"github.com/jose00735/koriot/core/plugin"
	"github.com/jose00735/koriot/plugins"
)

// The owner's phone gets a vendor's app keys over the bus; a family phone doesn't.
func TestAppKeysOverBus(t *testing.T) {
	dir := t.TempDir()
	ms, _ := plugin.LoadFS(plugins.FS, "p")
	h, _ := hub.New(hub.Options{DataDir: dir, Plugins: ms, ID: "hub-h", Name: "Test", Role: "leader"})
	h.Start()
	defer h.Stop()
	ps, _ := people.Open(dir)
	in, _ := ps.NewInvite("", "Ana", "member")
	_, phone, _ := ps.Join(in.Code, "Ana's phone", "")
	port := freePort(t)
	saveSettings(dir, Settings{Port: port})
	b := &HubBus{H: h, People: ps, Guard: &people.Guard{H: h, People: ps}, Token: "ownertoken", Dir: dir,
		AppKeys: func(v string) (json.RawMessage, error) { return json.RawMessage(`{"package":"com.smart.vta","app_id":"k"}`), nil }}
	if err := b.Start(); err != nil {
		t.Fatal(err)
	}
	defer b.Stop()
	lan := "127.0.0.1:" + strconv.Itoa(port)
	own := &Agent{Hosting: b.HostingFor("ph-owner"), LAN: lan, Token: "ownertoken", Name: "Jose's phone", Plugins: ms}
	own.Start()
	defer own.Stop()
	wait(t, "owner connected", own.Connected)
	k, err := own.AppKeys(context.Background(), "vta-plus")
	if err != nil || string(k) != `{"package":"com.smart.vta","app_id":"k"}` {
		t.Fatalf("%s %v", k, err)
	}
	fam := &Agent{Hosting: b.HostingFor(phone.ID), LAN: lan, Token: phone.Token, Name: "Ana's phone", Plugins: ms}
	fam.Start()
	defer fam.Stop()
	wait(t, "family connected", fam.Connected)
	if _, err := fam.AppKeys(context.Background(), "vta-plus"); err == nil {
		t.Fatal("a family phone got app keys")
	}
}
