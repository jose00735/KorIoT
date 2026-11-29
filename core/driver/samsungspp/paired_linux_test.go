//go:build linux && !386

package samsungspp

import "testing"

func TestParseBluetoothctl(t *testing.T) {
	ps := parseBluetoothctl([]byte("Device 84:D3:52:1A:51:DF [AV] Samsung MX-T50\nDevice 00:11:22:33:44:55 Galaxy Buds\nController 11:22:33:44:55:66 pi\n"))
	if len(ps) != 2 || ps[0].Name != "[AV] Samsung MX-T50" || ps[1].MAC != "00:11:22:33:44:55" {
		t.Fatalf("%+v", ps)
	}
}
