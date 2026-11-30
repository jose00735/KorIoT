package verbose

import (
	"archive/zip"
	"bytes"
	"strings"
	"testing"
)

func TestStreams(t *testing.T) {
	Clear("")
	SetEnabled(true)
	Logf(Broker, "a %d", 1)
	Warnf(Hub, "b")
	Errorf(Process, "c")
	all := Since("", 0)
	if len(all) != 3 || all[0].Text != "a 1" || all[1].Level != "warn" || all[2].Stream != Process {
		t.Fatalf("%+v", all)
	}
	if ls := Since(Hub, 0); len(ls) != 1 || ls[0].Text != "b" {
		t.Fatalf("%+v", ls)
	}
	if ls := Since("", all[1].Seq); len(ls) != 1 {
		t.Fatalf("since: %+v", ls)
	}
	SetEnabled(false)
	Logf(Broker, "dropped")
	if len(Since(Broker, 0)) != 1 {
		t.Fatal("recorded while off")
	}
	SetEnabled(true)
	var buf bytes.Buffer
	if err := Zip(&buf, "head\n"); err != nil {
		t.Fatal(err)
	}
	z, _ := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if len(z.File) != 3 || z.File[1].Name != "process.log" {
		t.Fatal("zip")
	}
	r, _ := z.File[0].Open()
	var b bytes.Buffer
	b.ReadFrom(r)
	if !strings.HasPrefix(b.String(), "head\n") || !strings.Contains(b.String(), "a 1") {
		t.Fatalf("%q", b.String())
	}
	for i := 0; i < keep+50; i++ {
		Logf(Process, "x")
	}
	if len(Since(Process, 0)) != keep {
		t.Fatal("not bounded")
	}
}
