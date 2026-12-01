package main

import (
	"fmt"
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// inTrash guards the one permanent delete reclaim does on its own: only paths a run moved
// into a Trash folder (~/.Trash, or a volume's .Trashes) can be emptied.
func inTrash(p string) bool {
	p = filepath.Clean(p)
	for _, h := range trashHomes() {
		if strings.HasPrefix(p, filepath.Join(h, ".Trash")+"/") {
			return true
		}
	}
	return strings.Contains(p, "/.Trashes/")
}

// trashHomes is $HOME plus the account's home from the user database: /usr/bin/trash moves
// into the account's Trash even when HOME is overridden (sudo, a sandboxed run).
func trashHomes() []string {
	hs := []string{home}
	if u, err := user.Current(); err == nil && u.HomeDir != "" && u.HomeDir != home {
		hs = append(hs, u.HomeDir)
	}
	return hs
}

// makeWritable lets RemoveAll through read-only trees like the Go module cache.
// WalkDir visits a directory before listing it, so fixing its mode first lets it list.
func makeWritable(root string) {
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if d != nil && d.IsDir() {
			if fi, err := os.Lstat(p); err == nil {
				_ = os.Chmod(p, fi.Mode().Perm()|0o700)
			}
		}
		return nil
	})
}

// settledFreeAt waits for APFS to return freed blocks, so the measured gain is the delete's.
func settledFreeAt(p string) int64 {
	unix.Sync()
	prev, _ := diskFree(p)
	for i := 0; i < 30; i++ {
		time.Sleep(100 * time.Millisecond)
		unix.Sync()
		cur, _ := diskFree(p)
		if cur == prev {
			break
		}
		prev = cur
	}
	return int64(prev)
}

type emptyResult struct {
	removed   int
	predicted int64
	measured  int64
	errs      []string
}

// pendingTrash is what a run moved to the Trash that is still there and hasn't been emptied.
func pendingTrash(j *journal) (n int, predicted int64) {
	for _, p := range j.Items {
		moved := false
		for orig, dest := range p.Trashed {
			if !p.Emptied[orig] && exists(dest) {
				n++
				moved = true
			}
		}
		if moved && p.Status == "ok" {
			predicted += p.Frees
		}
	}
	return
}

// emptyRun permanently deletes this run's items from the Trash and records what the
// volume actually got back next to what the scan predicted.
func emptyRun(j *journal) emptyResult {
	var r emptyResult
	_, r.predicted = pendingTrash(j)
	// Measure the volume the Trash items are on, which is home's unless they came off another disk.
	vol := home
	for _, p := range j.Items {
		for orig, dest := range p.Trashed {
			if !p.Emptied[orig] && exists(dest) {
				vol = filepath.Dir(dest)
			}
		}
	}
	before := settledFreeAt(vol)
	for i := range j.Items {
		p := &j.Items[i]
		for orig, dest := range p.Trashed {
			if p.Emptied[orig] || !exists(dest) {
				continue
			}
			if !inTrash(dest) {
				r.errs = append(r.errs, tilde(dest)+" isn't in a Trash folder, left alone")
				continue
			}
			if err := removeFromTrash(dest); err != nil {
				r.errs = append(r.errs, tilde(dest)+": "+err.Error())
				continue
			}
			if p.Emptied == nil {
				p.Emptied = map[string]bool{}
			}
			p.Emptied[orig] = true
			r.removed++
		}
	}
	r.measured = settledFreeAt(vol) - before
	now := time.Now()
	j.EmptiedAt, j.MeasuredFreed, j.PredictedFreed = &now, j.MeasuredFreed+r.measured, j.PredictedFreed+r.predicted
	_ = j.save()
	return r
}

func (r emptyResult) String() string {
	s := fmt.Sprintf("Emptied %d items. Disk free went up %s (the scan predicted %s).", r.removed, human(r.measured), human(r.predicted))
	if r.removed == 0 {
		s = "Nothing was emptied."
	}
	if len(r.errs) > 0 {
		s += fmt.Sprintf(" %d are still in the Trash (%s); reclaim empty retries them.", len(r.errs), r.errs[0])
	}
	return s
}

// removeFromTrash deletes one item a run put in the Trash. macOS's privacy protection won't
// let a terminal app open ~/.Trash without Full Disk Access, and RemoveAll opens the parent
// directory first, so deleting in place fails. Moving a known item out by name is allowed:
// move it into a private staging dir on the same volume, then delete it there.
func removeFromTrash(dest string) error {
	makeWritable(dest)
	if err := os.RemoveAll(dest); err == nil {
		return nil
	}
	root := stateDir("emptying")
	if err := os.MkdirAll(root, 0o700); err != nil || devOf(root) != devOf(dest) {
		// Another volume's .Trashes: stage beside it, which stays on that volume.
		root = filepath.Join(filepath.Dir(filepath.Dir(dest)), ".reclaim-emptying")
		if err := os.MkdirAll(root, 0o700); err != nil {
			return err
		}
	}
	stage, err := os.MkdirTemp(root, "run-")
	if err != nil {
		return err
	}
	if err := os.Rename(dest, filepath.Join(stage, filepath.Base(dest))); err != nil {
		_ = os.Remove(stage)
		return fmt.Errorf("couldn't move it out of the Trash to delete it: %w", err)
	}
	makeWritable(stage)
	return os.RemoveAll(stage)
}

// runEmpty is `reclaim empty [RUN]`: the same step as the done screen's question, later.
func runEmpty(args []string) {
	j := pickJournal("run", args)
	n, pred := pendingTrash(j)
	fmt.Println(sLogo.Render("reclaim") + "  " + sBold.Render("empty run "+j.Created.Local().Format("Jan 2 15:04")) + sDim.Render("  "+tilde(j.path)))
	if n == 0 {
		fmt.Println(sDim.Render("  nothing from this run is left in the Trash"))
		return
	}
	for _, p := range j.Items {
		for orig, dest := range p.Trashed {
			if !p.Emptied[orig] && exists(dest) {
				fmt.Println("  " + sRed.Render("✗") + " " + sText.Render(tilde(orig)))
			}
		}
	}
	if !confirm(fmt.Sprintf("\n  Empty these %d items from the Trash (≈ %s)? They can't be put back after.", n, human(pred))) {
		return
	}
	r := emptyRun(j)
	fmt.Println("  " + sText.Render(r.String()))
}
