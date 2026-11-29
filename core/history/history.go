// Package history records power readings at one-minute resolution and
// answers energy questions (kWh, cost, peaks) for dashboards.
//
// Files: <dir>/<device>/<YYYY-MM-DD>.csv with "minute,avg_w,max_w,volts,amps"
// lines. Minutes are buffered in memory and appended every few minutes, so an
// SD card (Raspberry Pi) is not written on every reading.
package history

import (
	"bufio"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Retention is how long minute data is kept.
const Retention = 90 * 24 * time.Hour

// Point is one minute (or a bucket of minutes).
type Point struct {
	T     int64   `json:"t"` // unix seconds, start of the minute/bucket
	Watts float64 `json:"w"`
	Max   float64 `json:"max"`
	Volts float64 `json:"v,omitempty"`
	Amps  float64 `json:"a,omitempty"`
}

type acc struct {
	minute       int64
	sum, max     float64
	n            int
	volts, amps  float64
	lastW        float64
	haveLast     bool
	lastSampleAt time.Time
}

// Recorder collects readings for every device.
type Recorder struct {
	dir     string
	loc     *time.Location
	mu      sync.Mutex
	cur     map[string]*acc
	pending map[string][]Point
}

// New opens a recorder writing under dir.
func New(dir string) (*Recorder, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	return &Recorder{dir: dir, loc: time.Local, cur: map[string]*acc{}, pending: map[string][]Point{}}, nil
}

// Add records a reading.
func (r *Recorder) Add(device string, t time.Time, watts, volts, amps float64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	m := t.Unix() / 60 * 60
	a := r.cur[device]
	if a == nil {
		a = &acc{minute: m}
		r.cur[device] = a
	}
	if a.minute != m {
		r.closeMinute(device, a, m)
	}
	a.sum += watts
	a.n++
	a.max = math.Max(a.max, watts)
	if volts > 0 {
		a.volts = volts
	}
	if amps > 0 {
		a.amps = amps
	}
	a.lastW, a.haveLast, a.lastSampleAt = watts, true, t
}

// closeMinute moves the finished minute to pending and starts minute next.
// Devices report power when it changes, so minutes without readings repeat
// the last value (up to 15 minutes, after which the device is presumed silent).
func (r *Recorder) closeMinute(device string, a *acc, next int64) {
	emit := func(min int64, w, mx float64) {
		r.pending[device] = append(r.pending[device], Point{T: min, Watts: round(w), Max: round(mx), Volts: round(a.volts), Amps: a.amps})
	}
	if a.n > 0 {
		emit(a.minute, a.sum/float64(a.n), a.max)
	}
	if a.haveLast {
		for m := a.minute + 60; m < next && m <= a.minute+15*60; m += 60 {
			emit(m, a.lastW, a.lastW)
		}
	}
	a.minute, a.sum, a.max, a.n = next, 0, 0, 0
}

// Tick closes minutes for devices that went quiet; call it about once a minute.
func (r *Recorder) Tick(now time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	m := now.Unix() / 60 * 60
	for d, a := range r.cur {
		if a.minute < m {
			r.closeMinute(d, a, m)
			if a.haveLast && now.Sub(a.lastSampleAt) < 15*time.Minute {
				// keep the last value going into the new minute
				a.sum, a.n, a.max = a.lastW, 1, a.lastW
			}
		}
	}
}

// Flush appends pending minutes to disk.
func (r *Recorder) Flush() error {
	r.mu.Lock()
	pend := r.pending
	r.pending = map[string][]Point{}
	r.mu.Unlock()
	var firstErr error
	for dev, pts := range pend {
		if err := r.write(dev, pts); err != nil && firstErr == nil {
			firstErr = err
			r.mu.Lock() // keep them for the next flush
			r.pending[dev] = append(pts, r.pending[dev]...)
			r.mu.Unlock()
		}
	}
	return firstErr
}

var safeID = regexp.MustCompile(`[^A-Za-z0-9._-]`)

func (r *Recorder) devDir(dev string) string {
	return filepath.Join(r.dir, safeID.ReplaceAllString(dev, "_"))
}

func (r *Recorder) write(dev string, pts []Point) error {
	dir := r.devDir(dev)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	byDay := map[string][]Point{}
	for _, p := range pts {
		day := time.Unix(p.T, 0).In(r.loc).Format("2006-01-02")
		byDay[day] = append(byDay[day], p)
	}
	for day, ps := range byDay {
		f, err := os.OpenFile(filepath.Join(dir, day+".csv"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		w := bufio.NewWriter(f)
		for _, p := range ps {
			fmt.Fprintf(w, "%d,%g,%g,%g,%g\n", p.T, p.Watts, p.Max, p.Volts, p.Amps)
		}
		err = w.Flush()
		f.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

// Prune deletes day files older than Retention.
func (r *Recorder) Prune(now time.Time) {
	cut := now.Add(-Retention).Format("2006-01-02")
	devs, _ := os.ReadDir(r.dir)
	for _, d := range devs {
		files, _ := os.ReadDir(filepath.Join(r.dir, d.Name()))
		for _, f := range files {
			if strings.HasSuffix(f.Name(), ".csv") && strings.TrimSuffix(f.Name(), ".csv") < cut {
				os.Remove(filepath.Join(r.dir, d.Name(), f.Name()))
			}
		}
	}
}

// Range returns minute points in [from, to), including unflushed ones.
func (r *Recorder) Range(dev string, from, to time.Time) []Point {
	var out []Point
	for d := from.In(r.loc); !d.After(to); d = d.AddDate(0, 0, 1) {
		out = append(out, r.readDay(dev, d.Format("2006-01-02"))...)
		if d.Format("2006-01-02") == to.In(r.loc).Format("2006-01-02") {
			break
		}
	}
	r.mu.Lock()
	out = append(out, r.pending[dev]...)
	if a := r.cur[dev]; a != nil && a.n > 0 {
		out = append(out, Point{T: a.minute, Watts: round(a.sum / float64(a.n)), Max: round(a.max), Volts: a.volts, Amps: a.amps})
	}
	r.mu.Unlock()
	sort.Slice(out, func(i, j int) bool { return out[i].T < out[j].T })
	f, t := from.Unix(), to.Unix()
	res := out[:0]
	var last int64 = -1
	for _, p := range out {
		if p.T >= f && p.T < t && p.T != last {
			res = append(res, p)
			last = p.T
		}
	}
	return res
}

func (r *Recorder) readDay(dev, day string) []Point {
	f, err := os.Open(filepath.Join(r.devDir(dev), day+".csv"))
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []Point
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		parts := strings.Split(sc.Text(), ",")
		if len(parts) < 3 {
			continue
		}
		t, err := strconv.ParseInt(parts[0], 10, 64)
		if err != nil {
			continue
		}
		p := Point{T: t}
		p.Watts, _ = strconv.ParseFloat(parts[1], 64)
		p.Max, _ = strconv.ParseFloat(parts[2], 64)
		if len(parts) > 4 {
			p.Volts, _ = strconv.ParseFloat(parts[3], 64)
			p.Amps, _ = strconv.ParseFloat(parts[4], 64)
		}
		out = append(out, p)
	}
	return out
}

// Summary describes a range.
type Summary struct {
	From    int64   `json:"from"`
	To      int64   `json:"to"`
	KWh     float64 `json:"kwh"`
	AvgW    float64 `json:"avg_w"`
	PeakW   float64 `json:"peak_w"`
	PeakAt  int64   `json:"peak_at,omitempty"`
	Minutes int     `json:"minutes"` // minutes with data
	Points  []Point `json:"points"`  // bucketed for charts
}

// Summarize computes energy over minute points and buckets them for a chart.
func Summarize(pts []Point, from, to time.Time, buckets int) Summary {
	s := Summary{From: from.Unix(), To: to.Unix(), Minutes: len(pts)}
	if buckets <= 0 {
		buckets = 96
	}
	var sum float64
	for _, p := range pts {
		sum += p.Watts
		s.KWh += p.Watts / 60 / 1000
		if p.Max > s.PeakW {
			s.PeakW, s.PeakAt = p.Max, p.T
		}
	}
	if len(pts) > 0 {
		s.AvgW = round(sum / float64(len(pts)))
	}
	s.KWh = math.Round(s.KWh*10000) / 10000
	span := to.Unix() - from.Unix()
	step := span / int64(buckets)
	if step < 60 {
		step = 60
	}
	type b struct {
		sum, max float64
		n        int
	}
	bs := map[int64]*b{}
	for _, p := range pts {
		k := from.Unix() + (p.T-from.Unix())/step*step
		x := bs[k]
		if x == nil {
			x = &b{}
			bs[k] = x
		}
		x.sum += p.Watts
		x.n++
		x.max = math.Max(x.max, p.Max)
	}
	for k := from.Unix(); k < to.Unix(); k += step {
		if x := bs[k]; x != nil {
			s.Points = append(s.Points, Point{T: k, Watts: round(x.sum / float64(x.n)), Max: round(x.max)})
		}
	}
	if s.Points == nil {
		s.Points = []Point{}
	}
	return s
}

func round(x float64) float64 { return math.Round(x*100) / 100 }
