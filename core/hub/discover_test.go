package hub_test

import (
	"net"
	"testing"
	"time"

	"github.com/jose00735/koriot/core/driver/tuya"
	"github.com/jose00735/koriot/core/hub"
	"github.com/jose00735/koriot/core/plugin"
	"github.com/jose00735/koriot/core/store"
	"github.com/jose00735/koriot/plugins"
)

// A Tuya outlet added with only its device ID and key gets its IP and
// protocol version from its own network announcements.
func TestDiscoveryFillsAddress(t *testing.T) {
	probe, err := net.ListenUDP("udp4", &net.UDPAddr{Port: 6667})
	if err != nil {
		t.Skip("UDP 6667 not available here:", err)
	}
	probe.Close()
	ms, _ := plugin.LoadFS(plugins.FS, "p")
	h, err := hub.New(hub.Options{DataDir: t.TempDir(), Plugins: ms, ID: "h", Name: "Test"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.UpdateConfig(0, "test", func(c *store.Config) error {
		c.Devices = append(c.Devices, store.DeviceConfig{ID: "pump", Name: "Pump", Plugin: "tuya-outlet", RemoteID: "ebtest0001", Key: "0123456789abcdef"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	h.Start()
	defer h.Stop()
	out, err := net.DialUDP("udp4", nil, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 6667})
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	pkt := tuya.EncodeBroadcast([]byte(`{"ip":"192.168.1.77","gwId":"ebtest0001","active":2,"productKey":"kmsjeqp6slxdjgyd","version":"3.4"}`), "3.4")
	deadline := time.Now().Add(14 * time.Second)
	for time.Now().Before(deadline) {
		out.Write(pkt)
		cfg := h.Config()
		if d, _ := cfg.Device("pump"); d.Address == "192.168.1.77" && d.Version == "3.4" {
			// the console saw the broadcast, named after the device
			tr, pk := h.Net().Recent()
			heard := false
			for _, x := range tr {
				heard = heard || (x.Layer == "discovery" && x.Device == "pump" && x.Name == "Pump")
			}
			if !heard || len(pk) == 0 || pk[0].Proto != "udp" || pk[0].Device != "pump" {
				t.Fatalf("console: traces %+v packets %d", tr, len(pk))
			}
			return
		}
		time.Sleep(300 * time.Millisecond)
	}
	cfg := h.Config()
	d, _ := cfg.Device("pump")
	t.Fatalf("address %q version %q", d.Address, d.Version)
}
