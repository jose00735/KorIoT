// Package energy turns a device's hourly kWh (and the hub's minute readings)
// into the numbers worth looking at: totals and cost, the month-end bill,
// forecasts with a likely range, the weekly pattern, the always-on load,
// unusual days, voltage quality and the appliances switching on and off.
//
// Everything is plain statistics that can be explained in one sentence:
// the forecast is "your usual week, scaled to how the last 7 days compare",
// its range comes from how far real days strayed from that in the past.
package energy

import (
	"math"
	"sort"
	"time"

	"github.com/jose00735/koriot/core/history"
)

// Input is what the analysis works on.
type Input struct {
	Now      time.Time
	Loc      *time.Location
	Hours    map[int64]float64 // kWh per hour start (unix s)
	Minutes  []history.Point   // recent minute readings (voltage, events), may be empty
	Tariff   float64           // price per kWh
	Currency string
	Source   string // "device" (its own memory) or "recorded" (by the hub)
}

// Amount is energy and its cost.
type Amount struct {
	KWh  float64 `json:"kwh"`
	Cost float64 `json:"cost"`
}

// Day is one day's total.
type Day struct {
	Date     string  `json:"date"` // YYYY-MM-DD
	KWh      float64 `json:"kwh"`
	Expected float64 `json:"expected,omitempty"`
	Hours    int     `json:"hours"` // hours with data
}

// Month is one calendar month.
type Month struct {
	Month string  `json:"month"` // YYYY-MM
	KWh   float64 `json:"kwh"`
	Cost  float64 `json:"cost"`
	Days  int     `json:"days"` // days with data
}

// Range is an estimate with a likely range (about 8 in 10 outcomes inside).
type Range struct {
	KWh  float64 `json:"kwh"`
	Low  float64 `json:"low"`
	High float64 `json:"high"`
	Cost float64 `json:"cost"`
	CostLow  float64 `json:"cost_low"`
	CostHigh float64 `json:"cost_high"`
}

// HourForecast is one forecast hour.
type HourForecast struct {
	T    int64   `json:"t"`
	KWh  float64 `json:"kwh"`
	Low  float64 `json:"low"`
	High float64 `json:"high"`
}

// DayForecast is one forecast day.
type DayForecast struct {
	Date string  `json:"date"`
	KWh  float64 `json:"kwh"`
	Low  float64 `json:"low"`
	High float64 `json:"high"`
}

// Anomaly is a day (or hour) far from the usual.
type Anomaly struct {
	When     string  `json:"when"`
	KWh      float64 `json:"kwh"`
	Expected float64 `json:"expected"`
	Pct      float64 `json:"pct"` // + above, - below usual
	Kind     string  `json:"kind"` // day, hour
}

// Voltage summarises supply quality from minute readings.
type Voltage struct {
	Nominal   float64 `json:"nominal"`
	Min       float64 `json:"min"`
	MinAt     int64   `json:"min_at"`
	Avg       float64 `json:"avg"`
	Max       float64 `json:"max"`
	MaxAt     int64   `json:"max_at"`
	LowPct    float64 `json:"low_pct"`  // minutes below -10% of nominal
	HighPct   float64 `json:"high_pct"` // minutes above +10%
	Minutes   int     `json:"minutes"`
	DropPerA  float64 `json:"drop_per_amp,omitempty"` // volts lost per amp of load (wiring/supply impedance)
	PF        float64 `json:"power_factor,omitempty"`
}

// Signature is a recurring on/off step: probably one appliance.
type Signature struct {
	Watts      float64 `json:"watts"`
	Count      int     `json:"count"`
	AvgMinutes float64 `json:"avg_minutes"`
	KWh        float64 `json:"kwh"`
	LastAt     int64   `json:"last_at"`
}

// Event is one detected step change.
type Event struct {
	T       int64   `json:"t"`
	Watts   float64 `json:"watts"` // + on, - off
	Minutes float64 `json:"minutes,omitempty"`
}

