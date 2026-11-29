package sim

import "fmt"

var fmtSscan = func(s string, f *float64) (int, error) { return fmt.Sscan(s, f) }
