package homeapp

import (
	"context"
	"net/http/httptest"
	"testing"

	ck "github.com/jose00735/koriot/core/cloud/ewelink"
	"github.com/jose00735/koriot/core/cloud/tuya"
	ewd "github.com/jose00735/koriot/core/driver/ewelink"
)

func TestVendorSignInAndAdd(t *testing.T) {
	v, _ := vendorByID("vta-plus")
	p := v.Base
	p.AppID, p.AppSecret, p.CertSHA256, p.BMPKey = "appid0123456789abcde", "secret0123456789secret0123456789", "AA:BB", "bmpkey0123456789bmpkey0123456789"
	cloud := tuya.NewFakeCloud(p, "jose@example.com", "hunter2")
	cloud.Devices = append(cloud.Devices, map[string]any{"devId": "bt1", "name": "Bulb", "localKey": "x", "productId": "p2",
		"deviceTopo": map[string]any{"parentDevId": "gw1"}})
	srv := httptest.NewServer(cloud)
	defer srv.Close()
	p.Host = srv.URL

	m, err := New(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Stop()
	if vs := m.Vendors(); len(vs) == 0 || vs[0].Ready {
		t.Fatalf("vendor ready without keys: %+v", vs)
	}
	s := m.loadVendor("vta-plus")
	s.Profile = &p
	m.saveVendor("vta-plus", s)

	ctx := context.Background()
	if _, err := m.VendorSignIn(ctx, "vta-plus", "jose@example.com", "nope", "57", ""); err == nil {
		t.Fatal("wrong password accepted")
	}
	devs, err := m.VendorSignIn(ctx, "vta-plus", "jose@example.com", "hunter2", "+57", "America/Bogota")
	if err != nil {
		t.Fatal(err)
	}
	if cloud.Problem != "" {
		t.Fatal(cloud.Problem)
	}
	if len(devs) != 2 || devs[1].Name != "Moto" || devs[1].Plugin != "tuya-outlet" || devs[1].Home != "Casa" || !devs[0].Gateway || devs[0].Plugin != "" {
		t.Fatalf("listing %+v", devs)
	}
	if _, err := m.AddVendorDevice("vta-plus", "bt1", "", "", "tuya-outlet"); err == nil {
		t.Fatal("added a device behind a gateway")
	}
	id, err := m.AddVendorDevice("vta-plus", "eb84f7", "Bomba", "Patio", devs[1].Plugin)
	if err != nil {
		t.Fatal(err)
	}
	cfg := m.Local.Config()
	var found bool
	for _, d := range cfg.Devices {
		if d.ID == id && d.RemoteID == "eb84f7" && d.Key == "k3y0123456789abc" && d.Name == "Bomba" {
			found = true
		}
	}
	if !found {
		t.Fatalf("device not added with its key: %+v", cfg.Devices)
	}
	// listed again with the saved session: now marked as in the home
	again, err := m.VendorDevices(ctx, "vta-plus")
	if err != nil || again[1].InHome != id || again[1].KeyChanged {
		t.Fatalf("relist %+v %v", again, err)
	}
	if vs := m.Vendors(); !vs[0].Ready || !vs[0].SignedIn || vs[0].Email != "jose@example.com" {
		t.Fatalf("vendor view %+v", vs[0])
	}
	m.VendorSignOut("vta-plus")
	if _, err := m.VendorDevices(ctx, "vta-plus"); err == nil {
		t.Fatal("listed without a session")
	}
}

func TestEWeLinkSignInAndAdd(t *testing.T) {
	f := ck.NewFakeCloud("jose@example.com", "hunter2")
	defer f.Close()
	ewelinkBase = f.Base
	defer func() { ewelinkBase = nil }()
	m, err := New(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Stop()
	ctx := context.Background()
	if _, err := m.VendorSignIn(ctx, "ewelink", "jose@example.com", "bad", "57", ""); err == nil {
		t.Fatal("wrong password accepted")
	}
	devs, err := m.VendorSignIn(ctx, "ewelink", "jose@example.com", "hunter2", "57", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(devs) != 1 || devs[0].Plugin != "sonoff-powr3" || devs[0].ProductID != "SN-ESP32D0-POWR3-01" {
		t.Fatalf("%+v", devs)
	}
	id, err := m.AddVendorDevice("ewelink", ck.FakeDevice, "Casayo", "Patio", devs[0].Plugin)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range m.Local.Config().Devices {
		if d.ID == id {
			k := ewd.ParseKey(d.Key)
			if k.DeviceKey != ck.FakeDeviceKey || k.Session == nil || k.Session.AT != "fake-at" {
				t.Fatalf("key %+v", k)
			}
			return
		}
	}
	t.Fatal("device not added")
}