// Insights is the whole analysis.
type Insights struct {
	Source     string `json:"source"`
	Currency   string `json:"currency"`
	Tariff     float64 `json:"tariff"`
	FirstHour  int64  `json:"first_hour"`
	HoursKnown int    `json:"hours_known"`
	Days       int    `json:"days"`

	Today, Yesterday, ThisWeek, LastWeek, ThisMonth, LastMonth, Last30 Amount

	MonthEnd     Range          `json:"month_end"`
	Next24h      []HourForecast `json:"next_24h"`
	Next30d      []DayForecast  `json:"next_30d"`
	Next30dTotal Range          `json:"next_30d_total"`

	Daily   []Day   `json:"daily"`
	Monthly []Month `json:"monthly"`
	Weekly  []Day   `json:"weekly"` // Date is the Monday

	Heatmap     [7][24]float64 `json:"heatmap"` // Monday first, avg kWh per hour
	WeekdayHour [24]float64    `json:"weekday_hour"`
	WeekendHour [24]float64    `json:"weekend_hour"`
	PeakHours   []int          `json:"peak_hours"`
	MaxHour     Anomaly        `json:"max_hour"`
	MaxDay      Day            `json:"max_day"`

	BaseLoadW    float64 `json:"base_load_w"`
	BaseLoadCost float64 `json:"base_load_month_cost"`
	AvgW         float64 `json:"avg_w"`
	TrendPct     float64 `json:"trend_pct"` // last 4 weeks vs the 4 before
	WeekendPct   float64 `json:"weekend_pct"` // weekend day vs weekday day

	Anomalies  []Anomaly   `json:"anomalies"`
	Voltage    *Voltage    `json:"voltage,omitempty"`
	Signatures []Signature `json:"signatures"`
	Events     []Event     `json:"events"`
	Notes      []string    `json:"notes"`
}

func r2(x float64) float64 { return math.Round(x*100) / 100 }
func r3(x float64) float64 { return math.Round(x*1000) / 1000 }

func quantile(xs []float64, q float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	s := append([]float64{}, xs...)
	sort.Float64s(s)
	p := q * float64(len(s)-1)
	lo := int(math.Floor(p))
	hi := int(math.Ceil(p))
	return s[lo] + (s[hi]-s[lo])*(p-float64(lo))
}

func dayStart(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, t.Location())
}

func monday(t time.Time) time.Time {
	d := dayStart(t)
	wd := (int(d.Weekday()) + 6) % 7
	return d.AddDate(0, 0, -wd)
}

// how is the hour of the week, Monday 00:00 = 0.
func how(t time.Time) int { return ((int(t.Weekday())+6)%7)*24 + t.Hour() }

