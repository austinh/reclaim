package main

import (
	"context"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"testing"
)

func TestExecuteCommandAndMissingPath(t *testing.T) {
	it := &Item{Action: ActCommand, Cmds: [][]string{{"true"}}}
	if _, _, err := execute(context.Background(), it); err != nil {
		t.Fatal(err)
	}
	bad := &Item{Action: ActCommand, Cmds: [][]string{{"false"}}}
	if _, _, err := execute(context.Background(), bad); err == nil {
		t.Fatal("want error from failing command")
	}
	gone := &Item{Action: ActTrash, Paths: []string{filepath.Join(t.TempDir(), "nope")}}
	if out, _, err := execute(context.Background(), gone); err != nil || out != "already gone" {
		t.Fatalf("missing path: out=%q err=%v", out, err)
	}
}

// Moves a real temp file to the user's Trash and puts it back, so it only runs when asked.
func TestExecuteTrashAndPutBack(t *testing.T) {
	if os.Getenv("RECLAIM_TRASH_TEST") == "" {
		t.Skip("set RECLAIM_TRASH_TEST=1 to move a temp file to the Trash")
	}
	home, _ = os.UserHomeDir()
	p := filepath.Join(t.TempDir(), "reclaim-selftest.txt")
	must(t, os.WriteFile(p, []byte("reclaim"), 0o644))
	it := &Item{Action: ActTrash, Paths: []string{p}}
	out, landed, err := execute(context.Background(), it)
	if err != nil || out != "moved to Trash" {
		t.Fatalf("out=%q err=%v", out, err)
	}
	if exists(p) {
		t.Fatal("file still present")
	}
	dest, ok := landed[p]
	if !ok || !exists(dest) {
		t.Fatalf("trash didn't report where %s landed: %v", p, landed)
	}
	must(t, os.Rename(dest, p))
	if b, err := os.ReadFile(p); err != nil || string(b) != "reclaim" {
		t.Fatalf("put back gave %q, %v", b, err)
	}
}

func TestJournalRoundTripsPlan(t *testing.T) {
	home = t.TempDir()
	it := &Item{Title: "x", Action: ActCommand, Cmds: [][]string{{"true"}}, Risk: Caution, Restore: "git branch x abc"}
	j := newJournal("plan", []*Item{it}, true)
	must(t, j.save())
	back, err := loadJournal(j.path)
	must(t, err)
	got := back.Items[0].item()
	if got.Action != ActCommand || got.Risk != Caution || got.Restore != it.Restore || got.Cmds[0][0] != "true" {
		t.Fatalf("plan didn't round-trip: %+v", got)
	}
}

func TestEmptyOnlyTouchesTrashFolders(t *testing.T) {
	home = t.TempDir()
	outside := filepath.Join(t.TempDir(), "precious")
	must(t, os.WriteFile(outside, []byte("keep"), 0o644))
	j := &journal{path: filepath.Join(t.TempDir(), "run.json"), Items: []planItem{
		{Title: "x", Status: "ok", Trashed: map[string]string{"/orig/precious": outside}},
	}}
	r := emptyRun(j)
	if r.removed != 0 || len(r.errs) != 1 || !exists(outside) {
		t.Fatalf("emptied a path outside the Trash: removed=%d errs=%v exists=%v", r.removed, r.errs, exists(outside))
	}
}

func TestMakeWritableLetsReadOnlyTreesBeRemoved(t *testing.T) {
	d := filepath.Join(t.TempDir(), "mod")
	randFile(t, d+"/pkg@v1/a.go", 10)
	must(t, os.Chmod(d+"/pkg@v1", 0o555))
	must(t, os.Chmod(d, 0o555))
	makeWritable(d)
	must(t, os.RemoveAll(d))
}

// ~/.Trash is TCC-protected: opening it fails without Full Disk Access, so deleting in place
// does too. This trashes a real throwaway folder and empties it through the journal.
func TestEmptyWorksOnTheProtectedTrash(t *testing.T) {
	if os.Getenv("RECLAIM_TRASH_TEST") == "" {
		t.Skip("set RECLAIM_TRASH_TEST=1 to trash and then empty a throwaway folder")
	}
	home, _ = os.UserHomeDir()
	d := filepath.Join(t.TempDir(), fmt.Sprintf("reclaim-empty-selftest-%d", os.Getpid()))
	randFile(t, d+"/mod@v1/a.go", 4096)
	must(t, os.Chmod(d+"/mod@v1", 0o555))
	it := &Item{Title: "selftest", Action: ActTrash, Paths: []string{d}}
	j := newJournal("run", []*Item{it}, true)
	j.path = filepath.Join(t.TempDir(), "run.json")
	msg, landed, err := execute(context.Background(), it)
	must(t, err)
	j.record(0, msg, landed, nil)
	r := emptyRun(j)
	if r.removed != 1 || len(r.errs) > 0 {
		t.Fatalf("removed %d, errs %v", r.removed, r.errs)
	}
	if exists(landed[d]) {
		t.Fatalf("%s still in the Trash", landed[d])
	}
}

func TestInTrashAcceptsTheAccountTrashWhenHomeIsOverridden(t *testing.T) {
	home = t.TempDir()
	u, err := user.Current()
	must(t, err)
	if !inTrash(filepath.Join(u.HomeDir, ".Trash", "node_modules 20-08-31-865")) {
		t.Fatal("refused the account's own Trash under an overridden HOME")
	}
	if inTrash(filepath.Join(u.HomeDir, "code", "webapp")) || inTrash(filepath.Join(home, ".Trashy", "x")) {
		t.Fatal("accepted a path outside any Trash")
	}
}
