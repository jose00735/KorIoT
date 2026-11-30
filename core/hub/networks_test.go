package hub

import (
	"testing"
	"time"

	"github.com/jose00735/koriot/core/model"
)

func TestNetBook(t *testing.T) {
	dir := t.TempDir()
	b := openBook(dir)
	casa := model.WiFi{SSID: "CasaYo-5G", BSSID: "7c:a9:6b:12:34:56", Subnet: "192.168.1.0/24", OnWiFi: true}
	now := time.Now()
	if !b.saw("ac", casa, "hub", now) {
		t.Fatal("first sighting isn't news")
	}
	if b.saw("ac", casa, "ph-1", now.Add(time.Minute)) {
		t.Fatal("same network is news")
	}
	node := casa
	node.BSSID = "7c:a9:6b:99:99:99" // another mesh node: listed too
	if !b.saw("ac", node, "ph-1", now.Add(2*time.Minute)) {
		t.Fatal("another access point")
	}
	ls := openBook(dir).of("ac") // saved
	if len(ls) != 2 || ls[0].BSSID != node.BSSID {
		t.Fatalf("%+v", ls)
	}
}
