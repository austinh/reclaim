package main

import (
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// bruteFree stats every name under the selected items and frees an inode only when
// every one of its links lives inside the selection. It shares no code with the tracker.
func bruteFree(t *testing.T, dirs []string) int64 {
	t.Helper()
	type ino struct {
		size  int64
		nlink uint16
		seen  uint16
	}
	inodes := map[uint64]*ino{}
	var dirBytes int64
	for _, d := range dirs {
		must(t, filepath.Walk(d, func(p string, fi os.FileInfo, err error) error {
			if err != nil {
				return err
			}
			var st unix.Stat_t
			if err := unix.Lstat(p, &st); err != nil {
				return err
			}
			if fi.IsDir() {
				dirBytes += st.Blocks * 512
				return nil
			}
			r := inodes[st.Ino]
			if r == nil {
				r = &ino{size: st.Blocks * 512, nlink: st.Nlink}
				inodes[st.Ino] = r
			}
			r.seen++
			return nil
		}))
	}
	n := dirBytes
	for _, r := range inodes {
		if r.seen >= r.nlink {
			n += r.size
		}
	}
	return n
}

func TestFreeOfMatchesBruteForceOnRandomHardlinkGraphs(t *testing.T) {
	const items, rounds = 4, 25
	rng := rand.New(rand.NewSource(1))
	for round := 0; round < rounds; round++ {
		d := t.TempDir()
		var dirs []string
		for i := 0; i < items; i++ {
			dirs = append(dirs, filepath.Join(d, fmt.Sprintf("item%d", i)))
		}
		dirs = append(dirs, filepath.Join(d, "outside"))
		for i := 0; i < 30; i++ {
			src := filepath.Join(dirs[rng.Intn(len(dirs))], fmt.Sprintf("f%d", i))
			randFile(t, src, 1+rng.Intn(48<<10))
			for k := rng.Intn(4); k > 0; k-- {
				dst := filepath.Join(dirs[rng.Intn(len(dirs))], fmt.Sprintf("f%d-l%d", i, k))
				must(t, os.MkdirAll(filepath.Dir(dst), 0o755))
				must(t, os.Link(src, dst))
			}
		}

		w := newWalker()
		m := newModel(&Scanner{w: w, led: &ledger{Costs: map[string]costEntry{}}})
		for id := 0; id < items; id++ {
			must(t, os.MkdirAll(dirs[id], 0o755))
			a := &acc{}
			w.size(id, []string{dirs[id]}, a)
			m.apply(itemMsg{&Item{ID: id, Measure: true, Paths: []string{dirs[id]}}})
			m.apply(sizedMsg{id: id, bytes: a.bytes.Load(), uniq: a.uniq.Load(), files: a.files.Load()})
		}
		bs, pinned := w.tr.buckets()
		m.apply(scanDoneMsg{buckets: bs, pinned: pinned})

		for mask := 1; mask < 1<<items; mask++ {
			var sel []*Item
			var sdirs []string
			var names []string
			for id := 0; id < items; id++ {
				if mask&(1<<id) != 0 {
					sel = append(sel, m.byID[id])
					sdirs = append(sdirs, dirs[id])
					names = append(names, fmt.Sprint(id))
				}
			}
			if got, want := m.freeOf(sel), bruteFree(t, sdirs); got != want {
				t.Fatalf("round %d, items {%s}: freeOf=%d brute force=%d", round, strings.Join(names, ","), got, want)
			}
		}
	}
}
