package homeapp

import (
	"os"
	"path/filepath"
	"testing"
)

// Records shaped like the real VTA+ capture: Frida's decrypted device list
// (inside output_text), a product description with the category, and an
// eWeLink device list in a plain HTTP reply.
func TestScanSession(t *testing.T) {
	dir := t.TempDir()
	frida := `{"type":"crypto","op":"Cipher.doFinal","mode":"decrypt","output_text":"{\"result\":[{\"devId\":\"eb84test\",\"name\":\"Moto\",\"productId\":\"kmsjeqp6slxdjgyd\",\"localKey\":\"0123456789abcdef\"},{\"id\":\"meshonly\",\"localKey\":\"x\",\"meshKey\":\"y\"}]}"}
{"type":"crypto","op":"Cipher.doFinal","mode":"decrypt","output_text":"{\"result\":[{\"id\":\"kmsjeqp6slxdjgyd\",\"standardConfig\":{\"category\":\"cz\"}}]}"}
`
	flows := `{"stream":"http","resp":{"json":{"data":{"thingList":[{"itemData":{"name":"Sonoff cocina","deviceid":"1000abcdef","devicekey":"aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee","productModel":"MINIR2"}}]}}}}
`
	os.WriteFile(filepath.Join(dir, "frida.jsonl"), []byte(frida), 0o644)
	os.WriteFile(filepath.Join(dir, "flows.jsonl"), []byte(flows), 0o644)
	got, err := ScanSession(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("found %+v", got)
	}
	moto, son := got[0], got[1]
	if moto.Name != "Moto" || moto.Vendor != "tuya" || moto.Category != "cz" || moto.KeyLen != 16 || moto.key != "0123456789abcdef" {
		t.Fatalf("tuya %+v", moto)
	}
	if son.Vendor != "ewelink" || son.RemoteID != "1000abcdef" || son.ProductID != "MINIR2" || son.KeyLen != 36 {
		t.Fatalf("ewelink %+v", son)
	}
}
