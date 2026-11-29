package homeapp

import (
	"os"
	"testing"
)

// KORIOT_SESSION=<capture folder> go test -run TestRealSession -v
func TestRealSession(t *testing.T) {
	dir := os.Getenv("KORIOT_SESSION")
	if dir == "" {
		t.Skip("set KORIOT_SESSION to a capture folder")
	}
	got, err := ScanSession(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range got {
		t.Logf("%s | %q | id %s… | product %s | category %s | key %d chars", d.Vendor, d.Name, d.RemoteID[:6], d.ProductID, d.Category, d.KeyLen)
	}
}
