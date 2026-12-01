package main

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// Stems taken from a real Yarn 4 global cache: a wrong one would offer a zip that is in use.
func TestYarnZipStemMatchesYarn(t *testing.T) {
	for res, want := range map[string]string{
		"@types/node@npm:24.10.8": "@types-node-npm-24.10.8-682e5bee72",
		"typescript@patch:typescript@npm%3A4.9.5#optional!builtin<compat/typescript>::version=4.9.5&hash=289587": "typescript-patch-32ada147aa",
	} {
		if got := yarnZipStem(res); got != want {
			t.Errorf("yarnZipStem(%q) = %q, want %q", res, got, want)
		}
	}
}

const testLock = `"example-schemas@npm:3.19591.0":
  version: 3.19591.0
  resolution: "example-schemas@npm:3.19591.0"

"@types/node@npm:^24":
  version: 24.10.8
  resolution: "@types/node@npm:24.10.8"
`

func TestStaleYarnZipsKeepsWhatALockfileUses(t *testing.T) {
	d := t.TempDir()
	writeFile(t, d+"/yarn.lock", 0)
	must(t, os.WriteFile(d+"/yarn.lock", []byte(testLock), 0o644))
	cache := d + "/cache"
	for name, size := range map[string]int{
		"example-schemas-npm-3.19591.0-0a91780294-10c0.zip":       100,
		"example-schemas-npm-3.19534.0-0000000000-10c0.zip":       300,
		"@types-node-npm-24.10.8-682e5bee72-c0ffee1234.zip":       100,
		"left-pad-npm-1.3.0-aaaaaaaaaa-10c0.zip":                  500,
		"01834509d5bc1a17.npm":                                    900,
		"example-schemas-npm-3.19591.0-0a91780294-10c0.zip.flock": 900,
	} {
		writeFile(t, filepath.Join(cache, name), size)
	}
	used := map[string]bool{}
	yarnLockStems(d+"/yarn.lock", used)
	paths, bytes, _ := staleYarnZips(cache, used)
	var names []string
	for _, p := range paths {
		names = append(names, filepath.Base(p))
	}
	sort.Strings(names)
	want := "example-schemas-npm-3.19534.0-0000000000-10c0.zip left-pad-npm-1.3.0-aaaaaaaaaa-10c0.zip"
	if got := strings.Join(names, " "); got != want {
		t.Errorf("stale = %s\nwant    %s", got, want)
	}
	if bytes != 800 {
		t.Errorf("bytes = %d, want 800", bytes)
	}
}

func TestYarnStoreOrphansSkipsLinkedAndFreshFiles(t *testing.T) {
	d := t.TempDir()
	writeFile(t, d+"/store/v1/00/orphan.dat", 64<<10)
	writeFile(t, d+"/store/v1/01/linked.dat", 64<<10)
	must(t, os.MkdirAll(d+"/nm", 0o755))
	must(t, os.Link(d+"/store/v1/01/linked.dat", d+"/nm/linked.js"))
	if n, bytes := yarnStoreOrphans(d+"/store", time.Now().Add(time.Hour)); n != 1 || bytes < 64<<10 {
		t.Errorf("orphans = %d files, %d bytes; want the one unlinked 64 KiB file", n, bytes)
	}
	if n, _ := yarnStoreOrphans(d+"/store", time.Now().Add(-time.Hour)); n != 0 {
		t.Errorf("orphans = %d, want 0: a file this new may belong to a running install", n)
	}
}

func TestSrcYarnUnusedOffersBothRowsInsideTheWholeFolderRows(t *testing.T) {
	d, _ := filepath.EvalSymlinks(t.TempDir())
	must(t, os.MkdirAll(d+"/repo", 0o755))
	must(t, os.WriteFile(d+"/repo/yarn.lock", []byte(testLock), 0o644))
	writeFile(t, d+"/cache/example-schemas-npm-3.19591.0-0a91780294-10c0.zip", 1<<20)
	writeFile(t, d+"/cache/example-schemas-npm-3.19534.0-0000000000-10c0.zip", 20<<20)
	writeFile(t, d+"/store/v1/00/orphan.dat", 20<<20)
	old := time.Now().Add(-2 * time.Hour)
	must(t, os.Chtimes(d+"/store/v1/00/orphan.dat", old, old))

	s := &Scanner{w: newWalker(), ids: map[string]int{}, prio: map[string]int{}, led: &ledger{},
		locks:  []string{d + "/repo/yarn.lock"},
		caches: []cand{{d + "/cache", "Yarn global cache", "", Safe}, {d + "/store", "Yarn global store", "", Caution}}}
	var mu sync.Mutex
	got := map[string]*Item{}
	s.send = func(msg tea.Msg) {
		if m, ok := msg.(itemMsg); ok {
			mu.Lock()
			got[m.it.Title] = m.it
			mu.Unlock()
		}
	}
	emitCands(s, CatPackages, s.caches, MB)
	srcYarnUnused(s)
	s.walks.Wait()

	zips := got["Yarn cache zips no lockfile uses"]
	if zips == nil || len(zips.Paths) != 1 || !strings.Contains(zips.Paths[0], "3.19534.0") || zips.Estimate != 20<<20 {
		t.Errorf("stale zip row = %+v, want only the 3.19534.0 zip at 20 MiB", zips)
	}
	// Setting a file's mtime below its birth time moves the birth time back with it on APFS.
	orphans := got["Yarn store files nothing links to"]
	if orphans == nil || orphans.Estimate < 20<<20 || orphans.Action != ActCommand {
		t.Fatalf("orphan row = %+v, want a command row freeing the 20 MiB file", orphans)
	}
	if got["Yarn global cache"] == nil || got["Yarn global store"] == nil {
		t.Errorf("the whole-folder rows were dropped: %v", got)
	}
}

func TestChunkCoversEveryPathInOrder(t *testing.T) {
	paths := []string{"a", "b", "c", "d", "e"}
	var flat []string
	for _, b := range chunk(paths, 2) {
		if len(b) > 2 {
			t.Errorf("batch %v is over the limit", b)
		}
		flat = append(flat, b...)
	}
	if strings.Join(flat, "") != "abcde" {
		t.Errorf("chunks = %v", flat)
	}
}