// Analyze runs everything.
func Analyze(in Input) Insights {
	if in.Loc == nil {
		in.Loc = time.Local
	}
	now := in.Now.In(in.Loc)
	cost := func(k float64) float64 { return math.Round(k * in.Tariff) }
	out := Insights{Source: in.Source, Currency: in.Currency, Tariff: in.Tariff, Anomalies: []Anomaly{},
		Signatures: []Signature{}, Events: []Event{}, Notes: []string{}, Daily: []Day{}, Monthly: []Month{}, Weekly: []Day{},
		Next24h: []HourForecast{}, Next30d: []DayForecast{}, PeakHours: []int{}}

	// ---- hours into days ----
	keys := make([]int64, 0, len(in.Hours))
	for t := range in.Hours {
		keys = append(keys, t)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	if len(keys) == 0 {
		out.Notes = append(out.Notes, "No energy history yet.")
		return out
	}
	out.FirstHour, out.HoursKnown = keys[0], len(keys)
	days := map[string]*Day{}
	var order []string
	for _, t := range keys {
		tt := time.Unix(t, 0).In(in.Loc)
		k := tt.Format("2006-01-02")
		d := days[k]
		if d == nil {
			d = &Day{Date: k}
			days[k] = d
			order = append(order, k)
		}
		d.KWh += in.Hours[t]
		d.Hours++
	}
	sort.Strings(order)
	out.Days = len(order)
	sum := func(from, to time.Time) float64 {
		var s float64
		for t := from.Unix(); t < to.Unix(); t += 3600 {
			s += in.Hours[t]
		}
		return r2(s)
	}
	amt := func(from, to time.Time) Amount { k := sum(from, to); return Amount{KWh: k, Cost: cost(k)} }
	today := dayStart(now)
	next := now.Truncate(time.Hour).Add(time.Hour)
	out.Today = amt(today, next)
	out.Yesterday = amt(today.AddDate(0, 0, -1), today)
	mon := monday(now)
	out.ThisWeek = amt(mon, next)
	out.LastWeek = amt(mon.AddDate(0, 0, -7), mon)
	m0 := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, in.Loc)
	out.ThisMonth = amt(m0, next)
	out.LastMonth = amt(m0.AddDate(0, -1, 0), m0)
	out.Last30 = amt(today.AddDate(0, 0, -30), today)

	months := map[string]*Month{}
	var morder []string
	for _, k := range order {
		d := days[k]
		d.KWh = r2(d.KWh)
		out.Daily = append(out.Daily, *d)
		mk := k[:7]
		if months[mk] == nil {
			months[mk] = &Month{Month: mk}
			morder = append(morder, mk)
		}
		months[mk].KWh += d.KWh
		months[mk].Days++
		if d.KWh > out.MaxDay.KWh && k != today.Format("2006-01-02") {
			out.MaxDay = *d
		}
	}
	for _, mk := range morder {
		m := months[mk]
		m.KWh = r2(m.KWh)
		m.Cost = cost(m.KWh)
		out.Monthly = append(out.Monthly, *m)
	}
	for w := monday(time.Unix(keys[0], 0).In(in.Loc)); !w.After(now); w = w.AddDate(0, 0, 7) {
		k := sum(w, w.AddDate(0, 0, 7))
		out.Weekly = append(out.Weekly, Day{Date: w.Format("2006-01-02"), KWh: k})
	}

	// ---- the usual week: median of each hour-of-week over the last 6 weeks ----
	from := today.AddDate(0, 0, -42)
	var buckets [168][]float64
	var hm [7][24]float64
	var hmN [7][24]int
	var wd, we [24]float64
	var wdN, weN [24]int
	var recent []float64
	for t := from.Unix(); t < today.Unix(); t += 3600 {
		v, ok := in.Hours[t]
		if !ok {
			continue
		}
		tt := time.Unix(t, 0).In(in.Loc)
		h := how(tt)
		buckets[h] = append(buckets[h], v)
		hm[h/24][h%24] += v
		hmN[h/24][h%24]++
		if h/24 >= 5 {
			we[tt.Hour()] += v
			weN[tt.Hour()]++
		} else {
			wd[tt.Hour()] += v
			wdN[tt.Hour()]++
		}
		if t >= today.AddDate(0, 0, -14).Unix() {
			recent = append(recent, v)
		}
	}
	var profile [168]float64
	known := 0
	for h := range buckets {
		if len(buckets[h]) > 0 {
			profile[h] = quantile(buckets[h], 0.5)*0.5 + mean(buckets[h])*0.5
			known++
		}
	}
	for d := 0; d < 7; d++ {
		for h := 0; h < 24; h++ {
			if hmN[d][h] > 0 {
				out.Heatmap[d][h] = r3(hm[d][h] / float64(hmN[d][h]))
			}
		}
	}
	var wdDay, weDay float64
	for h := 0; h < 24; h++ {
		if wdN[h] > 0 {
			out.WeekdayHour[h] = r3(wd[h] / float64(wdN[h]))
			wdDay += out.WeekdayHour[h]
		}
		if weN[h] > 0 {
			out.WeekendHour[h] = r3(we[h] / float64(weN[h]))
			weDay += out.WeekendHour[h]
		}
	}
	if wdDay > 0 && weDay > 0 {
		out.WeekendPct = r2((weDay/wdDay - 1) * 100)
	}
	type hv struct {
		h int
		v float64
	}
	var hvs []hv
	for h := 0; h < 24; h++ {
		hvs = append(hvs, hv{h, (out.WeekdayHour[h]*5 + out.WeekendHour[h]*2) / 7})
	}
	sort.Slice(hvs, func(i, j int) bool { return hvs[i].v > hvs[j].v })
	for _, x := range hvs[:3] {
		if x.v > 0 {
			out.PeakHours = append(out.PeakHours, x.h)
		}
	}
	for _, t := range keys {
		if t < today.AddDate(0, 0, -30).Unix() {
			continue
		}
		if v := in.Hours[t]; v > out.MaxHour.KWh {
			out.MaxHour = Anomaly{When: time.Unix(t, 0).In(in.Loc).Format("2006-01-02 15:04"), KWh: v, Kind: "hour"}
		}
	}
	if len(recent) > 0 {
		out.BaseLoadW = math.Round(quantile(recent, 0.1) * 1000)
		out.BaseLoadCost = cost(out.BaseLoadW / 1000 * 24 * 30)
		out.AvgW = math.Round(mean(recent) * 1000)
	}
	l4 := sum(today.AddDate(0, 0, -28), today)
	p4 := sum(today.AddDate(0, 0, -56), today.AddDate(0, 0, -28))
	if p4 > 0 && l4 > 0 {
		out.TrendPct = r2((l4/p4 - 1) * 100)
	}

	if known < 24*4 {
		out.Notes = append(out.Notes, "Less than four days of history: forecasts start once there's more.")
		out.Voltage = voltage(in.Minutes)
		out.Signatures, out.Events = signatures(in.Minutes)
		return out
	}

	// expected value of an hour; level = how the last 7 days compare
	exp := func(t time.Time) float64 { return profile[how(t)] }
	var a7, e7 float64
	for t := today.AddDate(0, 0, -7).Unix(); t < today.Unix(); t += 3600 {
		if v, ok := in.Hours[t]; ok {
			a7 += v
			e7 += exp(time.Unix(t, 0).In(in.Loc))
		}
	}
	level := 1.0
	if e7 > 0 {
		level = math.Max(0.5, math.Min(2, a7/e7))
	}
	// how far real days strayed from the expectation (last 8 weeks)
	var dres []float64
	var hres []float64
	for d := today.AddDate(0, 0, -56); d.Before(today); d = d.AddDate(0, 0, 1) {
		var act, ex float64
		n := 0
		for h := 0; h < 24; h++ {
			t := d.Add(time.Duration(h) * time.Hour)
			if v, ok := in.Hours[t.Unix()]; ok {
				e := exp(t) * level
				act += v
				ex += e
				hres = append(hres, v-e)
				n++
			}
		}
		if n >= 20 && ex > 0 {
			dres = append(dres, act-ex)
			pct := (act/ex - 1) * 100
			if d.After(today.AddDate(0, 0, -61)) && math.Abs(act-ex) > math.Max(3*stdev(dres), 0.25*ex) && len(dres) > 7 {
				out.Anomalies = append(out.Anomalies, Anomaly{When: d.Format("2006-01-02"), KWh: r2(act), Expected: r2(ex), Pct: math.Round(pct), Kind: "day"})
			}
			if dd := days[d.Format("2006-01-02")]; dd != nil {
				for i := range out.Daily {
					if out.Daily[i].Date == dd.Date {
						out.Daily[i].Expected = r2(ex)
					}
				}
			}
		}
	}
	dlo, dhi := quantile(dres, 0.1), quantile(dres, 0.9)
	hlo, hhi := quantile(hres, 0.1), quantile(hres, 0.9)
	sd := stdev(dres)

	// next 24 hours
	for i := 0; i < 24; i++ {
		t := now.Truncate(time.Hour).Add(time.Duration(i+1) * time.Hour)
		e := exp(t) * level
		out.Next24h = append(out.Next24h, HourForecast{T: t.Unix(), KWh: r3(e), Low: r3(math.Max(0, e+hlo)), High: r3(e + hhi)})
	}
	// next 30 days
	var tot, tlo, thi float64
	for i := 1; i <= 30; i++ {
		d := today.AddDate(0, 0, i)
		var e float64
		for h := 0; h < 24; h++ {
			e += exp(d.Add(time.Duration(h)*time.Hour)) * level
		}
		out.Next30d = append(out.Next30d, DayForecast{Date: d.Format("2006-01-02"), KWh: r2(e), Low: r2(math.Max(0, e+dlo)), High: r2(e + dhi)})
		tot += e
	}
	// days aren't independent: the range grows like sqrt(n)
	tlo, thi = tot-1.28*sd*math.Sqrt(30), tot+1.28*sd*math.Sqrt(30)
	out.Next30dTotal = Range{KWh: r2(tot), Low: r2(math.Max(0, tlo)), High: r2(thi), Cost: cost(tot), CostLow: cost(math.Max(0, tlo)), CostHigh: cost(thi)}

	// month end: what's used so far + the rest of today + the remaining days
	mEnd := m0.AddDate(0, 1, 0)
	rest := 0.0
	restDays := 0
	for t := next; t.Before(mEnd); t = t.Add(time.Hour) {
		rest += exp(t) * level
		if t.Hour() == 0 {
			restDays++
		}
	}
	so := out.ThisMonth.KWh
	spread := 1.28 * sd * math.Sqrt(float64(restDays)+0.5)
	me := so + rest
	out.MonthEnd = Range{KWh: r2(me), Low: r2(math.Max(so, me-spread)), High: r2(me + spread), Cost: cost(me),
		CostLow: cost(math.Max(so, me-spread)), CostHigh: cost(me + spread)}

	// unusual hours in the last 7 days
	if len(hres) > 48 {
		mad := quantile(absAll(hres), 0.5)
		for t := today.AddDate(0, 0, -7).Unix(); t < now.Truncate(time.Hour).Unix(); t += 3600 {
			v, ok := in.Hours[t]
			if !ok {
				continue
			}
			e := exp(time.Unix(t, 0).In(in.Loc)) * level
			if v-e > math.Max(6*mad, 0.3) && v > 1.5*e {
				pct := 100.0
				if e > 0 {
					pct = math.Round((v/e - 1) * 100)
				}
				out.Anomalies = append(out.Anomalies, Anomaly{When: time.Unix(t, 0).In(in.Loc).Format("2006-01-02 15:04"),
					KWh: r2(v), Expected: r2(e), Pct: pct, Kind: "hour"})
			}
		}
	}
	sort.Slice(out.Anomalies, func(i, j int) bool { return out.Anomalies[i].When > out.Anomalies[j].When })
	if len(out.Anomalies) > 20 {
		out.Anomalies = out.Anomalies[:20]
	}
	out.Voltage = voltage(in.Minutes)
	out.Signatures, out.Events = signatures(in.Minutes)
	return out
}

