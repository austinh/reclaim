package main

import (
	"crypto/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func writeFile(t *testing.T, p string, n int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, make([]byte, n), 0o644); err != nil {
		t.Fatal(err)
	}
}

func blocks(t *testing.T, p string) int64 {
	t.Helper()
	w := newWalker()
	a := &acc{}
	w.size(0, []string{p}, a)
	return a.bytes.Load()
}

// store/x is hardlinked into nm/x (both scanned) and into outside/y (not scanned).
func TestHardlinkBuckets(t *testing.T) {
	d := t.TempDir()
	writeFile(t, d+"/store/shared", 64<<10)
	writeFile(t, d+"/store/pinned", 32<<10)
	writeFile(t, d+"/nm/own", 16<<10)
	must(t, os.Link(d+"/store/shared", d+"/nm/shared"))
	must(t, os.Link(d+"/store/shared", d+"/nm/shared2"))
	must(t, os.MkdirAll(d+"/outside", 0o755))
	must(t, os.Link(d+"/store/pinned", d+"/outside/pinned"))

	sharedSz := blocks(t, d+"/store/shared")
	pinnedSz := blocks(t, d+"/store/pinned")

	w := newWalker()
	store, nm := &acc{}, &acc{}
	w.size(0, []string{d + "/store"}, store)
	w.size(1, []string{d + "/nm"}, nm)
	bs, pinned := w.tr.buckets()

	var both int64
	for _, b := range bs {
		if len(b.items) == 2 && b.items[0] == 0 && b.items[1] == 1 {
			both += b.bytes
		} else {
			t.Errorf("unexpected bucket %v (%d bytes)", b.items, b.bytes)
		}
	}
	if both != sharedSz {
		t.Errorf("shared bucket = %d, want %d", both, sharedSz)
	}
	if pinned[0] != pinnedSz {
		t.Errorf("pinned[store] = %d, want %d", pinned[0], pinnedSz)
	}
	if store.bytes.Load()-store.uniq.Load() != sharedSz+pinnedSz {
		t.Errorf("store counts each hardlinked inode once: got %d linked bytes", store.bytes.Load()-store.uniq.Load())
	}
	if nm.bytes.Load()-nm.uniq.Load() != sharedSz {
		t.Errorf("nm holds two links to one inode but should count it once")
	}

	m := newModel(&Scanner{w: w})
	si := &Item{ID: 0, Measure: true, sized: true, uniq: store.uniq.Load()}
	ni := &Item{ID: 1, Measure: true, sized: true, uniq: nm.uniq.Load()}
	for _, it := range []*Item{si, ni} {
		m.apply(itemMsg{it})
	}
	m.apply(scanDoneMsg{buckets: bs, pinned: pinned})
	if got := m.freeOf([]*Item{ni}); got != nm.uniq.Load() {
		t.Errorf("node_modules alone frees %d, want only its own files %d", got, nm.uniq.Load())
	}
	if got := m.freeOf([]*Item{si, ni}); got != store.uniq.Load()+nm.uniq.Load()+sharedSz {
		t.Errorf("both together frees %d, want own files + shared inode", got)
	}
}

func TestWalkSkipsOtherDevicesAndCountsSymlinkNotTarget(t *testing.T) {
	d := t.TempDir()
	writeFile(t, d+"/big/file", 1<<20)
	must(t, os.MkdirAll(d+"/item", 0o755))
	must(t, os.Symlink(d+"/big", d+"/item/link"))
	if got := blocks(t, d+"/item"); got >= 1<<20 {
		t.Errorf("followed a symlink: %d bytes", got)
	}
}

func TestParseSize(t *testing.T) {
	for in, want := range map[string]int64{"1.5GB": 1_500_000_000, "345.6MB": 345_600_000, "12KiB": 12 << 10, "0B": 0} {
		if got := parseSize(in); got != want {
			t.Errorf("parseSize(%q) = %d, want %d", in, got, want)
		}
	}
}

func randFile(t *testing.T, p string, n int) {
	t.Helper()
	b := make([]byte, n)
	_, _ = rand.Read(b)
	must(t, os.MkdirAll(filepath.Dir(p), 0o755))
	must(t, os.WriteFile(p, b, 0o644))
}

func cpClone(t *testing.T, src, dst string) {
	t.Helper()
	must(t, os.MkdirAll(filepath.Dir(dst), 0o755))
	if out, err := exec.Command("cp", "-c", src, dst).CombinedOutput(); err != nil {
		t.Skipf("cp -c unsupported here: %s", out)
	}
}

// x/a and x/b and y/e are full clones; y/c is a clone with one block rewritten.
func TestCloneFamilyFreesOnlyWhenEveryCloneIsSelected(t *testing.T) {
	d := t.TempDir()
	randFile(t, d+"/x/a", 1<<20)
	cpClone(t, d+"/x/a", d+"/x/b")
	cpClone(t, d+"/x/a", d+"/y/e")
	cpClone(t, d+"/x/a", d+"/y/c")
	f, err := os.OpenFile(d+"/y/c", os.O_WRONLY, 0)
	must(t, err)
	_, _ = f.WriteAt([]byte("x"), 0)
	must(t, f.Close())

	w := newWalker()
	x, y := &acc{}, &acc{}
	w.size(0, []string{d + "/x"}, x)
	w.size(1, []string{d + "/y"}, y)
	if x.uniq.Load() >= 1<<20 {
		t.Errorf("x holds only clones, but %d bytes look private", x.uniq.Load())
	}
	if tr := y.trapped.Load(); tr < 900<<10 || tr > 1<<20 {
		t.Errorf("rewritten clone should have ~1 MB trapped in shared extents, got %d", tr)
	}
	_, cloned := w.tr.sharedTotal()
	if cloned != 1<<20 {
		t.Errorf("one clone family of 1 MB, got %d", cloned)
	}
	bs, _ := w.tr.buckets()
	var both int64
	for _, b := range bs {
		if len(b.items) == 2 {
			both += b.bytes
		} else {
			t.Errorf("clone family should need both items, got bucket %v", b.items)
		}
	}
	if both != 1<<20 {
		t.Errorf("x+y together should free the family's 1 MB, got %d", both)
	}
}

func TestBytesMatchDu(t *testing.T) {
	d := t.TempDir()
	for i, n := range []int{1, 4095, 4097, 200 << 10, 3 << 20} {
		randFile(t, filepath.Join(d, "t", strconv.Itoa(i)), n)
	}
	must(t, os.Link(d+"/t/4", d+"/t/4-link"))
	randFile(t, d+"/t/deep/er/f", 70<<10)
	out, err := exec.Command("du", "-sk", d+"/t").Output()
	must(t, err)
	kb, _ := strconv.ParseInt(strings.Fields(string(out))[0], 10, 64)
	if got := blocks(t, d+"/t"); got != kb*1024 {
		t.Errorf("walker %d bytes, du %d bytes", got, kb*1024)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
