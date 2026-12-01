package main

import (
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

func median(ds []time.Duration) time.Duration {
	sort.Slice(ds, func(i, j int) bool { return ds[i] < ds[j] })
	return ds[len(ds)/2]
}

// TestBenchAgainstDu times the walker against du -sk on the same trees, alternating runs
// so neither side gets a warmer cache, and checks they agree on bytes.
func TestBenchAgainstDu(t *testing.T) {
	roots := os.Getenv("RECLAIM_BENCH")
	if roots == "" {
		t.Skip("set RECLAIM_BENCH=dir1,dir2 to benchmark against du")
	}
	for _, root := range strings.Split(roots, ",") {
		var dus, ours []time.Duration
		var duBytes, ourBytes, files int64
		for i := 0; i < 3; i++ {
			t0 := time.Now()
			out, err := exec.Command("du", "-sk", root).Output()
			if err != nil && len(out) == 0 {
				t.Fatalf("du %s: %v", root, err)
			}
			dus = append(dus, time.Since(t0))
			kb, _ := strconv.ParseInt(strings.Fields(string(out))[0], 10, 64)
			duBytes = kb * 1024

			w := newWalker()
			a := &acc{}
			t0 = time.Now()
			w.size(0, []string{root}, a)
			ours = append(ours, time.Since(t0))
			ourBytes, files = a.bytes.Load(), a.files.Load()
		}
		d, o := median(dus), median(ours)
		diff := float64(ourBytes-duBytes) / float64(max(duBytes, 1)) * 100
		t.Logf("%-32s %8s files  du %6.2fs  reclaim %6.2fs  (%.1fx)  bytes du %s reclaim %s (%+.3f%%)",
			tilde(root), count(files), d.Seconds(), o.Seconds(), d.Seconds()/o.Seconds(), human(duBytes), human(ourBytes), diff)
		// Live trees change between the two measurements, so allow a little drift.
		if diff > 0.5 || diff < -0.5 {
			t.Errorf("%s: reclaim %d bytes vs du %d (%+.3f%%)", root, ourBytes, duBytes, diff)
		}
	}
}