func mean(xs []float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	var s float64
	for _, x := range xs {
		s += x
	}
	return s / float64(len(xs))
}

func stdev(xs []float64) float64 {
	if len(xs) < 2 {
		return 0
	}
	m := mean(xs)
	var s float64
	for _, x := range xs {
		s += (x - m) * (x - m)
	}
	return math.Sqrt(s / float64(len(xs)-1))
}

func absAll(xs []float64) []float64 {
	o := make([]float64, len(xs))
	for i, x := range xs {
		o[i] = math.Abs(x)
	}
	return o
}

func voltage(pts []history.Point) *Voltage {
	var vs, ws, as []float64
	v := &Voltage{Min: math.Inf(1)}
	for _, p := range pts {
		if p.Volts < 50 {
			continue
		}
		vs = append(vs, p.Volts)
		if p.Volts < v.Min {
			v.Min, v.MinAt = p.Volts, p.T
		}
		if p.Volts > v.Max {
			v.Max, v.MaxAt = p.Volts, p.T
		}
		ws = append(ws, p.Watts)
		as = append(as, p.Amps)
	}
	if len(vs) < 10 {
		return nil
	}
	v.Minutes = len(vs)
	v.Avg = r2(mean(vs))
	med := quantile(vs, 0.5)
	switch {
	case med > 200:
		v.Nominal = 230
	case med > 160:
		v.Nominal = 208
	default:
		v.Nominal = 120
	}
	var low, high int
	for _, x := range vs {
		if x < v.Nominal*0.9 {
			low++
		}
		if x > v.Nominal*1.1 {
			high++
		}
	}
	v.LowPct = r2(float64(low) / float64(len(vs)) * 100)
	v.HighPct = r2(float64(high) / float64(len(vs)) * 100)
	// least squares V = V0 - Z*I: how much the voltage sags per amp drawn
	var sa, sv, saa, sav float64
	n := 0.0
	var pf []float64
	for i := range vs {
		if as[i] <= 0 {
			continue
		}
		sa += as[i]
		sv += vs[i]
		saa += as[i] * as[i]
		sav += as[i] * vs[i]
		n++
		if va := vs[i] * as[i]; va > 50 && ws[i] > 0 {
			pf = append(pf, math.Min(1, ws[i]/va))
		}
	}
	if n > 10 {
		den := n*saa - sa*sa
		if den > 1e-6 && (saa/n-(sa/n)*(sa/n)) > 1 { // the load must vary by more than ~1 A
			z := -(n*sav - sa*sv) / den
			if z > 0 {
				v.DropPerA = r3(z)
			}
		}
	}
	if len(pf) > 0 {
		v.PF = r2(quantile(pf, 0.5))
	}
	return v
}

