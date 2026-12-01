package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

type itemMsg struct{ it *Item }

type updateMsg struct {
	id int
	it *Item
}

// dropMsg removes an item that a later, enclosing item covers.
type dropMsg struct{ id int }

type sizedMsg struct {
	id                 int
	bytes, uniq, files int64
	newest             int64
	ages               [len(ageEdges) + 1]int64
	denied             int64
}

type scanDoneMsg struct {
	buckets []bucket
	pinned  map[int]int64
	elapsed time.Duration
}

type Scanner struct {
	send     func(tea.Msg)
	w        *walker
	repos    []string
	locks    []string
	mu       sync.Mutex
	nextID   int
	ids      map[string]int
	prio     map[string]int
	roots    map[int]root
	walks    sync.WaitGroup
	srcTotal int
	srcDone  atomic.Int32
	caches   []cand
	led      *ledger
	known    map[string]bool
	agents   []agent
	stamp    int64
}

func newScanner(roots []string) *Scanner {
	s := &Scanner{w: newWalker(), ids: map[string]int{}, prio: map[string]int{}, led: loadLedger(), stamp: time.Now().Unix()}
	for _, r := range roots {
		ents, _ := os.ReadDir(r)
		for _, e := range ents {
			p := filepath.Join(r, e.Name())
			if isDir(filepath.Join(p, ".git")) {
				s.repos = append(s.repos, p)
			}
			// Linked worktrees count too: their .git is a file, and each may pin other versions.
			if l := filepath.Join(p, "yarn.lock"); exists(l) {
				s.locks = append(s.locks, l)
			}
		}
	}
	return s
}

