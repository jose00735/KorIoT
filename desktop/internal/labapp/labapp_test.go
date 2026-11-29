package labapp

import (
	"archive/zip"
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestSubjectHashOld(t *testing.T) {
	pem, err := os.ReadFile("testdata/ca.pem")
	if err != nil {
		t.Fatal(err)
	}
	got, err := subjectHashOld(pem)
	if err != nil {
		t.Fatal(err)
	}
	if got != "c8750f0d" { // openssl x509 -subject_hash_old on the same file
		t.Fatalf("hash = %s", got)
	}
}

func TestWireGuardClientConfig(t *testing.T) {
	dir := t.TempDir()
	// Throwaway keys from a local mitmproxy run; mitmproxy printed this server public key.
	os.WriteFile(filepath.Join(dir, "wireguard.conf"), []byte(`{"server_key": "EdDnjmj4Klmo/UHch6Vf7MjSCSN8nn9cObOGVoTnmz0=", "client_key": "KzPRq5NLqhOtYSO862FehgUasyQqNQvj/w0BCLZAVa8="}`), 0o600)
	cfg, err := wireGuardClientConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"PrivateKey = KzPRq5NLqhOtYSO862FehgUasyQqNQvj/w0BCLZAVa8=",
		"PublicKey = bbkIF003mDxB1akK5v7vPMSqcoUdFQQKVPCvjrmFQX8=", "Endpoint = 10.0.2.2:51820", "AllowedIPs = 0.0.0.0/0"} {
		if !strings.Contains(cfg, want) {
			t.Errorf("config missing %q:\n%s", want, cfg)
		}
	}
}

func TestLineWriterPrompt(t *testing.T) {
	var got []string
	prompts := 0
	w := &lineWriter{emit: func(l string) { got = append(got, l) }}
	w.partial = func(tail string) bool {
		if strings.Contains(tail, "(y/N)") {
			prompts++
			return true
		}
		return false
	}
	w.Write([]byte("1/2: License android-sdk-license:\n-----\nterms here\n"))
	w.Write([]byte("Accept? (y/N): "))
	w.Write([]byte("\n2/2: License x:\r\nAccept? (y/N): "))
	w.Flush()
	if prompts != 2 {
		t.Fatalf("prompts = %d, want 2 (lines %q)", prompts, got)
	}
	if got[0] != "1/2: License android-sdk-license:" || got[2] != "terms here" {
		t.Fatalf("lines = %q", got)
	}
}

func TestResearchCmdlineToolsLive(t *testing.T) {
	if os.Getenv("KORIOT_LIVE") == "" {
		t.Skip("set KORIOT_LIVE=1 to hit dl.google.com")
	}
	e := &Engine{bus: NewBus(), runState: map[string]*StageState{}}
	c := &Ctx{e: e, stage: "sdk", ctx: context.Background()}
	a, err := c.researchCmdlineTools()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(a.Name, "commandlinetools-") || len(a.SHA1) != 40 || a.Size < 50<<20 {
		t.Fatalf("unexpected asset %+v", a)
	}
	t.Logf("%+v", a)
}

func TestWireGuardRegex(t *testing.T) {
	page := `<a href="com.wireguard.android-1.0.20230706.apk">x</a> <a href="com.wireguard.android-1.0.20231018.apk">`
	m := wgAPK.FindAllString(page, -1)
	if len(m) != 2 {
		t.Fatal(m)
	}
}

func TestWireGuardTunnelName(t *testing.T) {
	name := strings.TrimSuffix(wgFile, ".conf")
	if !regexp.MustCompile(`^[a-zA-Z0-9_=+.-]{1,15}$`).MatchString(name) {
		t.Fatalf("WireGuard for Android rejects tunnel name %q", name)
	}
}

func TestNeedsARM(t *testing.T) {
	if !needsARM([]string{"base.apk", "split_config.arm64_v8a.apk"}) {
		t.Error("arm64-only split set should need ARM")
	}
	if needsARM([]string{"base.apk", "split_config.arm64_v8a.apk", "split_config.x86_64.apk"}) {
		t.Error("set with an x86_64 split does not need ARM")
	}
	if needsARM([]string{"base.apk"}) {
		t.Error("a single base.apk is not known to be ARM-only")
	}
}

func TestExtractSnoopLogs(t *testing.T) {
	dir := t.TempDir()
	zp := filepath.Join(dir, "bugreport.zip")
	f, _ := os.Create(zp)
	zw := zip.NewWriter(f)
	for name, body := range map[string]string{
		"FS/data/misc/bluetooth/logs/btsnoop_hci.log":       "btsnoop\x00" + strings.Repeat("x", 64),
		"FS/data/misc/bluetooth/logs/btsnoop_hci.log.last":  "btsnoop\x00" + strings.Repeat("y", 32),
		"FS/data/misc/bluetooth/logs/hci_snoop20261128.cfa": "btsnoop\x00" + strings.Repeat("z", 16),
		"FS/data/misc/bluetooth/bt_config.conf":             "[Info] not a log at all",
		"bugreport-main.txt":                                "lots of private data",
	} {
		w, _ := zw.Create(name)
		w.Write([]byte(body))
	}
	zw.Close()
	f.Close()
	logs, seen, err := extractSnoopLogs(zp, dir)
	if err != nil || len(logs) != 3 || len(seen) != 4 {
		t.Fatalf("logs=%v seen=%v err=%v", logs, seen, err)
	}
	if data, _ := os.ReadFile(logs[0]); !strings.HasPrefix(string(data), "btsnoop") || len(data) != 72 {
		t.Fatalf("largest log first, got %d bytes", len(data))
	}
}

func TestJadxBinVersionedExe(t *testing.T) {
	root := t.TempDir()
	e := &Engine{paths: Paths{Tools: root}}
	dir := filepath.Join(root, "jadx")
	os.MkdirAll(filepath.Join(dir, "jre", "bin"), 0o755)
	os.WriteFile(filepath.Join(dir, "jadx-gui-1.5.7.exe"), []byte("x"), 0o755)
	if got := jadxBin(e); filepath.Base(got) != "jadx-gui-1.5.7.exe" {
		t.Fatalf("got %q", got)
	}
}

func TestParseUTCOffset(t *testing.T) {
	for z, want := range map[string]float64{"-0500": -18000, "+0530": 19800, "+0000": 0} {
		got, err := parseUTCOffset(z)
		if err != nil || got != want {
			t.Fatalf("%s: %v %v", z, got, err)
		}
	}
	if _, err := parseUTCOffset("COT"); err == nil {
		t.Fatal("want error")
	}
}
