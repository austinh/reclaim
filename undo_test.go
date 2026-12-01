package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestUndoPutsBackPathsOfFailedItemsNewestFirst(t *testing.T) {
	dir := t.TempDir()
	orig, dest := filepath.Join(dir, "wt"), filepath.Join(dir, "Trash", "wt")
	if err := os.MkdirAll(dest, 0o755); err != nil {
		t.Fatal(err)
	}
	j := &journal{Items: []planItem{
		{Title: "worktree", Action: "trash", Status: "failed", Error: "trashed, then git worktree prune failed",
			Trashed: map[string]string{orig: dest}},
		{Title: "branch", Action: "run", Status: "ok", Restore: "true"},
		{Title: "failed image delete", Action: "run", Status: "failed", Restore: "false", Paths: []string{dir}},
		{Title: "gc", Action: "run", Status: "ok"},
	}}
	steps, cant := undoSteps(j)
	if len(steps) != 2 || steps[0].desc != "run true" || !strings.HasPrefix(steps[1].desc, "put back ") {
		t.Fatalf("steps = %+v, want the branch restore, then the failed item's trashed path", steps)
	}
	if len(cant) != 1 || !strings.HasPrefix(cant[0], "gc") {
		t.Errorf("cant = %v", cant)
	}
	for _, s := range steps {
		if err := s.do(); err != nil {
			t.Fatal(err)
		}
	}
	if !exists(orig) || exists(dest) {
		t.Error("trashed path of the failed item was not put back")
	}
}

// A branch delete killed after the ref went is recorded as failed, and still has to come back.
func TestUndoReplaysRestoreOfFailedCommandWhosePathsAreGone(t *testing.T) {
	j := &journal{Items: []planItem{{Title: "branch", Action: "run", Status: "failed", Restore: "true"}}}
	if steps, _ := undoSteps(j); len(steps) != 1 || steps[0].desc != "run true" {
		t.Fatalf("steps = %+v, want the restore line", steps)
	}
}

func TestCancelKillsCommandGroupButReturns(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	it := &Item{Action: ActCommand, Cmds: [][]string{{"/bin/sh", "-c", "sleep 30 & wait"}}}
	go func() { time.Sleep(200 * time.Millisecond); cancel() }()
	t0 := time.Now()
	if _, _, err := execute(ctx, it); err == nil || !strings.HasPrefix(err.Error(), "stopped") {
		t.Fatalf("err = %v, want a stopped error", err)
	}
	if d := time.Since(t0); d > 2*time.Second {
		t.Fatalf("cancel took %s: a grandchild held the run open", d)
	}
}