// signatures finds step changes of 150 W or more between minutes and groups
// steps of similar size (within 15%): usually one appliance each.
func signatures(pts []history.Point) ([]Signature, []Event) {
	sigs, evs := []Signature{}, []Event{}
	if len(pts) < 3 {
		return sigs, evs
	}
	type on struct {
		t int64
		w float64
	}
	var open []on
	for i := 1; i < len(pts); i++ {
		if pts[i].T-pts[i-1].T > 180 {
			open = nil // gap: we don't know what happened
			continue
		}
		d := pts[i].Watts - pts[i-1].Watts
		if math.Abs(d) < 150 {
			continue
		}
		e := Event{T: pts[i].T, Watts: math.Round(d)}
		if d > 0 {
			open = append(open, on{pts[i].T, d})
		} else {
			// match the closest-sized open step
			best := -1
			for j, o := range open {
				if math.Abs(o.w+d) <= 0.2*o.w && (best < 0 || math.Abs(o.w+d) < math.Abs(open[best].w+d)) {
					best = j
				}
			}
			if best >= 0 {
				o := open[best]
				open = append(open[:best], open[best+1:]...)
				mins := float64(pts[i].T-o.t) / 60
				e.Minutes = mins
				w := (o.w - d) / 2
				placed := false
				for k := range sigs {
					if math.Abs(sigs[k].Watts-w) <= 0.15*sigs[k].Watts {
						s := &sigs[k]
						s.Watts = math.Round((s.Watts*float64(s.Count) + w) / float64(s.Count+1))
						s.AvgMinutes = r2((s.AvgMinutes*float64(s.Count) + mins) / float64(s.Count+1))
						s.Count++
						s.KWh = r2(s.KWh + w*mins/60/1000)
						s.LastAt = o.t
						placed = true
						break
					}
				}
				if !placed {
					sigs = append(sigs, Signature{Watts: math.Round(w), Count: 1, AvgMinutes: r2(mins), KWh: r2(w * mins / 60 / 1000), LastAt: o.t})
				}
			}
		}
		evs = append(evs, e)
	}
	sort.Slice(sigs, func(i, j int) bool { return sigs[i].KWh > sigs[j].KWh })
	if len(evs) > 60 {
		evs = evs[len(evs)-60:]
	}
	return sigs, evs
}
