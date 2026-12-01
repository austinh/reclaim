package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// mountSandbox makes a throwaway APFS volume so frees can be measured as real statfs deltas.
func mountSandbox(t *testing.T) string {
	t.Helper()
	if os.Getenv("RECLAIM_SANDBOX") == "" {
		t.Skip("set RECLAIM_SANDBOX=1 to create and mount a throwaway APFS sparse image")
	}
	d, err := os.MkdirTemp("", "reclaim-sandbox")
	must(t, err)
	img, mnt := filepath.Join(d, "sb"), filepath.Join(d, "mnt")
	must(t, os.Mkdir(mnt, 0o755))
	if out, err := exec.Command("hdiutil", "create", "-quiet", "-size", "1g", "-fs", "APFS", "-type", "SPARSE", "-volname", "reclaimsb", img).CombinedOutput(); err != nil {
		t.Fatalf("hdiutil create: %s", out)
	}
	if out, err := exec.Command("hdiutil", "attach", "-quiet", "-nobrowse", "-noautoopen", "-mountpoint", mnt, img+".sparseimage").CombinedOutput(); err != nil {
		t.Fatalf("hdiutil attach: %s", out)
	}
	t.Cleanup(func() {
		_ = exec.Command("hdiutil", "detach", "-quiet", "-force", mnt).Run()
		_ = exec.Command("/usr/bin/trash", d).Run()
	})
	return mnt
}

func volFree(t *testing.T, p string) int64 {
	t.Helper()
	var st unix.Statfs_t
	must(t, unix.Statfs(p, &st))
	return int64(st.Bavail) * int64(st.Bsize)
}

// settledFree waits for APFS to finish returning freed blocks to the container.
func settledFree(t *testing.T, p string) int64 {
	unix.Sync()
	prev := volFree(t, p)
	for i := 0; i < 40; i++ {
		time.Sleep(100 * time.Millisecond)
		unix.Sync()
		cur := volFree(t, p)
		if cur == prev {
			return cur
		}
		prev = cur
	}
	return prev
}

type scenario struct {
	exact bool
	name  string
	seed  func(t *testing.T, root string) []string
	picks [][]int
}

const mib = 1 << 20

var scenarios = []scenario{
	{
		exact: true,
		name:  "hardlinks",
		seed: func(t *testing.T, r string) []string {
			for i := 0; i < 20; i++ {
				randFile(t, fmt.Sprintf("%s/store/f%02d", r, i), 2*mib)
			}
			for i := 0; i < 15; i++ {
				must(t, os.MkdirAll(r+"/nm", 0o755))
				must(t, os.Link(fmt.Sprintf("%s/store/f%02d", r, i), fmt.Sprintf("%s/nm/l%02d", r, i)))
			}
			for i := 0; i < 5; i++ {
				randFile(t, fmt.Sprintf("%s/nm/own%02d", r, i), 2*mib)
			}
			return []string{r + "/store", r + "/nm"}
		},
		picks: [][]int{{1}, {0}, {0, 1}},
	},
	{
		name: "clones",
		seed: func(t *testing.T, r string) []string {
			randFile(t, r+"/x/a", 8*mib)
			cpClone(t, r+"/x/a", r+"/x/b")
			cpClone(t, r+"/x/a", r+"/y/e")
			cpClone(t, r+"/x/a", r+"/y/c")
			f, err := os.OpenFile(r+"/y/c", os.O_WRONLY, 0)
			must(t, err)
			_, _ = f.WriteAt(make([]byte, 64<<10), 0)
			must(t, f.Close())
			randFile(t, r+"/y/p", 4*mib)
			return []string{r + "/x", r + "/y"}
		},
		picks: [][]int{{0}, {1}, {0, 1}},
	},
	{
		// x holds two pure clones; z holds an edited clone of them that the selection leaves.
		// APFS keeps the shared extents for z, so x frees only what z rewrote: the range must
		// still contain it.
		name: "clone-diverged",
		seed: func(t *testing.T, r string) []string {
			randFile(t, r+"/x/a", 4*mib)
			cpClone(t, r+"/x/a", r+"/x/b")
			cpClone(t, r+"/x/a", r+"/z/d")
			f, err := os.OpenFile(r+"/z/d", os.O_WRONLY, 0)
			must(t, err)
			_, _ = f.WriteAt(make([]byte, 64<<10), 0)
			must(t, f.Close())
			return []string{r + "/x", r + "/z"}
		},
		picks: [][]int{{0}, {1}, {0, 1}},
	},
}

