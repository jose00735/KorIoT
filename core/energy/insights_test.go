package energy

import (
	"math"
	"math/rand"
	"testing"
	"time"

	"github.com/jose00735/koriot/core/history"
)

func synth(now time.Time, days int, spikeDay string) map[int64]float64 {
	rnd := rand.New(rand.NewSource(1))
	hrs := map[int64]float64{}
	start := now.Truncate(time.Hour).Add(-time.Duration(days*24) * time.Hour)
	for t := start; !t.After(now); t = t.Add(time.Hour) {
		v := 0.2 // always-on 200 W
		if t.Hour() >= 18 || t.Hour() < 6 {
			v += 1.0 // AC at night
		}
		if t.Weekday() == time.Saturday || t.Weekday() == time.Sunday {
			v += 0.3
		}
		v *= 0.9 + 0.2*rnd.Float64()
		if t.Format("2006-01-02") == spikeDay {
			v *= 2.5
		}
		hrs[t.Unix()] = math.Round(v*100) / 100
	}
	return hrs
}

func TestAnalyzeSynthetic(t *testing.T) {
	loc := time.FixedZone("COT", -5*3600)
	now := time.Date(2026, 11, 20, 15, 30, 0, 0, loc)
	hrs := synth(now, 70, "2026-11-10")
	in := Analyze(Input{Now: now, Loc: loc, Hours: hrs, Tariff: 900, Currency: "COP", Source: "device"})
	if in.Days < 70 || in.ThisMonth.KWh <= 0 || in.ThisMonth.Cost != math.Round(in.ThisMonth.KWh*900) {
		t.Fatalf("totals %+v", in.ThisMonth)
	}
	if in.BaseLoadW < 150 || in.BaseLoadW > 260 {
		t.Fatalf("base load %v", in.BaseLoadW)
	}
	if len(in.Next24h) != 24 || len(in.Next30d) != 30 {
		t.Fatal("forecast length")
	}
	// tonight (20:00) should be forecast well above this afternoon
	var at15, at20 float64
	for _, h := range in.Next24h {
		switch time.Unix(h.T, 0).In(loc).Hour() {
		case 16:
			at15 = h.KWh
		case 20:
			at20 = h.KWh
		}
		if h.Low > h.KWh || h.High < h.KWh {
			t.Fatalf("range %+v", h)
		}
	}
	if at20 < 3*at15 {
		t.Fatalf("night %v vs afternoon %v", at20, at15)
	}
	if !(in.MonthEnd.Low <= in.MonthEnd.KWh && in.MonthEnd.KWh <= in.MonthEnd.High && in.MonthEnd.KWh > in.ThisMonth.KWh) {
		t.Fatalf("month end %+v", in.MonthEnd)
	}
	// expected month: ~ 0.2*24 + 12 = 16.8 kWh/day weekdays
	if in.MonthEnd.KWh < 30*14 || in.MonthEnd.KWh > 30*20 {
		t.Fatalf("month end %v", in.MonthEnd.KWh)
	}
	found := false
	for _, a := range in.Anomalies {
		if a.When == "2026-11-10" && a.Pct > 50 {
			found = true
		}
	}
	if !found {
		t.Fatalf("spike day not flagged: %+v", in.Anomalies)
	}
	if in.WeekendPct <= 0 {
		t.Fatalf("weekend %v", in.WeekendPct)
	}
}

func TestSignaturesAndVoltage(t *testing.T) {
	var pts []history.Point
	t0 := int64(1_800_000_000)
	for i := 0; i < 240; i++ {
		w := 100.0
		if (i/30)%2 == 1 { // a 1500 W heater, 30 min on, 30 off
			w += 1500
		}
		a := w / 118
		pts = append(pts, history.Point{T: t0 + int64(i)*60, Watts: w, Max: w, Volts: 120 - 0.5*a, Amps: a})
	}
	sigs, evs := signatures(pts)
	if len(sigs) != 1 || sigs[0].Count != 3 || math.Abs(sigs[0].Watts-1500) > 1 || sigs[0].AvgMinutes != 30 {
		t.Fatalf("%+v", sigs)
	}
	if len(evs) != 7 {
		t.Fatalf("events %d", len(evs))
	}
	v := voltage(pts)
	if v == nil || v.Nominal != 120 || math.Abs(v.DropPerA-0.5) > 0.01 || v.PF < 0.98 {
		t.Fatalf("%+v", v)
	}
}

func TestHoursStore(t *testing.T) {
	r, err := history.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Truncate(time.Hour)
	if err := r.SetHours("d", now, []float64{0.3, 1.01, 0, 0.5, 0, 0}); err != nil {
		t.Fatal(err)
	}
	h := r.Hours("d", now.Add(-10*time.Hour), now.Add(time.Hour))
	if len(h) != 4 || h[now.Unix()] != 0.3 || h[now.Add(-3*time.Hour).Unix()] != 0.5 {
		t.Fatalf("%v", h)
	}
	r.SetHours("d", now, []float64{0.4})
	if r.Hours("d", now, now.Add(time.Hour))[now.Unix()] != 0.4 {
		t.Fatal("merge")
	}
}
