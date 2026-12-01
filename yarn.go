package main

import (
	"crypto/sha512"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"
)

var (
	yarnResolution = regexp.MustCompile(`(?m)^  resolution: "(.+)"$`)
	yarnLocator    = regexp.MustCompile(`^(?:@([^/]+)/)?([^@/]+)@(.+)$`)
	yarnSemver     = regexp.MustCompile(`^\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$`)
	yarnZipSuffix  = regexp.MustCompile(`-[^-]+\.zip$`)
)

func sha512hex(parts ...string) string {
	h := sha512.New()
	for _, p := range parts {
		h.Write([]byte(p))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// yarnZipStem is the cache file name Yarn Berry gives a lockfile resolution, without the
// trailing "-<cache key or checksum>.zip": that part differs between the global cache and a
// repo's cacheFolder. Mirrors structUtils.slugifyLocator.
func yarnZipStem(resolution string) string {
	g := yarnLocator.FindStringSubmatch(resolution)
	if g == nil {
		return ""
	}
	scope, name, ref := g[1], g[2], g[3]
	ident, human := sha512hex(scope, name), name
	if scope != "" {
		human = "@" + scope + "-" + name
	}
	proto, sel := "exotic", ref
	if i := strings.IndexByte(ref, ':'); i >= 0 && !strings.Contains(ref[:i], "#") {
		proto, sel = ref[:i], ref[i+1:]
	}
	sel, _, _ = strings.Cut(sel, "#")
	if yarnSemver.MatchString(sel) {
		proto += "-" + sel
	}
	return human + "-" + proto + "-" + sha512hex(ident, ref)[:10]
}

func yarnLockStems(lock string, into map[string]bool) {
	b, err := os.ReadFile(lock)
	if err != nil {
		return
	}
	for _, g := range yarnResolution.FindAllSubmatch(b, -1) {
		if s := yarnZipStem(string(g[1])); s != "" {
			into[s] = true
		}
	}
}

// staleYarnZips lists the zips in a Yarn cache folder that no given lockfile resolves to.
func staleYarnZips(dir string, used map[string]bool) (paths []string, bytes int64, newest time.Time) {
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		n := e.Name()
		if e.IsDir() || !strings.HasSuffix(n, ".zip") || used[yarnZipSuffix.ReplaceAllString(n, "")] {
			continue
		}
		fi, err := e.Info()
		if err != nil {
			continue
		}
		paths = append(paths, filepath.Join(dir, n))
		bytes += fi.Size()
		if fi.ModTime().After(newest) {
			newest = fi.ModTime()
		}
	}
	return
}

// yarnOrphanAge keeps a running install safe: it writes a store file before linking it.
const yarnOrphanAge = time.Hour

// yarnStoreOrphans counts store files that no node_modules hardlinks any more.
func yarnStoreOrphans(store string, before time.Time) (n, bytes int64) {
	_ = filepath.WalkDir(store, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return nil
		}
		st, ok := fi.Sys().(*syscall.Stat_t)
		if !ok || st.Nlink != 1 || !time.Unix(st.Birthtimespec.Sec, 0).Before(before) {
			return nil
		}
		n++
		bytes += st.Blocks * 512
		return nil
	})
	return
}

func (s *Scanner) emitStaleZips(title, dir string, used map[string]bool) {
	paths, bytes, newest := staleYarnZips(dir, used)
	if len(paths) == 0 {
		return
	}
	s.emit(&Item{Cat: CatPackages, Prio: 5, Title: title, Sub: fmt.Sprintf("%s · %d %s", tilde(dir), len(paths), plural(len(paths), "zip", "zips")),
		Note:  fmt.Sprintf("Package versions no yarn.lock in %d %s resolves to, such as superseded version bumps. Yarn re-downloads one if a branch needs it again.", len(s.locks), plural(len(s.locks), "scanned checkout", "scanned checkouts")),
		Paths: paths, Estimate: bytes, Risk: Safe, Action: ActTrash, MinShow: 10 * MB, Active: newest})
}

// srcYarnUnused offers the parts of Yarn's cache and store that nothing uses, since the
// whole-folder rows free little while node_modules hardlinks into the store.
func srcYarnUnused(s *Scanner) {
	used := map[string]bool{}
	for _, l := range s.locks {
		yarnLockStems(l, used)
	}
	for _, c := range s.caches {
		switch {
		case c.title == "Yarn global cache" && len(used) > 0:
			s.emitStaleZips("Yarn cache zips no lockfile uses", c.p, used)
		case c.title == "Yarn global store" && isDir(c.p):
			n, bytes := yarnStoreOrphans(c.p, time.Now().Add(-yarnOrphanAge))
			if n == 0 {
				continue
			}
			s.emit(&Item{Cat: CatPackages, Prio: 5, Title: "Yarn store files nothing links to", Sub: fmt.Sprintf("%s · %s files", tilde(c.p), count(n)),
				Note:   "No node_modules hardlinks these any more. Yarn rewrites one from its cache zip if an install needs it. Files under an hour old are left for a running install.",
				Cmds:   [][]string{{"find", c.p, "-type", "f", "-links", "1", "-Bmin", "+60", "-delete"}},
				Action: ActCommand, Estimate: bytes, Risk: Safe, MinShow: 10 * MB,
				Restore: "# yarn install rewrites the files it needs"})
		}
	}
	if len(used) == 0 {
		return
	}
	for _, r := range s.repos {
		cf := readYarnrc(r + "/.yarnrc.yml")["cacheFolder"]
		if cf == "" || filepath.IsAbs(cf) || strings.HasPrefix(cf, "~") {
			continue
		}
		s.emitStaleZips(filepath.Base(r)+" Yarn cache zips no lockfile uses", filepath.Join(r, cf), used)
	}
}
