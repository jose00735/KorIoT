package wifinet

import (
	"testing"

	"github.com/jose00735/koriot/core/model"
)

func TestParseNetsh(t *testing.T) {
	out := "There is 1 interface on the system:\r\n\r\n    Name                   : Wi-Fi\r\n    State                  : connected\r\n    SSID                   : CasaYo-5G\r\n    AP BSSID               : 7c:a9:6b:12:34:56\r\n    Band                   : 5 GHz\r\n"
	if s, b, ok := parseNetsh(out); s != "CasaYo-5G" || b != "7c:a9:6b:12:34:56" || !ok {
		t.Fatalf("%q %q %v", s, b, ok)
	}
	es := "Hay 1 interfaz en el sistema:\r\n    Estado                 : conectado\r\n    SSID                   : Oficina\r\n    BSSID                  : aa:bb:cc:dd:ee:ff\r\n"
	if s, b, _ := parseNetsh(es); s != "Oficina" || b != "aa:bb:cc:dd:ee:ff" {
		t.Fatalf("es: %q %q", s, b)
	}
	if s, _, ok := parseNetsh("    State : disconnected\r\n"); s != "" || !ok {
		t.Fatal("disconnected")
	}
	if _, _, ok := parseNetsh("Network shell commands need location permission to access WLAN information."); ok {
		t.Fatal("location hidden")
	}
}

func TestPlace(t *testing.T) {
	casa := []model.Seen{{WiFi: model.WiFi{SSID: "CasaYo-5G", BSSID: "7c:a9:6b:12:34:56", Subnet: "192.168.1.0/24"}, By: "hub", At: 100}}
	for name, c := range map[string]struct {
		cur  model.WiFi
		addr string
		seen []model.Seen
		want string
	}{
		"same access point":         {model.WiFi{SSID: "CasaYo-5G", BSSID: "7C:A9:6B:12:34:56", OnWiFi: true}, "192.168.1.40", casa, Here},
		"same name, other node":     {model.WiFi{SSID: "CasaYo-5G", BSSID: "00:11:22:33:44:55", OnWiFi: true}, "192.168.1.40", casa, Here},
		"another Wi-Fi":             {model.WiFi{SSID: "Oficina", BSSID: "00:11:22:33:44:55", Subnet: "192.168.1.0/24", OnWiFi: true}, "192.168.1.40", casa, Away},
		"mobile data":               {model.WiFi{Cellular: true}, "192.168.1.40", casa, Away},
		"name hidden, same subnet":  {model.WiFi{Subnet: "192.168.1.0/24", OnWiFi: true}, "192.168.1.40", casa, Unknown},
		"name hidden, other subnet": {model.WiFi{Subnet: "10.0.0.0/24", OnWiFi: true}, "192.168.1.40", casa, Away},
		"never seen, other subnet":  {model.WiFi{SSID: "Oficina", Subnet: "10.0.0.0/24", OnWiFi: true}, "192.168.1.40", nil, Away},
		"never seen, same subnet":   {model.WiFi{SSID: "Oficina", Subnet: "192.168.1.0/24", OnWiFi: true}, "192.168.1.40", nil, Unknown},
		"bluetooth":                 {model.WiFi{SSID: "Oficina", Subnet: "10.0.0.0/24", OnWiFi: true}, "AA:BB:CC:DD:EE:FF", nil, Unknown},
	} {
		if got, _ := Place(c.seen, c.cur, c.addr); got != c.want {
			t.Errorf("%s: %s, want %s", name, got, c.want)
		}
	}
}