// emit registers an item, deduping on its first path: the higher-Prio source names it.
func (s *Scanner) emit(it *Item) {
	key := ""
	if len(it.Paths) > 0 {
		key = filepath.Clean(it.Paths[0])
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if key != "" {
		if id, ok := s.ids[key]; ok {
			if it.Prio > s.prio[key] {
				s.prio[key] = it.Prio
				if it.Regen == "" {
					it.Regen = defaultRegen(it)
				}
				s.send(updateMsg{id, it})
			}
			return
		}
		// Two items must never cover the same files: both would count the bytes, and a hardlink
		// seen once per item would look fully held. The enclosing Trash item wins.
		if it.Measure {
			for _, r := range s.roots {
				if r.trash && anyUnder(it.Paths, r.paths) {
					return
				}
			}
			for id, r := range s.roots {
				if it.Action == ActTrash && anyUnder(r.paths, it.Paths) {
					delete(s.roots, id)
					s.w.tr.drop(id)
					s.send(dropMsg{id})
				}
			}
			if s.roots == nil {
				s.roots = map[int]root{}
			}
			s.roots[s.nextID] = root{it.Paths, it.Action == ActTrash}
		}
		s.ids[key] = s.nextID
		s.prio[key] = it.Prio
	}
	it.ID = s.nextID
	s.nextID++
	if it.Regen == "" {
		it.Regen = defaultRegen(it)
	}
	if ws := s.writersFor(it); len(ws) > 0 {
		it.Note = "⟳ launchd writes here: " + strings.Join(ws, ", ") + ". " + it.Note
	}
	if it.Measure {
		it.acc = &acc{}
		s.walks.Add(1)
	}
	s.send(itemMsg{it})
	if it.Measure {
		id, paths, a := it.ID, it.Paths, it.acc
		go func() {
			defer s.walks.Done()
			s.w.size(id, paths, a)
			m := sizedMsg{id: id, bytes: a.bytes.Load(), uniq: a.uniq.Load(), files: a.files.Load(), newest: a.newest.Load(), denied: a.denied.Load()}
			for i := range a.ages {
				m.ages[i] = a.ages[i].Load()
			}
			s.send(m)
		}()
	}
}

// root is a measured item's paths; only a Trash item may swallow items inside it.
type root struct {
	paths []string
	trash bool
}

// anyUnder reports whether one of paths lies strictly inside one of roots.
func anyUnder(paths, roots []string) bool {
	for _, p := range paths {
		for _, r := range roots {
			if strings.HasPrefix(filepath.Clean(p), filepath.Clean(r)+"/") {
				return true
			}
		}
	}
	return false
}

func (s *Scanner) Run(sources []func(*Scanner)) {
	start := time.Now()
	s.srcTotal = len(sources)
	s.prepare()
	var wg sync.WaitGroup
	for _, src := range sources {
		wg.Add(1)
		go func(f func(*Scanner)) {
			defer wg.Done()
			defer s.srcDone.Add(1)
			defer func() { _ = recover() }()
			f(s)
		}(src)
	}
	wg.Wait()
	s.walks.Wait()
	b, pinned := s.w.tr.buckets()
	s.send(scanDoneMsg{b, pinned, time.Since(start)})
}

var allSources = []func(*Scanner){
	srcPackages, srcYarnUnused, srcAppCaches, srcBuild, srcRepoIgnored, srcGit,
	srcSimulators, srcDocker, srcBrew, srcNvm, srcLogs, srcDownloads, srcApps,
}

func pathItem(cat Category, prio int, title, note, p string, risk Risk, min int64) *Item {
	return &Item{Cat: cat, Prio: prio, Title: title, Sub: tilde(p), Note: note, Paths: []string{p},
		Measure: true, Risk: risk, Action: ActTrash, MinShow: min}
}

type cand struct {
	p, title, note string
	risk           Risk
}

func emitCands(s *Scanner, cat Category, cs []cand, min int64) {
	for _, c := range cs {
		if isDir(c.p) {
			s.emit(pathItem(cat, 5, c.title, c.note, c.p, c.risk, min))
		}
	}
}

func srcPackages(s *Scanner) {
	emitCands(s, CatPackages, s.caches, MB)
	for _, r := range s.repos {
		rc := readYarnrc(r + "/.yarnrc.yml")
		cf := rc["cacheFolder"]
		if cf == "" || filepath.IsAbs(cf) || strings.HasPrefix(cf, "~") {
			continue
		}
		rel := filepath.Clean(cf)
		top := strings.Split(rel, "/")[0]
		p := filepath.Join(r, top)
		if !isDir(p) || top == ".." || top == "." {
			continue
		}
		title := filepath.Base(r) + " Yarn cache"
		note := "The next yarn install re-downloads it."
		if top != rel {
			title = filepath.Base(r) + " " + top + " (Yarn cache and more)"
			note = "Holds the Yarn cache plus other tool caches. The next yarn install re-downloads, which is slow."
		}
		s.emit(pathItem(CatPackages, 5, title, note+" Location from cacheFolder: "+cf+" in .yarnrc.yml.", p, Caution, MB))
	}
}

func srcAppCaches(s *Scanner) {
	for _, root := range []string{home + "/Library/Caches", home + "/.cache"} {
		ents, _ := os.ReadDir(root)
		risk, note := Safe, "App cache. The app rebuilds it. Quit the app first."
		if strings.HasSuffix(root, ".cache") {
			risk, note = Caution, "Tool cache (XDG). Usually regenerated, but some tools keep models or downloads here."
		}
		for _, e := range ents {
			if !e.IsDir() || strings.HasPrefix(e.Name(), "com.apple.") {
				continue
			}
			p := filepath.Join(root, e.Name())
			if s.holdsKnown(p) {
				continue
			}
			s.emit(pathItem(CatCaches, 0, e.Name(), note, p, risk, 100*MB))
		}
	}
}

func srcBuild(s *Scanner) {
	h := home
	user := os.Getenv("USER")
	bz := "/private/var/tmp/_bazel_" + user
	ents, _ := os.ReadDir(bz)
	for _, e := range ents {
		p := filepath.Join(bz, e.Name())
		if !e.IsDir() {
			continue
		}
		switch e.Name() {
		case "cache":
			s.emit(pathItem(CatBuild, 5, "Bazel repository cache", "Downloaded external repos. Re-fetched on the next build.", p, Safe, MB))
		case "install":
			s.emit(pathItem(CatBuild, 5, "Bazel install bases", "Unpacked Bazel binaries. Re-extracted on next run.", p, Safe, MB))
		default:
			ws := "?"
			if xs, _ := os.ReadDir(p + "/execroot"); len(xs) > 0 {
				ws = xs[0].Name()
			}
			s.emit(pathItem(CatBuild, 5, "Bazel output base ("+ws+")", "Run bazel shutdown in that workspace first. The next build starts cold.", p, Caution, MB))
		}
	}
	emitCands(s, CatBuild, []cand{
		{h + "/Library/Caches/bazelisk", "Bazelisk downloads", "Bazel binaries. Re-downloaded by bazelisk.", Safe},
		{h + "/Library/Developer/Xcode/DerivedData", "Xcode DerivedData", "Build products and indexes. Rebuilt by Xcode.", Safe},
		{h + "/Library/Developer/Xcode/iOS DeviceSupport", "iOS DeviceSupport", "Debug symbols copied from devices. Re-copied when you plug a device in.", Safe},
		{h + "/Library/Developer/Xcode/watchOS DeviceSupport", "watchOS DeviceSupport", "Re-copied when you pair a device.", Safe},
		{h + "/Library/Developer/Xcode/Archives", "Xcode archives", "Signed app archives. Not regenerable.", Danger},
		{h + "/Library/Developer/CoreSimulator/Caches", "Simulator caches", "Dyld and runtime caches. Rebuilt on boot.", Safe},
	}, MB)
}

func repoActivity(repo string) time.Time {
	if fi, err := os.Stat(repo + "/.git/index"); err == nil {
		return fi.ModTime()
	}
	return time.Time{}
}

func srcRepoIgnored(s *Scanner) {
	var wg sync.WaitGroup
	for _, repo := range s.repos {
		wg.Add(1)
		go func(repo string) {
			defer wg.Done()
			out, err := run(2*time.Minute, repo, "git", "ls-files", "-o", "-i", "--exclude-standard", "--directory", "-z")
			if err != nil {
				return
			}
			name := filepath.Base(repo)
			act := repoActivity(repo)
			pm := packageManager(repo)
			for _, e := range strings.Split(out, "\x00") {
				if !strings.HasSuffix(e, "/") {
					continue
				}
				rel := strings.TrimSuffix(e, "/")
				if strings.Contains(rel, "worktrees") {
					continue
				}
				p := filepath.Join(repo, rel)
				if !isDir(p) || exists(p+"/.git") {
					continue
				}
				risk, note := Caution, "Gitignored, untracked directory. Check it isn't local data you want."
				regen := ""
				switch filepath.Base(rel) {
				case "node_modules":
					note = "Restore with " + pm + " install."
					regen = RegenRebuild + "install:" + pm + ":" + name
				case ".venv", "venv", "env":
					note = "Recreate the virtualenv to restore."
					regen = RegenRebuild + "install:python:" + name
				case ".tsbuild":
					risk, note = Safe, "tsgo incremental build info. The next typecheck runs cold."
					regen = RegenRebuild + "tsgo:" + name
				case ".next", ".turbo", "dist", "build", "out", "target", ".gradle", "DerivedData", "coverage", ".cache", ".parcel-cache", ".vite", "__pycache__", ".pytest_cache", ".mypy_cache", ".ruff_cache":
					risk, note = Safe, "Build output or tool cache. Regenerated by the next build."
					regen = RegenRebuild + "build:" + name
				}
				sub := name
				if !act.IsZero() {
					sub += " · git active " + ago(act)
				}
				it := pathItem(CatBuild, 1, rel, note, p, risk, 50*MB)
				it.Sub = sub
				it.Regen = regen
				it.Active = act
				s.emit(it)
			}
		}(repo)
	}
	wg.Wait()
}

func defaultBranch(repo string) (local, ref string) {
	if out, err := run(5*time.Second, repo, "git", "symbolic-ref", "--short", "refs/remotes/origin/HEAD"); err == nil && out != "" {
		return strings.TrimPrefix(out, "origin/"), out
	}
	for _, b := range []string{"master", "main"} {
		if _, err := run(5*time.Second, repo, "git", "rev-parse", "--verify", "-q", "refs/remotes/origin/"+b); err == nil {
			return b, "origin/" + b
		}
		if _, err := run(5*time.Second, repo, "git", "rev-parse", "--verify", "-q", "refs/heads/"+b); err == nil {
			return b, b
		}
	}
	return "master", "master"
}

func srcGit(s *Scanner) {
	var wg sync.WaitGroup
	for _, repo := range s.repos {
		wg.Add(1)
		go func(r string) { defer wg.Done(); gitRepo(s, r) }(repo)
	}
	wg.Wait()
}

type branchInfo struct {
	gone, merged bool
}

func gitRepo(s *Scanner, repo string) {
	name := filepath.Base(repo)
	gitArgs := func(a ...string) []string { return append([]string{"git", "-C", repo}, a...) }

	if out, err := run(30*time.Second, repo, "git", "count-objects", "-v"); err == nil {
		kv := map[string]int64{}
		for _, l := range strings.Split(out, "\n") {
			k, v, ok := strings.Cut(l, ": ")
			if ok {
				n, _ := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
				kv[k] = n
			}
		}
		// Only garbage is sure to go: reachable loose objects are repacked, not dropped.
		est := kv["size-garbage"] * 1024
		if (kv["size"]+kv["size-garbage"])*1024 > 20*MB || kv["packs"] > 10 {
			s.emit(&Item{Cat: CatGit, Title: "git gc", Sub: name, Action: ActCommand, Risk: Safe, MinShow: MB,
				Note: fmt.Sprintf("%s in loose objects, %s garbage, %d packs. Packs loose objects (saves part of their size) and drops unreachable ones older than 2 weeks.",
					human(kv["size"]*1024), human(kv["size-garbage"]*1024), kv["packs"]),
				Cmds: [][]string{gitArgs("gc")}, Estimate: est})
		}
		if pack := kv["size-pack"] * 1024; pack > 5*GB {
			s.emit(&Item{Cat: CatGit, Title: ".git history", Sub: name, Action: ActNone, Risk: Danger, MinShow: -1, Estimate: pack,
				Note: "Full-history clone. gc won't shrink it. A blobless re-clone (git clone --filter=blob:none) would."})
		}
	}

	def, defRef := defaultBranch(repo)
	merged := map[string]bool{}
	if out, err := run(30*time.Second, repo, "git", "branch", "--format=%(refname:short)", "--merged", defRef); err == nil {
		for _, b := range strings.Split(out, "\n") {
			merged[strings.TrimSpace(b)] = true
		}
	}
	cur, _ := run(5*time.Second, repo, "git", "symbolic-ref", "--short", "-q", "HEAD")
	info := map[string]branchInfo{}
	out, _ := run(30*time.Second, repo, "git", "for-each-ref", "refs/heads",
		"--format=%(refname:short)%09%(upstream:track)%09%(objectname)%09%(committerdate:unix)%09%(worktreepath)")
	type br struct {
		name, sha, wt string
		ts            int64
		bi            branchInfo
	}
	var brs []br
	for _, l := range strings.Split(out, "\n") {
		f := strings.Split(l, "\t")
		if len(f) < 5 {
			continue
		}
		ts, _ := strconv.ParseInt(f[3], 10, 64)
		bi := branchInfo{gone: strings.Contains(f[1], "gone"), merged: merged[f[0]]}
		info[f[0]] = bi
		brs = append(brs, br{f[0], f[2], f[4], ts, bi})
	}

	wtOut, _ := run(30*time.Second, repo, "git", "worktree", "list", "--porcelain")
	prunable := 0
	for i, block := range strings.Split(wtOut, "\n\n") {
		if i == 0 || strings.TrimSpace(block) == "" {
			continue
		}
		var path, branch, head, locked string
		isPrunable := false
		for _, l := range strings.Split(block, "\n") {
			k, v, _ := strings.Cut(l, " ")
			switch k {
			case "worktree":
				path = v
			case "branch":
				branch = strings.TrimPrefix(v, "refs/heads/")
			case "HEAD":
				head = v
			case "locked":
				locked = v
				if locked == "" {
					locked = "locked"
				}
			case "prunable":
				isPrunable = true
			}
		}
		if isPrunable {
			prunable++
			continue
		}
		emitWorktree(s, repo, path, branch, head, locked, info[branch], def)
	}
	if prunable > 0 {
		s.emit(&Item{Cat: CatWorktrees, Title: fmt.Sprintf("Prune %d stale worktree entries", prunable), Sub: name,
			Note: "Metadata for worktrees whose directory is gone.", Action: ActCommand, Risk: Safe, MinShow: -1,
			Cmds: [][]string{gitArgs("worktree", "prune")}})
	}

	type group struct {
		names []string
		cmds  [][]string
		rest  []string
		last  int64
	}
	groups := map[Risk]*group{Safe: {}, Caution: {}}
	busy := 0
	for _, b := range brs {
		if b.name == def || b.name == cur || b.name == "master" || b.name == "main" || !(b.bi.gone || b.bi.merged) {
			continue
		}
		if b.wt != "" && b.wt != repo {
			busy++
			continue
		}
		g := groups[Caution]
		if b.bi.merged {
			g = groups[Safe]
		}
		// Per branch: a no-op that fails if the tip moved since the scan, a keep-ref so a
		// later git gc can't take the commits undo needs, then the delete.
		g.names = append(g.names, b.name)
		g.cmds = append(g.cmds,
			gitArgs("update-ref", "refs/heads/"+b.name, b.sha, b.sha),
			gitArgs("update-ref", keepRef(s.stamp, b.name), b.sha),
			gitArgs("branch", "-D", b.name))
		g.rest = append(g.rest, fmt.Sprintf("git -C %q branch %q %s", repo, b.name, b.sha))
		g.last = max(g.last, b.ts)
	}
	for risk, g := range groups {
		if len(g.names) == 0 {
			continue
		}
		title, why := fmt.Sprintf("%d merged branches", len(g.names)), "Merged into "+def+"."
		if risk == Caution {
			title, why = fmt.Sprintf("%d branches with a deleted remote", len(g.names)), "Their remote branch is gone (PR merged or closed); some may hold unpushed work."
		}
		note := why + " " + strings.Join(g.names[:min(3, len(g.names))], ", ")
		if len(g.names) > 3 {
			note += fmt.Sprintf(" and %d more.", len(g.names)-3)
		}
		if busy > 0 {
			note += fmt.Sprintf(" %d more are checked out in worktrees and left alone.", busy)
		}
		s.emit(&Item{Cat: CatBranches, Title: title, Sub: name, Note: note, Action: ActCommand, Risk: risk, MinShow: -1,
			Cmds: g.cmds, Regen: RegenRefs, Active: time.Unix(g.last, 0), Restore: strings.Join(g.rest, "\n")})
	}
	if out, err := run(10*time.Second, repo, "git", "for-each-ref", "--format=%(refname)", "refs/reclaim/"); err == nil && out != "" {
		var old [][]string
		for _, ref := range strings.Split(out, "\n") {
			if ts, err := strconv.ParseInt(strings.Split(strings.TrimPrefix(ref, "refs/reclaim/"), "/")[0], 10, 64); err == nil &&
				time.Since(time.Unix(ts, 0)) > 30*24*time.Hour {
				old = append(old, gitArgs("update-ref", "-d", ref))
			}
		}
		if len(old) > 0 {
			s.emit(&Item{Cat: CatGit, Title: fmt.Sprintf("%d undo keep-refs older than 30 days", len(old)), Sub: name, Action: ActCommand,
				Risk: Caution, MinShow: -1, Regen: RegenAuto, Cmds: old,
				Note: "reclaim keeps deleted branches' commits under refs/reclaim/ so undo survives git gc. Dropping old ones ends undo for those runs."})
		}
	}
}

// keepRef names the ref that holds a deleted branch's or worktree's commits for undo.
func keepRef(stamp int64, name string) string {
	return fmt.Sprintf("refs/reclaim/%d/%s", stamp, strings.ReplaceAll(name, "..", "_"))
}

func emitWorktree(s *Scanner, repo, path, branch, head, locked string, bi branchInfo, def string) {
	if !isDir(path) {
		return
	}
	// dirty < 0: status failed or timed out, so uncommitted work can't be ruled out.
	dirty := 0
	if out, err := run(60*time.Second, path, "git", "status", "--porcelain"); err != nil {
		dirty = -1
	} else if out != "" {
		dirty = len(strings.Split(out, "\n"))
	}
	var parts []string
	title := branch
	if title == "" {
		title = "(detached " + head[:min(8, len(head))] + ")"
	}
	if dirty < 0 {
		parts = append(parts, "git status failed: may hold uncommitted work")
	} else if dirty > 0 {
		parts = append(parts, fmt.Sprintf("%d uncommitted changes", dirty))
	} else {
		parts = append(parts, "clean")
	}
	var lastCommit time.Time
	if ts, err := run(10*time.Second, path, "git", "log", "-1", "--format=%ct"); err == nil {
		if n, err := strconv.ParseInt(ts, 10, 64); err == nil {
			lastCommit = time.Unix(n, 0)
			parts = append(parts, "last commit "+ago(lastCommit))
		}
	}
	risk := Caution
	switch {
	case bi.merged:
		parts = append(parts, "merged into "+def)
		risk = Safe
	case bi.gone:
		parts = append(parts, "remote branch gone")
		risk = Safe
	}
	if dirty != 0 || locked != "" {
		risk = Danger
	}
	if locked != "" {
		parts = append(parts, "locked: "+locked)
	}
	it := &Item{Cat: CatWorktrees, Title: title, Sub: tilde(path), Risk: risk, MinShow: -1, Dir: repo,
		Regen: RegenRebuild + "worktree:" + filepath.Base(repo), Active: lastCommit}
	if dirty != 0 {
		it.Regen = RegenNone
	}
	it.Action = ActTrash
	it.Paths = []string{path}
	it.Measure = true
	if admin := worktreeAdminDir(path); admin != "" {
		it.Paths = append(it.Paths, admin)
	} else {
		it.Cmds = [][]string{{"git", "-C", repo, "worktree", "prune"}}
	}
	if head != "" {
		it.Cmds = append(it.Cmds, []string{"git", "-C", repo, "update-ref", keepRef(s.stamp, "worktree/"+filepath.Base(path)), head})
	}
	it.Note = strings.Join(parts, " · ") + "."
	s.emit(it)
}

func srcSimulators(s *Scanner) {
	if _, err := exec.LookPath("xcrun"); err != nil {
		return
	}
	if out, err := run(30*time.Second, "", "xcrun", "simctl", "list", "-j", "devices", "unavailable"); err == nil {
		var d struct {
			Devices map[string][]struct {
				Name, DataPath string
				IsAvailable    bool
			}
		}
		if json.Unmarshal([]byte(out), &d) == nil {
			var paths []string
			for _, devs := range d.Devices {
				for _, dv := range devs {
					if !dv.IsAvailable && dv.DataPath != "" {
						paths = append(paths, filepath.Dir(dv.DataPath))
					}
				}
			}
			if len(paths) > 0 {
				sort.Strings(paths)
				s.emit(&Item{Cat: CatDevTools, Title: fmt.Sprintf("%d unavailable simulators", len(paths)), Sub: "CoreSimulator",
					Note: "Devices whose runtime is gone.", Paths: paths, Measure: true, Action: ActCommand, Risk: Safe, MinShow: -1,
					Cmds: [][]string{{"xcrun", "simctl", "delete", "unavailable"}}})
			}
		}
	}
	out, err := run(30*time.Second, "", "xcrun", "simctl", "runtime", "list", "-j")
	if err != nil {
		return
	}
	var rts map[string]struct {
		Identifier, Version, Build, PlatformIdentifier string
		Deletable                                      bool
		SizeBytes                                      int64
	}
	if json.Unmarshal([]byte(out), &rts) != nil {
		return
	}
	newest := map[string]string{}
	for _, r := range rts {
		if verLess(newest[r.PlatformIdentifier], r.Version) {
			newest[r.PlatformIdentifier] = r.Version
		}
	}
	plat := map[string]string{"iphonesimulator": "iOS", "appletvsimulator": "tvOS", "watchsimulator": "watchOS", "xrsimulator": "visionOS"}
	for _, r := range rts {
		if !r.Deletable || r.Version == newest[r.PlatformIdentifier] {
			continue
		}
		p := plat[strings.TrimPrefix(r.PlatformIdentifier, "com.apple.platform.")]
		if p == "" {
			p = r.PlatformIdentifier
		}
		s.emit(&Item{Cat: CatDevTools, Title: p + " " + r.Version + " simulator runtime", Sub: "build " + r.Build,
			Note:   fmt.Sprintf("Older runtime; %s %s is kept. Devices on this runtime go with it.", p, newest[r.PlatformIdentifier]),
			Action: ActCommand, Risk: Caution, MinShow: -1, Estimate: r.SizeBytes,
			Cmds: [][]string{{"xcrun", "simctl", "runtime", "delete", r.Identifier}}})
	}
}

func verLess(a, b string) bool {
	if a == "" {
		return true
	}
	as, bs := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < max(len(as), len(bs)); i++ {
		var x, y int
		if i < len(as) {
			x, _ = strconv.Atoi(as[i])
		}
		if i < len(bs) {
			y, _ = strconv.Atoi(bs[i])
		}
		if x != y {
			return x < y
		}
	}
	return false
}

func srcDocker(s *Scanner) {
	if _, err := exec.LookPath("docker"); err != nil {
		return
	}
	if _, err := run(5*time.Second, "", "docker", "info", "--format", "{{.ServerVersion}}"); err != nil {
		return
	}
	out, err := run(60*time.Second, "", "docker", "system", "df", "--format", "{{.Type}}\t{{.Reclaimable}}")
	if err != nil {
		return
	}
	var est int64
	// prune -f keeps volumes, tagged images and build cache still in use, so only stopped
	// containers are sure to go.
	for _, l := range strings.Split(out, "\n") {
		typ, rec, _ := strings.Cut(l, "\t")
		if typ == "Containers" {
			est += parseSize(strings.Fields(rec + " ")[0])
		}
	}
	s.emit(&Item{Cat: CatDevTools, Title: "Docker unused data", Sub: "docker system prune",
		Note:   "Stopped containers, dangling images, unused networks and build cache. Volumes and tagged images are kept; the estimate counts containers only. Docker deletes these itself (permanent).",
		Action: ActCommand, Risk: Caution, MinShow: -1, Estimate: est,
		Cmds: [][]string{{"docker", "system", "prune", "-f"}}})
}

var brewFree = regexp.MustCompile(`free approximately ([\d.]+\s*[KMGT]?i?B)`)

func srcBrew(s *Scanner) {
	brew, err := exec.LookPath("brew")
	if err != nil {
		return
	}
	out, err := run(2*time.Minute, "", brew, "cleanup", "-n", "--prune=all")
	if err != nil {
		return
	}
	m := brewFree.FindStringSubmatch(out)
	if m == nil {
		return
	}
	s.emit(&Item{Cat: CatDevTools, Title: "Homebrew old versions", Sub: "brew cleanup --prune=all",
		Note:   "Outdated formula and cask versions plus stale downloads. Homebrew deletes these itself (permanent).",
		Action: ActCommand, Risk: Safe, MinShow: -1, Estimate: parseSize(m[1]),
		Cmds: [][]string{{brew, "cleanup", "--prune=all"}}})
}

func srcNvm(s *Scanner) {
	dir := home + "/.nvm/versions/node"
	ents, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	var keep []string
	if v, err := run(5*time.Second, "", "node", "--version"); err == nil {
		keep = append(keep, v)
	}
	if b, err := os.ReadFile(home + "/.nvm/alias/default"); err == nil {
		keep = append(keep, strings.TrimSpace(string(b)))
	}
	for _, r := range s.repos {
		if b, err := os.ReadFile(r + "/.nvmrc"); err == nil {
			keep = append(keep, strings.TrimSpace(string(b)))
		}
	}
	kept := func(v string) bool {
		for _, k := range keep {
			k = "v" + strings.TrimPrefix(k, "v")
			if v == k || strings.HasPrefix(v, k+".") {
				return true
			}
		}
		return false
	}
	for _, e := range ents {
		if !e.IsDir() || kept(e.Name()) {
			continue
		}
		s.emit(pathItem(CatDevTools, 5, "Node "+e.Name(), "Not used by any repo's .nvmrc, the nvm default, or your current shell. Reinstall with nvm install.",
			filepath.Join(dir, e.Name()), Caution, -1))
	}
}

func srcLogs(s *Scanner) {
	root := home + "/Library/Logs"
	ents, _ := os.ReadDir(root)
	for _, e := range ents {
		if e.IsDir() {
			s.emit(pathItem(CatLogs, 0, e.Name(), "Logs. Apps write new ones as needed.", filepath.Join(root, e.Name()), Safe, 20*MB))
		}
	}
	it := pathItem(CatLogs, 5, "Trash", "Already trashed. Space comes back when the Trash is emptied (Finder can auto-empty after 30 days).", home+"/.Trash", Safe, -1)
	it.Action = ActNone
	s.emit(it)
}

func srcDownloads(s *Scanner) {
	root := home + "/Downloads"
	ents, _ := os.ReadDir(root)
	for _, e := range ents {
		p := filepath.Join(root, e.Name())
		fi, err := os.Lstat(p)
		if err != nil || fi.Mode()&os.ModeSymlink != 0 {
			continue
		}
		risk, note := Danger, "Your file. Make sure you don't need it."
		if base, ok := strings.CutSuffix(e.Name(), ".zip"); ok && isDir(filepath.Join(root, base)) {
			risk, note = Caution, "The extracted folder \""+base+"\" is right next to it."
		}
		it := pathItem(CatBig, 2, e.Name(), note, p, risk, 500*MB)
		it.Sub = "Downloads · modified " + ago(fi.ModTime())
		s.emit(it)
	}
}

var yearSuffix = regexp.MustCompile(`^(.*?)\s*(20\d\d)$`)

func srcApps(s *Scanner) {
	ents, _ := os.ReadDir("/Applications")
	newest := map[string]int{}
	for _, e := range ents {
		if m := yearSuffix.FindStringSubmatch(strings.TrimSuffix(e.Name(), ".app")); m != nil {
			y, _ := strconv.Atoi(m[2])
			newest[m[1]] = max(newest[m[1]], y)
		}
	}
	for _, e := range ents {
		name := strings.TrimSuffix(e.Name(), ".app")
		risk, note := Danger, "Moves the app to the Trash. Reinstall to get it back."
		if m := yearSuffix.FindStringSubmatch(name); m != nil {
			if y, _ := strconv.Atoi(m[2]); y < newest[m[1]] {
				risk, note = Caution, fmt.Sprintf("%s %d is also installed. Moves this older one to the Trash.", m[1], newest[m[1]])
			}
		}
		it := pathItem(CatBig, 2, name, note, filepath.Join("/Applications", e.Name()), risk, 2*GB)
		it.Sub = "/Applications"
		s.emit(it)
	}
}

func (s *Scanner) prepare() {
	go s.led.ensureNet()
	var wg sync.WaitGroup
	wg.Add(3)
	go func() { defer wg.Done(); s.w.full = volumeHasSnapshots("/System/Volumes/Data") }()
	go func() { defer wg.Done(); s.caches = resolveCaches(s.repos) }()
	go func() { defer wg.Done(); s.agents = readAgents() }()
	wg.Wait()
	s.known = map[string]bool{}
	for _, c := range s.caches {
		s.known[filepath.Clean(c.p)] = true
	}
}

// holdsKnown reports whether p is a strict ancestor of a cache a tool told us about,
// so the specific cache shows instead of its generic parent.
func (s *Scanner) holdsKnown(p string) bool {
	for k := range s.known {
		if strings.HasPrefix(k, p+"/") {
			return true
		}
	}
	return false
}

var yarnrcLine = regexp.MustCompile(`^\s*(globalFolder|cacheFolder|enableGlobalCache|nmMode)\s*:\s*["']?([^"'#]*?)["']?\s*(?:#.*)?$`)

func readYarnrc(p string) map[string]string {
	m := map[string]string{}
	b, err := os.ReadFile(p)
	if err != nil {
		return m
	}
	for _, l := range strings.Split(string(b), "\n") {
		if g := yarnrcLine.FindStringSubmatch(l); g != nil {
			m[g[1]] = strings.TrimSpace(g[2])
		}
	}
	return m
}

func expandHome(p, workspace string) string {
	p = strings.ReplaceAll(p, "%workspace%", workspace)
	switch {
	case p == "~":
		return home
	case strings.HasPrefix(p, "~/"):
		return filepath.Join(home, p[2:])
	case strings.HasPrefix(p, "$HOME/"):
		return filepath.Join(home, p[6:])
	}
	return p
}

var bazelFlag = regexp.MustCompile(`--(disk_cache|repository_cache)=(\S+)`)

// resolveCaches asks each tool where its cache lives (run from $HOME so project
// config doesn't redirect it) and falls back to the documented default.
func resolveCaches(repos []string) []cand {
	h := home
	var mu sync.Mutex
	var out []cand
	add := func(via string, cs ...cand) {
		mu.Lock()
		defer mu.Unlock()
		for _, c := range cs {
			if via != "" {
				c.note += " Location from " + via + "."
			}
			out = append(out, c)
		}
	}
	ask := func(args ...string) string {
		if _, err := exec.LookPath(args[0]); err != nil {
			return ""
		}
		o, err := run(15*time.Second, h, args[0], args[1:]...)
		if err != nil {
			return ""
		}
		ls := strings.Split(strings.TrimSpace(o), "\n")
		if p := strings.TrimSpace(ls[len(ls)-1]); filepath.IsAbs(p) {
			return p
		}
		return ""
	}
	pick := func(def string, args ...string) (string, string) {
		if p := ask(args...); p != "" {
			return p, "`" + strings.Join(args, " ") + "`"
		}
		return def, ""
	}
	env := func(name, def string) (string, string) {
		if v := os.Getenv(name); v != "" {
			return v, "$" + name
		}
		return def, ""
	}
	jobs := []func(){
		func() {
			p, via := pick(h+"/.npm", "npm", "config", "get", "cache")
			add(via, cand{p + "/_cacache", "npm cache", "Re-downloaded on demand.", Safe},
				cand{p + "/_npx", "npx cache", "Packages fetched by npx. Re-fetched on the next npx run.", Safe})
		},
		func() {
			p, via := pick(h+"/Library/pnpm/store", "pnpm", "store", "path")
			if b := filepath.Base(p); len(b) > 1 && b[0] == 'v' && b[1] >= '0' && b[1] <= '9' {
				p = filepath.Dir(p)
			}
			add(via, cand{p, "pnpm store", "Project node_modules hardlink into it. The next pnpm install refills it.", Caution})
		},
		func() {
			p, via := pick(h+"/.bun/install/cache", "bun", "pm", "cache")
			add(via, cand{p, "Bun install cache", "Re-downloaded on demand.", Safe})
		},
		func() {
			p, via := pick(h+"/.cache/uv", "uv", "cache", "dir")
			add(via, cand{p, "uv cache", "Re-downloaded by uv.", Safe})
		},
		func() {
			p, via := pick("", "pip3", "cache", "dir")
			if p == "" {
				p, via = pick(h+"/Library/Caches/pip", "pip", "cache", "dir")
			}
			add(via, cand{p, "pip cache", "Re-downloaded by pip.", Safe})
		},
		func() {
			p, via := pick(h+"/Library/Caches/Homebrew", "brew", "--cache")
			add(via, cand{p, "Homebrew download cache", "Bottles and source tarballs. Re-downloaded by brew.", Safe})
		},
		func() {
			o, err := run(10*time.Second, h, "go", "env", "GOMODCACHE", "GOCACHE")
			if l := strings.Split(o, "\n"); err == nil && len(l) == 2 {
				add("`go env`", cand{l[0], "Go module cache", "Re-downloaded by go build.", Safe},
					cand{l[1], "Go build cache", "Rebuilt by the next go build.", Safe})
			}
		},
		func() {
			var dirs []string
			via := ""
			if o, err := run(30*time.Second, h, "conda", "info", "--json"); err == nil {
				var ci struct {
					PkgsDirs []string `json:"pkgs_dirs"`
				}
				if json.Unmarshal([]byte(o), &ci) == nil {
					dirs, via = ci.PkgsDirs, "`conda info`"
				}
			}
			if len(dirs) == 0 {
				dirs = []string{"/opt/homebrew/Caskroom/miniconda/base/pkgs", h + "/miniconda3/pkgs", h + "/.conda/pkgs"}
			}
			for _, d := range dirs {
				add(via, cand{d, "Conda package cache", "Envs may hardlink into it. Conda re-downloads what it needs.", Caution})
			}
		},
		func() {
			rc := readYarnrc(h + "/.yarnrc.yml")
			g, via := env("YARN_GLOBAL_FOLDER", h+"/.yarn/berry")
			if v := rc["globalFolder"]; v != "" && via == "" {
				g, via = expandHome(v, h), "globalFolder in ~/.yarnrc.yml"
			}
			store := "Yarn's hardlink store. node_modules files hardlink into it, so it frees little while they exist. The next yarn install refills it."
			if rc["nmMode"] != "" {
				store = "Yarn's store for nmMode: " + rc["nmMode"] + " (~/.yarnrc.yml). node_modules files hardlink into it, so it frees little while they exist. The next yarn install refills it."
			}
			add(via, cand{g + "/store", "Yarn global store", store, Caution},
				cand{g + "/cache", "Yarn global cache", "Downloaded package zips. Re-downloaded on demand.", Safe},
				cand{g + "/metadata", "Yarn metadata cache", "Registry metadata. Re-fetched on demand.", Safe})
			add("", cand{h + "/Library/Caches/Yarn", "Yarn classic cache", "Yarn v1 cache. Re-downloaded on demand.", Safe})
		},
		func() {
			g, via := env("GRADLE_USER_HOME", h+"/.gradle")
			add(via, cand{g + "/caches", "Gradle caches", "Dependencies and build cache. The next build re-downloads.", Safe},
				cand{g + "/wrapper/dists", "Gradle wrapper distributions", "Re-downloaded by ./gradlew.", Safe})
		},
		func() {
			p, via := env("PLAYWRIGHT_BROWSERS_PATH", h+"/Library/Caches/ms-playwright")
			add(via, cand{p, "Playwright browsers", "Restore with playwright install.", Caution})
			p, via = env("PUPPETEER_CACHE_DIR", h+"/.cache/puppeteer")
			add(via, cand{p, "Puppeteer browsers", "Re-downloaded by puppeteer.", Caution})
			add("", cand{h + "/Library/Caches/CocoaPods", "CocoaPods cache", "Re-downloaded by pod install.", Safe})
		},
		func() {
			seen := map[string]bool{}
			for _, ws := range append([]string{h}, repos...) {
				rc := ws + "/.bazelrc"
				b, err := os.ReadFile(rc)
				if err != nil {
					continue
				}
				for _, l := range strings.Split(string(b), "\n") {
					if strings.HasPrefix(strings.TrimSpace(l), "#") {
						continue
					}
					for _, m := range bazelFlag.FindAllStringSubmatch(l, -1) {
						p := expandHome(m[2], ws)
						if seen[p] || !filepath.IsAbs(p) {
							continue
						}
						seen[p] = true
						title := "Bazel disk cache"
						if m[1] == "repository_cache" {
							title = "Bazel repository cache"
						}
						add(tilde(rc), cand{p, title, "Build outputs keyed by action. The next build re-downloads or rebuilds.", Safe})
					}
				}
			}
		},
	}
	var wg sync.WaitGroup
	for _, j := range jobs {
		wg.Add(1)
		go func(f func()) { defer wg.Done(); f() }(j)
	}
	wg.Wait()
	sort.Slice(out, func(i, j int) bool { return out[i].p < out[j].p })
	return out
}

type agent struct {
	label, sched string
	roots        []string
	gitRepos     []string
}

var (
	quotedPath   = regexp.MustCompile(`["']((?:\$\{?HOME\}?|~)?/[^"'\n$]*)["']`)
	unquotedPath = regexp.MustCompile(`(?:\$\{?HOME\}?|~)?/[A-Za-z0-9._@%+=:,/-]+`)
)

func pathTokens(text string) []string {
	var out []string
	for _, m := range quotedPath.FindAllStringSubmatch(text, -1) {
		out = append(out, m[1])
	}
	out = append(out, unquotedPath.FindAllString(text, -1)...)
	for i, p := range out {
		p = strings.Replace(p, "${HOME}", "$HOME", 1)
		out[i] = filepath.Clean(expandHome(p, ""))
	}
	return out
}

func readTextFile(p string) string {
	fi, err := os.Stat(p)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > 1<<20 {
		return ""
	}
	b, err := os.ReadFile(p)
	if err != nil || len(b) < 2 || string(b[:2]) != "#!" {
		return ""
	}
	return string(b)
}

// readAgents reads launchd jobs and the scripts they run (two levels deep) to learn
// which paths each job touches.
func readAgents() []agent {
	var out []agent
	var maint []string
	if o, err := run(5*time.Second, home, "git", "config", "--global", "--get-all", "maintenance.repo"); err == nil && o != "" {
		maint = strings.Split(o, "\n")
	}
	for _, dir := range []string{home + "/Library/LaunchAgents", "/Library/LaunchAgents", "/Library/LaunchDaemons"} {
		files, _ := filepath.Glob(dir + "/*.plist")
		for _, f := range files {
			m, err := plistJSON("cat", f)
			if err != nil {
				continue
			}
			ag := agent{sched: launchSched(m)}
			ag.label, _ = m["Label"].(string)
			var corpus []string
			if prog, ok := m["Program"].(string); ok {
				corpus = append(corpus, prog)
			}
			args, _ := m["ProgramArguments"].([]any)
			for _, a := range args {
				if s, ok := a.(string); ok {
					corpus = append(corpus, s)
				}
			}
			for _, k := range []string{"StandardOutPath", "StandardErrorPath", "WorkingDirectory"} {
				if s, ok := m[k].(string); ok {
					corpus = append(corpus, s)
				}
			}
			text := strings.Join(corpus, "\n")
			read := map[string]bool{}
			for depth := 0; depth < 2; depth++ {
				for _, p := range pathTokens(text) {
					if read[p] || len(read) > 12 {
						continue
					}
					read[p] = true
					text += "\n" + readTextFile(p)
				}
			}
			ag.roots = pathTokens(text)
			if strings.HasPrefix(ag.label, "org.git-scm.git.") {
				ag.gitRepos = maint
			}
			out = append(out, ag)
		}
	}
	return out
}

func launchSched(m map[string]any) string {
	cal := func(c map[string]any) string {
		hh, hok := c["Hour"].(float64)
		mm, _ := c["Minute"].(float64)
		if _, ok := c["Weekday"]; ok {
			return "weekly"
		}
		if hok {
			return fmt.Sprintf("daily %02d:%02d", int(hh), int(mm))
		}
		return "hourly"
	}
	switch v := m["StartCalendarInterval"].(type) {
	case map[string]any:
		return cal(v)
	case []any:
		if len(v) > 1 {
			return fmt.Sprintf("%d times a day", len(v))
		}
		if len(v) == 0 {
			break
		}
		if c, ok := v[0].(map[string]any); ok {
			return cal(c)
		}
	}
	if n, ok := m["StartInterval"].(float64); ok {
		return fmt.Sprintf("every %s", time.Duration(n)*time.Second)
	}
	if _, ok := m["WatchPaths"]; ok {
		return "on file change"
	}
	if ka, ok := m["KeepAlive"]; ok && ka != false {
		return "always running"
	}
	if ra, ok := m["RunAtLoad"].(bool); ok && ra {
		return "at login"
	}
	return "on demand"
}

func under(p, root string) bool { return p == root || strings.HasPrefix(p, root+"/") }

// writersFor names launchd jobs whose command line, scripts or log paths point inside the
// item, or that run git maintenance on its repo. Jobs that merely work somewhere above the
// item don't count: that flagged every file in a repo.
func (s *Scanner) writersFor(it *Item) []string {
	targets := append([]string(nil), it.Paths...)
	var repo string
	for _, c := range it.Cmds {
		for i := 0; i+1 < len(c); i++ {
			if c[i] == "-C" {
				repo = c[i+1]
			}
		}
	}
	if it.Cat == CatGit && repo != "" {
		targets = append(targets, repo+"/.git")
	}
	var out []string
	for _, ag := range s.agents {
		hit := false
		for _, t := range targets {
			if t == home || under(home, t) {
				continue
			}
			for _, r := range ag.roots {
				if under(r, t) {
					hit = true
				}
			}
			for _, g := range ag.gitRepos {
				if it.Cat == CatGit && t == g+"/.git" {
					hit = true
				}
			}
		}
		if hit {
			out = append(out, shortLabel(ag.label)+" ("+ag.sched+")")
		}
	}
	if len(out) > 2 {
		out = append(out[:2], fmt.Sprintf("+%d more", len(out)-2))
	}
	return out
}

func shortLabel(l string) string {
	for _, p := range []string{"com.", "org.", "io."} {
		l = strings.TrimPrefix(l, p)
	}
	if parts := strings.Split(l, "."); len(parts) > 2 {
		l = strings.Join(parts[len(parts)-2:], ".")
	}
	return l
}

func packageManager(repo string) string {
	for _, c := range []struct{ lock, pm string }{
		{"yarn.lock", "yarn"}, {"pnpm-lock.yaml", "pnpm"}, {"bun.lockb", "bun"}, {"bun.lock", "bun"}, {"package-lock.json", "npm"},
	} {
		if exists(filepath.Join(repo, c.lock)) {
			return c.pm
		}
	}
	return "npm"
}

// defaultRegen says what getting an item back costs when its source didn't say.
func defaultRegen(it *Item) string {
	t := strings.ToLower(it.Title)
	switch it.Cat {
	case CatPackages:
		if strings.Contains(t, "build cache") {
			return RegenRebuild + "go-build"
		}
		return RegenDownload
	case CatCaches, CatLogs, CatGit:
		return RegenAuto
	case CatBranches:
		return RegenRefs
	case CatBuild:
		switch {
		case strings.Contains(t, "bazelisk"):
			return RegenDownload
		case strings.Contains(t, "bazel"):
			return RegenRebuild + "bazel"
		case strings.Contains(t, "deriveddata"):
			return RegenRebuild + "xcode"
		case strings.Contains(t, "devicesupport"), strings.Contains(t, "simulator caches"), strings.Contains(t, "graveyard"):
			return RegenAuto
		case strings.Contains(t, "archives"):
			return RegenNone
		}
		return ""
	case CatDevTools:
		switch {
		case strings.Contains(t, "runtime"), strings.HasPrefix(t, "node "):
			return RegenDownload
		case strings.Contains(t, "docker"):
			return RegenRebuild + "docker"
		}
		return RegenAuto
	case CatBig:
		if strings.HasPrefix(it.Sub, "/Applications") {
			return RegenDownload
		}
		return RegenNone
	}
	return ""
}

// worktreeAdminDir is .git/worktrees/<name> for a linked worktree. Trashing it with the
// worktree, instead of git worktree prune deleting it, keeps the removal undoable.
func worktreeAdminDir(wt string) string {
	b, err := os.ReadFile(filepath.Join(wt, ".git"))
	if err != nil {
		return ""
	}
	d, ok := strings.CutPrefix(strings.TrimSpace(string(b)), "gitdir: ")
	if ok && !filepath.IsAbs(d) {
		d = filepath.Join(wt, d)
	}
	if !ok || !strings.Contains(d, "/worktrees/") || !isDir(d) {
		return ""
	}
	return d
}