// TestPredictedFreesMatchStatfs is the external check: what reclaim says a selection frees
// must equal what the volume gets back, within 1% (64 KiB floor for metadata).
func TestPredictedFreesMatchStatfs(t *testing.T) {
	mnt := mountSandbox(t)
	for _, sc := range scenarios {
		for pi, pick := range sc.picks {
			root := filepath.Join(mnt, fmt.Sprintf("%s-%d", sc.name, pi))
			paths := sc.seed(t, root)
			unix.Sync()

			w := newWalker()
			m := newModel(&Scanner{w: w, led: &ledger{Costs: map[string]costEntry{}}})
			for id, p := range paths {
				a := &acc{}
				w.size(id, []string{p}, a)
				m.apply(itemMsg{&Item{ID: id, Measure: true, Paths: []string{p}}})
				m.apply(sizedMsg{id: id, bytes: a.bytes.Load(), uniq: a.uniq.Load(), files: a.files.Load()})
			}
			bs, pinned := w.tr.buckets()
			m.apply(scanDoneMsg{buckets: bs, pinned: pinned})
			var sel []*Item
			for _, i := range pick {
				sel = append(sel, m.byID[i])
			}
			lo, hi := m.freeRange(sel)

			before := settledFree(t, mnt)
			for _, i := range pick {
				must(t, os.RemoveAll(paths[i]))
			}
			got := settledFree(t, mnt) - before

			tol := max(hi/100, 64<<10)
			t.Logf("%-16s pick %v: predicted %s, statfs gained %s", sc.name, pick, rangeText(lo, hi), human(got))
			if got < lo-tol || got > hi+tol {
				t.Errorf("%s pick %v: predicted %d..%d bytes, volume freed %d", sc.name, pick, lo, hi, got)
			}
			if sc.exact && hi-lo > tol {
				t.Errorf("%s pick %v: expected an exact prediction, got range %d..%d", sc.name, pick, lo, hi)
			}
			_ = os.RemoveAll(root)
		}
	}
}

// TestTrashThenEmptyMatchesPrediction runs the real path: /usr/bin/trash into the sandbox
// volume's .Trashes, then emptyRun from the journal, and compares statfs with the scan.
func TestTrashThenEmptyMatchesPrediction(t *testing.T) {
	mnt := mountSandbox(t)
	home = t.TempDir()
	root := filepath.Join(mnt, "run")
	paths := scenarios[0].seed(t, root)
	unix.Sync()

	w := newWalker()
	m := newModel(&Scanner{w: w, led: &ledger{Costs: map[string]costEntry{}}})
	var items []*Item
	for id, p := range paths {
		a := &acc{}
		w.size(id, []string{p}, a)
		it := &Item{ID: id, Measure: true, Paths: []string{p}, Action: ActTrash, Title: filepath.Base(p)}
		m.apply(itemMsg{it})
		m.apply(sizedMsg{id: id, bytes: a.bytes.Load(), uniq: a.uniq.Load(), files: a.files.Load()})
		items = append(items, it)
	}
	bs, pinned := w.tr.buckets()
	m.apply(scanDoneMsg{buckets: bs, pinned: pinned})
	lo, hi := m.freeRange(items)

	j := newJournal("run", items, true)
	j.Items[0].Frees, j.Items[1].Frees = lo, 0
	for i, it := range items {
		msg, landed, err := execute(context.Background(), it)
		j.record(i, msg, landed, err)
		must(t, err)
		for _, dest := range landed {
			if !inTrash(dest) {
				t.Fatalf("trash put %s at %s, outside a Trash folder", it.Paths[0], dest)
			}
		}
	}
	if n, _ := pendingTrash(j); n != 2 {
		t.Fatalf("want 2 items waiting in the Trash, got %d", n)
	}
	r := emptyRun(j)
	tol := max(hi/100, 64<<10)
	t.Logf("trash+empty: predicted %s, statfs gained %s, removed %d", rangeText(lo, hi), human(r.measured), r.removed)
	if r.removed != 2 || len(r.errs) > 0 || r.measured < lo-tol || r.measured > hi+tol {
		t.Fatalf("empty removed %d (errs %v), freed %d, predicted %d..%d", r.removed, r.errs, r.measured, lo, hi)
	}
	if n, _ := pendingTrash(j); n != 0 {
		t.Fatalf("%d items still pending after empty", n)
	}
}
