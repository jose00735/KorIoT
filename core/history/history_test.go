package history

import (
	"testing"
	"time"
)

func TestRecordFlushRange(t *testing.T) {
	r, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 11, 28, 10, 0, 0, 0, time.Local)
	// 100 W for 30 minutes, reported only every 10 minutes (devices report on change)
	for m := 0; m < 30; m += 10 {
		r.Add("plug", start.Add(time.Duration(m)*time.Minute), 100, 120, 0.83)
	}
	r.Tick(start.Add(30 * time.Minute))
	if err := r.Flush(); err != nil {
		t.Fatal(err)
	}
	pts := r.Range("plug", start, start.Add(30*time.Minute)) // the current minute (30) carries on at 100 W
	if len(pts) != 30 {
		t.Fatalf("want 30 minutes, got %d", len(pts))
	}
	s := Summarize(pts, start, start.Add(time.Hour), 12)
	if all := r.Range("plug", start, start.Add(time.Hour)); len(all) != 31 {
		t.Fatalf("with the running minute: %d", len(all))
	}
	if s.KWh != 0.05 { // 100 W x 0.5 h
		t.Fatalf("kWh = %v", s.KWh)
	}
	if len(s.Points) != 6 || s.PeakW != 100 {
		t.Fatalf("points %d peak %v", len(s.Points), s.PeakW)
	}
}
