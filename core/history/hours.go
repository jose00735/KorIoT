package history

import (
	"bufio"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Hourly energy that devices keep themselves (a POWR3 keeps ~6 months).
// Stored per device in hours.txt as "unix_hour_start kwh" lines, rewritten
// whole when the device sends a new copy (a few hundred KB at most).

// HourRetention is how long hourly kWh is kept.
const HourRetention = 3 * 365 * 24 * time.Hour

func (r *Recorder) hoursFile(dev string) string { return filepath.Join(r.devDir(dev), "hours.txt") }

// Hours returns kWh per hour start (unix seconds) in [from, to).
func (r *Recorder) Hours(dev string, from, to time.Time) map[int64]float64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	all := r.readHours(dev)
	out := map[int64]float64{}
	for t, v := range all {
		if t >= from.Unix() && t < to.Unix() {
			out[t] = v
		}
	}
	return out
}

// HasHours reports whether a device sent its own hourly history.
func (r *Recorder) HasHours(dev string) bool {
	_, err := os.Stat(r.hoursFile(dev))
	return err == nil
}

func (r *Recorder) readHours(dev string) map[int64]float64 {
	out := map[int64]float64{}
	f, err := os.Open(r.hoursFile(dev))
	if err != nil {
		return out
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		a, b, ok := strings.Cut(sc.Text(), " ")
		if !ok {
			continue
		}
		t, err1 := strconv.ParseInt(a, 10, 64)
		v, err2 := strconv.ParseFloat(b, 64)
		if err1 == nil && err2 == nil {
			out[t] = v
		}
	}
	return out
}

// SetHours merges a device's hourly history (newest first, kwh[0] is the
// hour starting at newest). Hours before the oldest non-zero one are the
// device's empty memory, not zero use, and are dropped.
func (r *Recorder) SetHours(dev string, newest time.Time, kwh []float64) error {
	newest = newest.Truncate(time.Hour)
	last := -1
	for i, v := range kwh {
		if v > 0 {
			last = i
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	all := r.readHours(dev)
	for i := 0; i <= last; i++ {
		all[newest.Add(-time.Duration(i)*time.Hour).Unix()] = math.Round(kwh[i]*100) / 100
	}
	cut := time.Now().Add(-HourRetention).Unix()
	keys := make([]int64, 0, len(all))
	for t := range all {
		if t >= cut {
			keys = append(keys, t)
		}
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	if err := os.MkdirAll(r.devDir(dev), 0o700); err != nil {
		return err
	}
	tmp := r.hoursFile(dev) + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	w := bufio.NewWriter(f)
	for _, t := range keys {
		fmt.Fprintf(w, "%d %g\n", t, all[t])
	}
	if err := w.Flush(); err != nil {
		f.Close()
		return err
	}
	f.Close()
	return os.Rename(tmp, r.hoursFile(dev))
}

// HoursFromMinutes sums minute averages into hourly kWh (for devices that
// keep no history of their own). Hours with fewer than 10 minutes of data
// are left out rather than guessed.
func HoursFromMinutes(pts []Point) map[int64]float64 {
	sum := map[int64]float64{}
	n := map[int64]int{}
	for _, p := range pts {
		h := p.T / 3600 * 3600
		sum[h] += p.Watts
		n[h]++
	}
	out := map[int64]float64{}
	for h, s := range sum {
		if n[h] >= 10 {
			// average power over the minutes we have, applied to the hour
			out[h] = math.Round(s/float64(n[h])/1000*1000) / 1000
		}
	}
	return out
}
