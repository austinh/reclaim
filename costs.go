package main

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Regen kinds say what getting an item back costs.
const (
	RegenAuto     = "auto"     // the app or tool silently rebuilds it
	RegenDownload = "download" // re-fetched from the network at the measured rate
	RegenNone     = "none"     // irreplaceable: your files
	RegenRefs     = "refs"     // restore line in the run log, ~free
)

// RegenRebuild prefixes a ledger key, e.g. "rebuild:install:yarn:webapp".
const RegenRebuild = "rebuild:"

const netProbeURL = "https://registry.npmjs.org/typescript/-/typescript-5.6.3.tgz"

type costEntry struct {
	Seconds    float64   `json:"seconds"`
	MeasuredAt time.Time `json:"measured_at"`
	How        string    `json:"how"`
}

type ledger struct {
	mu             sync.Mutex
	NetBytesPerSec float64              `json:"net_bytes_per_sec"`
	NetMeasuredAt  time.Time            `json:"net_measured_at"`
	NetHow         string               `json:"net_how"`
	Costs          map[string]costEntry `json:"costs"`
}

func ledgerPath() string { return filepath.Join(home, ".local/state/reclaim/costs.json") }

func loadLedger() *ledger {
	l := &ledger{Costs: map[string]costEntry{}}
	if b, err := os.ReadFile(ledgerPath()); err == nil {
		_ = json.Unmarshal(b, l)
	}
	if l.Costs == nil {
		l.Costs = map[string]costEntry{}
	}
	return l
}

func (l *ledger) save() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(ledgerPath()), 0o755); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(l, "", "  ")
	tmp := ledgerPath() + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, ledgerPath())
}

// ensureNet times one public tarball download when the cached rate is older than a day.
func (l *ledger) ensureNet() {
	l.mu.Lock()
	fresh := time.Since(l.NetMeasuredAt) < 24*time.Hour && l.NetBytesPerSec > 0
	l.mu.Unlock()
	if fresh {
		return
	}
	c := &http.Client{Timeout: 30 * time.Second}
	t0 := time.Now()
	resp, err := c.Get(netProbeURL)
	if err != nil {
		return
	}
	n, err := io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	el := time.Since(t0).Seconds()
	if err != nil || n < 1<<20 || el <= 0 {
		return
	}
	l.mu.Lock()
	l.NetBytesPerSec, l.NetMeasuredAt = float64(n)/el, time.Now()
	l.NetHow = fmt.Sprintf("GET %s: %s in %.2fs", netProbeURL, human(n), el)
	l.mu.Unlock()
	_ = l.save()
}

func (l *ledger) rate() float64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.NetBytesPerSec
}

// lookup finds the most specific measured key: "install:yarn:webapp", then "install:yarn".
func (l *ledger) lookup(key string) (costEntry, string, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for k := key; k != ""; {
		if e, ok := l.Costs[k]; ok {
			return e, k, true
		}
		i := strings.LastIndex(k, ":")
		if i < 0 {
			break
		}
		k = k[:i]
	}
	return costEntry{}, "", false
}

// regenCost is seconds to get the item back, a short label, and whether it was measured.
// Irreplaceable items cost +Inf.
func regenCost(it *Item, l *ledger, bytes int64) (float64, string, bool) {
	switch {
	case it.Regen == RegenNone:
		return math.Inf(1), "gone", true
	case it.Regen == RegenAuto, it.Regen == RegenRefs:
		return 0, "free", true
	case it.Regen == RegenDownload:
		r := l.rate()
		if r <= 0 {
			return 0, "dl ?", false
		}
		s := float64(bytes) / r
		return s, "≥" + dur(s) + " of downloads", true
	case strings.HasPrefix(it.Regen, RegenRebuild):
		if e, _, ok := l.lookup(strings.TrimPrefix(it.Regen, RegenRebuild)); ok {
			return e.Seconds, "a " + dur(e.Seconds) + " rebuild", true
		}
		return 0, "build ?", false
	}
	return 0, "?", false
}

func dur(s float64) string {
	switch {
	case s < 1:
		return "<1s"
	case s < 90:
		return fmt.Sprintf("%.0fs", s)
	case s < 5400:
		return fmt.Sprintf("%.0fm", s/60)
	}
	return fmt.Sprintf("%.1fh", s/3600)
}

func ageLabel(t time.Time) string {
	if t.IsZero() {
		return "—"
	}
	d := time.Since(t).Hours() / 24
	switch {
	case d < 1:
		return "today"
	case d < 60:
		return fmt.Sprintf("%.0fd", d)
	case d < 730:
		return fmt.Sprintf("%.0fmo", d/30)
	}
	return fmt.Sprintf("%.0fy", d/365)
}

// worth ranks cleanup value: bytes freed, discounted when recently used and when costly
// to get back. Irreplaceable items score zero so they never float to the top.
func worth(frees int64, last time.Time, cost float64, measured bool) float64 {
	if math.IsInf(cost, 1) {
		return 0
	}
	stale := 1.0
	if !last.IsZero() {
		days := time.Since(last).Hours() / 24
		stale = math.Max(0.1, math.Min(1, days/90))
	}
	pay := 1 / (1 + cost/600)
	if !measured {
		pay = 0.5
	}
	return float64(frees) * stale * pay
}

// runTime is `reclaim time KEY -- CMD...`: runs CMD and records how long it took under KEY,
// so rebuild costs come from this machine rather than guesses.
func runTime(args []string) {
	if len(args) < 3 || args[1] != "--" {
		fmt.Fprintln(os.Stderr, "usage: reclaim time KEY -- CMD [ARGS...]   e.g. reclaim time install:yarn:webapp -- yarn install")
		os.Exit(2)
	}
	key, cmdArgs := args[0], args[2:]
	cmd := exec.Command(cmdArgs[0], cmdArgs[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	t0 := time.Now()
	err := cmd.Run()
	el := time.Since(t0).Seconds()
	if err != nil {
		fmt.Fprintf(os.Stderr, "reclaim: %s failed after %s, not recorded: %v\n", cmdString(cmdArgs), dur(el), err)
		os.Exit(1)
	}
	wd, _ := os.Getwd()
	l := loadLedger()
	l.Costs[key] = costEntry{Seconds: el, MeasuredAt: time.Now(), How: cmdString(cmdArgs) + " in " + tilde(wd)}
	if err := l.save(); err != nil {
		fmt.Fprintln(os.Stderr, "reclaim: saving ledger:", err)
		os.Exit(1)
	}
	fmt.Printf("recorded %s = %s (%s)\n", key, dur(el), tilde(ledgerPath()))
}
