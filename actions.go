package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"
)

const trashBin = "/usr/bin/trash"

// trashBatch keeps one trash call under the kernel's argument limit: an item may list
// thousands of files.
const trashBatch = 500

func chunk(paths []string, size int) [][]string {
	var out [][]string
	for len(paths) > size {
		out, paths = append(out, paths[:size]), paths[size:]
	}
	return append(out, paths)
}

var movedLine = regexp.MustCompile(`^# Moved "(.*)" to "(.*)"$`)

// moveToTrash returns where each path landed, so undo can put it back by name
// (listing ~/.Trash needs Full Disk Access, moving a known item out doesn't).
//
// trash is never interrupted: it prints where things went only as it exits, so killing it
// (or a terminal ctrl+c reaching it) would leave moved paths out of the journal.
func moveToTrash(paths []string) (map[string]string, error) {
	landed := map[string]string{}
	if _, err := os.Stat(trashBin); err == nil {
		for _, batch := range chunk(paths, trashBatch) {
			cmd := exec.Command(trashBin, append([]string{"-v"}, batch...)...)
			cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
			out, err := cmd.CombinedOutput()
			for _, l := range strings.Split(string(out), "\n") {
				if m := movedLine.FindStringSubmatch(strings.TrimSpace(l)); m != nil {
					landed[m[1]] = m[2]
				}
			}
			if err != nil {
				return landed, fmt.Errorf("trash: %s", lastLine(out))
			}
		}
	} else {
		for _, p := range paths {
			script := fmt.Sprintf(`tell application "Finder" to delete POSIX file %q`, p)
			if out, err := exec.Command("osascript", "-e", script).CombinedOutput(); err != nil {
				return landed, fmt.Errorf("finder: %s", lastLine(out))
			}
		}
	}
	for _, p := range paths {
		if exists(p) {
			return landed, fmt.Errorf("still present after trash: %s", tilde(p))
		}
	}
	return landed, nil
}

func runCmd(ctx context.Context, dir string, c []string) error {
	cmd := exec.CommandContext(ctx, c[0], c[1:]...)
	cmd.Dir = dir
	// git gc and sh do their work in children: kill the whole group, and don't wait on
	// a grandchild that keeps the output pipe open.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 3 * time.Second
	if out, err := cmd.CombinedOutput(); err != nil {
		msg := lastLine(out)
		if msg == "" {
			msg = err.Error()
		}
		if ctx.Err() != nil {
			msg = "stopped: " + msg
		}
		return errors.New(msg)
	}
	return nil
}

// execute runs one approved item. Cancelling ctx kills a tool command in flight, never
// the move to the Trash.
// executeFn is what the TUI runs per item; tests swap it to observe without side effects.
var executeFn = execute

func execute(ctx context.Context, it *Item) (string, map[string]string, error) {
	switch it.Action {
	case ActTrash:
		var ps []string
		for _, p := range it.Paths {
			if exists(p) {
				ps = append(ps, p)
			}
		}
		var landed map[string]string
		if len(ps) > 0 {
			var err error
			if landed, err = moveToTrash(ps); err != nil {
				return "", landed, err
			}
		}
		for _, c := range it.Cmds {
			if err := runCmd(ctx, it.Dir, c); err != nil {
				return "", landed, fmt.Errorf("trashed, then %s failed: %w", cmdString(c), err)
			}
		}
		if len(ps) == 0 {
			return "already gone", nil, nil
		}
		return "moved to Trash", landed, nil
	case ActCommand:
		for _, c := range it.Cmds {
			if err := runCmd(ctx, it.Dir, c); err != nil {
				return "", nil, err
			}
		}
		return "done", nil, nil
	}
	return "", nil, errors.New("nothing to do")
}

// planItem is one approved action, written before anything runs and updated as it does.
type planItem struct {
	Title    string            `json:"title"`
	Sub      string            `json:"sub,omitempty"`
	Category string            `json:"category"`
	Action   string            `json:"action"`
	Risk     string            `json:"risk"`
	Paths    []string          `json:"paths,omitempty"`
	Cmds     [][]string        `json:"cmds,omitempty"`
	Dir      string            `json:"dir,omitempty"`
	Restore  string            `json:"restore,omitempty"`
	Frees    int64             `json:"predicted_frees"`
	Status   string            `json:"status,omitempty"`
	Error    string            `json:"error,omitempty"`
	Trashed  map[string]string `json:"trashed,omitempty"`
	Emptied  map[string]bool   `json:"emptied,omitempty"`
	Finished *time.Time        `json:"finished,omitempty"`
}

type journal struct {
	Kind       string    `json:"kind"`
	Created    time.Time `json:"created"`
	FreeBefore uint64    `json:"free_before"`
	FreeAfter  uint64    `json:"free_after,omitempty"`
	// Filled when this run's Trash items are emptied: the scan's prediction and what statfs saw.
	EmptiedAt      *time.Time `json:"emptied_at,omitempty"`
	PredictedFreed int64      `json:"predicted_freed,omitempty"`
	MeasuredFreed  int64      `json:"measured_freed,omitempty"`
	Items          []planItem `json:"items"`
	path           string
}

var actionNames = map[Action]string{ActTrash: "trash", ActCommand: "run"}
var riskNames = []string{"safe", "care", "risk"}

func stateDir(sub string) string { return filepath.Join(home, ".local/state/reclaim", sub) }

func newJournal(kind string, items []*Item, scanDone bool) *journal {
	free, _ := diskFree(home)
	j := &journal{Kind: kind, Created: time.Now(), FreeBefore: free}
	for _, it := range items {
		j.Items = append(j.Items, planItem{
			Title: it.Title, Sub: it.Sub, Category: catNames[it.Cat], Action: actionNames[it.Action],
			Risk: riskNames[it.Risk], Paths: it.Paths, Cmds: it.Cmds, Dir: it.Dir, Restore: it.Restore,
			Frees: it.Frees(scanDone),
		})
	}
	dir := stateDir(kind + "s")
	_ = os.MkdirAll(dir, 0o755)
	j.path = filepath.Join(dir, j.Created.Format("20060102-150405")+".json")
	return j
}

func (j *journal) save() error {
	if j.path == "" {
		return errors.New("no journal path")
	}
	b, _ := json.MarshalIndent(j, "", "  ")
	tmp := j.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, j.path)
}

func (j *journal) record(i int, msg string, landed map[string]string, err error) error {
	now := time.Now()
	p := &j.Items[i]
	p.Finished, p.Trashed = &now, landed
	p.Status = "ok"
	if err != nil {
		p.Status, p.Error = "failed", err.Error()
	} else if msg == "already gone" {
		p.Status = "skipped"
	}
	return j.save()
}

func (j *journal) finish() error {
	j.FreeAfter, _ = diskFree(home)
	return j.save()
}

func loadJournal(p string) (*journal, error) {
	b, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	j := &journal{path: p}
	return j, json.Unmarshal(b, j)
}

func (p planItem) item() *Item {
	it := &Item{Title: p.Title, Sub: p.Sub, Paths: p.Paths, Cmds: p.Cmds, Dir: p.Dir, Restore: p.Restore, Estimate: p.Frees}
	for a, n := range actionNames {
		if n == p.Action {
			it.Action = a
		}
	}
	for r, n := range riskNames {
		if n == p.Risk {
			it.Risk = Risk(r)
		}
	}
	return it
}
