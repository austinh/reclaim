package main

// Screenshots for README.md, rendered from a made-up disk so no real files show up.
//
//	RECLAIM_DOCS=1 go test -run Docs ./...
//
// writes docs/screens/*.svg. Set RECLAIM_DOCS_ANSI to a directory of captured .ansi files
// (for the interactive CLI commands) to convert those too.

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/mattn/go-runewidth"
	"github.com/muesli/termenv"
)

type demoRow struct {
	cat          Category
	title, sub   string
	risk         Risk
	action       Action
	bytes, uniq  int64
	est          int64
	daysIdle     int
	regen, note  string
	restore      string
	cmd          string
	measure, sel bool
}

func demoModel() *model {
	home = "/Users/you"
	led := &ledger{NetBytesPerSec: 30e6, Costs: map[string]costEntry{
		"install:pnpm": {Seconds: 48}, "install:npm": {Seconds: 13}, "xcode": {Seconds: 210}, "go-build": {Seconds: 9},
		"bazel": {Seconds: 340}, "worktree": {Seconds: 6}, "build:webapp": {Seconds: 22},
	}}
	sc := &Scanner{w: newWalker(), led: led, srcTotal: 12}
	sc.w.files.Store(3_184_000)
	m := newModel(sc)
	m.free0, m.total, m.w, m.h = uint64(186*GB), uint64(994*GB), 132, 46
	trash, run := ActTrash, ActCommand
	rows := []demoRow{
		{cat: CatWorktrees, title: "feature/old-onboarding", sub: "~/code/webapp-old-onboarding", risk: Safe, action: trash, bytes: 2100 * MB, uniq: 2100 * MB, daysIdle: 45, regen: RegenRebuild + "worktree:webapp", note: "clean · last commit 45d ago · merged into main.", measure: true},
		{cat: CatWorktrees, title: "fix/login-crash", sub: "~/code/webapp-login-crash", risk: Danger, action: trash, bytes: 1200 * MB, uniq: 1200 * MB, daysIdle: 2, regen: RegenNone, note: "3 uncommitted changes · last commit 2d ago.", measure: true},
		{cat: CatGit, title: "git gc", sub: "webapp", risk: Safe, action: run, est: 420 * MB, regen: RegenAuto, note: "420 MB of unreachable objects older than 2 weeks.", cmd: "git"},
		{cat: CatPackages, title: "Yarn global store", sub: "~/.yarn/berry/store", risk: Caution, action: trash, bytes: 9800 * MB, uniq: 3700 * MB, regen: RegenDownload, note: "Yarn's store for nmMode: hardlinks-global. node_modules files hardlink into it.", measure: true},
		{cat: CatPackages, title: "Yarn global cache", sub: "~/.yarn/berry/cache", risk: Safe, action: trash, bytes: 3400 * MB, uniq: 3400 * MB, daysIdle: 95, regen: RegenDownload, note: "Downloaded package zips. Re-downloaded on demand. Location from `yarn config`.", measure: true, sel: true},
		{cat: CatPackages, title: "pnpm store", sub: "~/Library/pnpm/store", risk: Caution, action: trash, bytes: 2900 * MB, uniq: 1400 * MB, daysIdle: 33, regen: RegenDownload, note: "Project node_modules hardlink into it. Location from `pnpm store path`.", measure: true},
		{cat: CatPackages, title: "Gradle caches", sub: "~/.gradle/caches", risk: Safe, action: trash, bytes: 3100 * MB, uniq: 3100 * MB, daysIdle: 240, regen: RegenDownload, note: "Dependencies and build cache. The next build re-downloads.", measure: true, sel: true},
		{cat: CatPackages, title: "npm cache", sub: "~/.npm/_cacache", risk: Safe, action: trash, bytes: 2200 * MB, uniq: 2200 * MB, daysIdle: 12, regen: RegenDownload, note: "Re-downloaded on demand. Location from `npm config get cache`.", measure: true},
		{cat: CatPackages, title: "Bun install cache", sub: "~/.bun/install/cache", risk: Safe, action: trash, bytes: 1400 * MB, uniq: 1400 * MB, daysIdle: 61, regen: RegenDownload, note: "Re-downloaded on demand. Location from `bun pm cache`.", measure: true, sel: true},
		{cat: CatPackages, title: "Homebrew download cache", sub: "~/Library/Caches/Homebrew", risk: Safe, action: trash, bytes: 1100 * MB, uniq: 1100 * MB, regen: RegenDownload, note: "Bottles and source tarballs. Location from `brew --cache`.", measure: true},
		{cat: CatBuild, title: "Xcode DerivedData", sub: "~/Library/Developer/Xcode/DerivedData", risk: Safe, action: trash, bytes: 7800 * MB, uniq: 7800 * MB, daysIdle: 21, regen: RegenRebuild + "xcode", note: "Build products and indexes. Rebuilt by Xcode.", measure: true},
		{cat: CatBuild, title: "node_modules", sub: "webapp · git active 3h ago", risk: Caution, action: trash, bytes: 6400 * MB, uniq: 300 * MB, regen: RegenRebuild + "install:pnpm:webapp", note: "Restore with pnpm install.", measure: true},
		{cat: CatBuild, title: "Bazel disk cache", sub: "~/.cache/bazel/disk_cache", risk: Safe, action: trash, bytes: 4200 * MB, uniq: 4200 * MB, daysIdle: 18, regen: RegenRebuild + "bazel", note: "Build outputs keyed by action. Location from ~/code/api/.bazelrc.", measure: true},
		{cat: CatBuild, title: ".venv", sub: "ml-notebooks · git active 4mo ago", risk: Caution, action: trash, bytes: 2600 * MB, uniq: 2600 * MB, daysIdle: 125, regen: RegenRebuild + "install:python:ml-notebooks", note: "Recreate the virtualenv to restore.", measure: true},
		{cat: CatBuild, title: ".next", sub: "webapp · git active 3h ago", risk: Safe, action: trash, bytes: 1300 * MB, uniq: 1300 * MB, regen: RegenRebuild + "build:webapp", note: "Build output. Regenerated by the next build.", measure: true},
		{cat: CatCaches, title: "Google", sub: "~/Library/Caches/Google", risk: Safe, action: trash, bytes: 1900 * MB, uniq: 1900 * MB, regen: RegenAuto, note: "App cache. The app rebuilds it. Quit the app first.", measure: true},
		{cat: CatDevTools, title: "Docker unused data", sub: "docker system prune", risk: Caution, action: run, est: 12300 * MB, regen: RegenRebuild + "docker", note: "Stopped containers, dangling images, unused networks and build cache. Volumes are kept.", cmd: "docker"},
		{cat: CatDevTools, title: "iOS 17.5 simulator runtime", sub: "build 21F79", risk: Caution, action: run, est: 8400 * MB, regen: RegenDownload, note: "Older runtime; iOS 18.2 is kept.", cmd: "xcrun", restore: "# re-download with: xcodebuild -downloadPlatform iOS -buildVersion 21F79"},
		{cat: CatDevTools, title: "Node v18.20.4", sub: "~/.nvm/versions/node/v18.20.4", risk: Caution, action: trash, bytes: 210 * MB, uniq: 210 * MB, daysIdle: 300, regen: RegenDownload, note: "Not used by any repo's .nvmrc, the nvm default, or your shell.", measure: true},
		{cat: CatLogs, title: "DiagnosticReports", sub: "~/Library/Logs/DiagnosticReports", risk: Safe, action: trash, bytes: 410 * MB, uniq: 410 * MB, daysIdle: 3, regen: RegenAuto, note: "Crash reports. Apps write new ones as needed.", measure: true},
		{cat: CatBranches, title: "31 merged branches", sub: "webapp", risk: Safe, action: run, regen: RegenRefs, note: "Merged into main. feature/a, feature/b, fix/c and 28 more.", cmd: "git", restore: "git -C ~/code/webapp branch feature/a 1a2b3c4"},
		{cat: CatBranches, title: "12 branches with a deleted remote", sub: "webapp", risk: Caution, action: run, regen: RegenRefs, note: "Their remote branch is gone (PR merged or closed); some may hold unpushed work.", cmd: "git", restore: "git -C ~/code/webapp branch spike/x 9f8e7d6"},
		{cat: CatBig, title: "Game Library", sub: "/Applications", risk: Danger, action: trash, bytes: 96 * GB, uniq: 96 * GB, daysIdle: 80, regen: RegenDownload, note: "Moves the app to the Trash. Reinstall to get it back.", measure: true},
		{cat: CatBig, title: "conference-talk-4k.mov", sub: "Downloads · modified 7mo ago", risk: Danger, action: trash, bytes: 14 * GB, uniq: 14 * GB, daysIdle: 210, regen: RegenNone, note: "Your file. Make sure you don't need it.", measure: true},
		{cat: CatBig, title: "dataset-archive.zip", sub: "Downloads · modified 2mo ago", risk: Caution, action: trash, bytes: 6200 * MB, uniq: 6200 * MB, daysIdle: 64, regen: RegenNone, note: `The extracted folder "dataset-archive" is right next to it.`, measure: true},
	}
	for i, r := range rows {
		it := &Item{ID: i, Cat: r.cat, Title: r.title, Sub: r.sub, Risk: r.risk, Action: r.action, Note: r.note,
			Regen: r.regen, Restore: r.restore, Measure: r.measure, Estimate: r.est, MinShow: -1, Selected: r.sel}
		if r.measure {
			it.Paths = []string{strings.Replace(r.sub, "~", home, 1)}
		}
		if r.cmd != "" {
			it.Cmds = [][]string{{r.cmd}}
		}
		m.apply(itemMsg{it})
		if r.measure {
			newest := int64(0)
			if r.daysIdle > 0 {
				newest = time.Now().Add(-time.Duration(r.daysIdle) * 24 * time.Hour).Unix()
			} else {
				newest = time.Now().Add(-3 * time.Hour).Unix()
			}
			m.apply(sizedMsg{id: i, bytes: r.bytes, uniq: r.uniq, files: r.bytes / 30_000, newest: newest})
		}
	}
	m.apply(scanDoneMsg{buckets: []bucket{{items: []int{3, 11}, bytes: 6100 * MB}, {items: []int{5}, bytes: 1500 * MB}},
		pinned: map[int]int64{}, elapsed: 38 * time.Second})
	m.touched, m.cursorID = true, 3
	return m
}

func byTitle(m *model, title string) *Item {
	for _, it := range m.items {
		if it.Title == title {
			return it
		}
	}
	panic("no demo item " + title)
}

type screenShot struct{ name, title, ansi string }

func demoScreens() []screenShot {
	var out []screenShot
	add := func(name, title string, m *model) { out = append(out, screenShot{name, title, m.View()}) }

	m := demoModel()
	add("01-list", "reclaim", m)

	m = demoModel()
	m.scanDone = false
	for _, it := range m.items {
		if it.Measure && it.Size() > 3*GB {
			it.sized = false
			it.acc = &acc{}
			it.acc.bytes.Store(it.bytes / 3)
		}
	}
	m.sc.w.files.Store(812_000)
	add("02-scanning", "reclaim  ·  first seconds", m)

	m = demoModel()
	m.help = true
	add("03-help", "reclaim  ·  ?", m)

	m = demoModel()
	m.mapView = true
	for i, s := range m.slices() {
		if s.isCat && s.cat == CatPackages {
			m.mapSel = i
		}
	}
	m.mapSel, m.h = 2, 38
	add("04-map", "reclaim  ·  tab", m)

	m = demoModel()
	for _, t := range []string{"Game Library", "dataset-archive.zip", "Docker unused data", "31 merged branches", "Xcode DerivedData"} {
		byTitle(m, t).Selected = true
	}
	m.phase, m.h = phConfirm, 30
	add("05-review", "reclaim  ·  enter", m)

	m = demoModel()
	m.queue = m.selected()
	m.queue[0].ex, m.queue[0].exMsg = exOK, "moved to Trash"
	m.queue[1].ex = exRunning
	m.phase, m.runPos, m.h = phRun, 1, 24
	add("06-cleaning", "reclaim  ·  y", m)

	m = demoModel()
	m.queue = m.selected()
	for _, it := range m.queue {
		it.ex, it.exMsg = exOK, "moved to Trash"
	}
	m.phase, m.runPos, m.h = phDone, len(m.queue), 24
	m.trashed, m.free1 = m.freeOf(m.queue), m.free0
	m.log = &journal{path: home + "/.local/state/reclaim/runs/20261116-210412.json"}
	m.emptyAsk, m.emptyN = askOpen, len(m.queue)
	add("07-done", "reclaim  ·  done", m)

	m.emptyAsk = askEmptied
	m.emptyRes = &emptyResult{removed: len(m.queue), predicted: m.trashed, measured: m.trashed + 41*MB}
	m.free1 = m.free0 + uint64(m.trashed)
	add("08-emptied", "reclaim  ·  y", m)

	m = demoModel()
	m.w = 120
	lines, _ := m.list(m.rows(), -1, true)
	out = append(out, screenShot{"09-report", "$ reclaim report", m.header() + "\n\n" + strings.Join(lines, "\n") + "\n\n" + m.reportTotals()})

	out = append(out, screenShot{"10-account", "$ reclaim account", demoAccount()})
	out = append(out, screenShot{"11-help-text", "$ reclaim --help", sText.Render(strings.TrimRight(usage, "\n"))})
	return out
}

func demoAccount() string {
	c := containerInfo{ref: "disk3", ceiling: 994 * GB, free: 186 * GB, vols: []volInfo{
		{name: "Macintosh HD - Data", roles: []string{"Data"}, inUse: 760 * GB},
		{name: "VM", roles: []string{"VM"}, inUse: 20 * GB},
		{name: "Preboot", roles: []string{"Preboot"}, inUse: 9 * GB},
		{name: "Macintosh HD", roles: []string{"System"}, inUse: 14 * GB, snapshots: []string{"com.apple.os.update-4A7F…"}},
		{name: "Recovery", roles: []string{"Recovery"}, inUse: 3 * GB},
		{name: "Update", roles: []string{"Update"}, inUse: 1800 * MB},
	}}
	w := newWalker()
	w.files.Store(5_412_000)
	w.tr.add(inoKey{1, kindInode, 1}, 2, 6100*MB, 0)
	w.tr.add(inoKey{1, kindClone, 2}, 3, 3200*MB, 0)
	w.trapped.Store(900 * MB)
	w.denied.Store(612)
	w.unchecked.Store(28 * GB)
	for i := 0; i < 240; i++ {
		w.denies = append(w.denies, home+"/Library/Containers/com.example.app"+strconv.Itoa(i))
	}
	for i := 0; i < 110; i++ {
		w.denies = append(w.denies, "/System/Volumes/Data/private/var/db/x"+strconv.Itoa(i))
	}
	var items []*acctItem
	for _, r := range []struct {
		label string
		n     int64
	}{{"/Applications", 214 * GB}, {"~/code", 96 * GB}, {"~/Library", 88 * GB}, {"~/Downloads", 61 * GB}, {"/System", 52 * GB},
		{"/Library", 29 * GB}, {"~/.yarn", 13 * GB}, {"~/Movies", 9 * GB}, {"/private", 8 * GB}, {"~/.cache", 6 * GB}, {"~/Documents", 5 * GB}} {
		a := &acc{}
		a.bytes.Store(r.n)
		a.uniq.Store(r.n)
		items = append(items, &acctItem{label: r.label, a: a})
	}
	for i := 0; i < 140; i++ {
		a := &acc{}
		a.bytes.Store(31 * MB)
		a.uniq.Store(31 * MB)
		items = append(items, &acctItem{label: fmt.Sprintf("~/.small%d", i), a: a})
	}
	items[2].a.denied.Store(540)
	return accountText(c, 190*GB, items, w, 41*time.Second)
}

// TestDocsScreens writes the README screenshots.
func TestDocsScreens(t *testing.T) {
	if os.Getenv("RECLAIM_DOCS") == "" {
		t.Skip("set RECLAIM_DOCS=1 to regenerate docs/screens")
	}
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(termenv.Ascii) })
	t.Setenv("USER", "you")
	dir := filepath.Join("docs", "screens")
	must(t, os.MkdirAll(dir, 0o755))
	shots := demoScreens()
	if extra := os.Getenv("RECLAIM_DOCS_ANSI"); extra != "" {
		files, _ := filepath.Glob(filepath.Join(extra, "*.ansi"))
		for _, f := range files {
			b, err := os.ReadFile(f)
			must(t, err)
			name := strings.TrimSuffix(filepath.Base(f), ".ansi")
			title, body, _ := strings.Cut(string(b), "\n")
			shots = append(shots, screenShot{name, title, body})
		}
	}
	for _, s := range shots {
		must(t, os.WriteFile(filepath.Join(dir, s.name+".svg"), []byte(ansiToSVG(s.ansi, s.title)), 0o644))
		t.Logf("wrote %s.svg", s.name)
	}
}

type termCell struct {
	r           rune
	fg, bg      string
	bold, faint bool
}

const (
	termFG = "#E6EDF3"
	termBG = "#0F1117"
)

func parseANSI(s string) [][]termCell {
	var lines [][]termCell
	var cur []termCell
	fg, bg, bold, faint := "", "", false, false
	rs := []rune(s)
	for i := 0; i < len(rs); i++ {
		r := rs[i]
		switch {
		case r == '\n':
			lines = append(lines, cur)
			cur = nil
		case r == 0x1b && i+1 < len(rs) && rs[i+1] == '[':
			j := i + 2
			for j < len(rs) && !(rs[j] >= '@' && rs[j] <= '~') {
				j++
			}
			if j < len(rs) && rs[j] == 'm' {
				ps := strings.Split(string(rs[i+2:j]), ";")
				for k := 0; k < len(ps); k++ {
					n, _ := strconv.Atoi(ps[k])
					switch {
					case ps[k] == "" || n == 0:
						fg, bg, bold, faint = "", "", false, false
					case n == 1:
						bold = true
					case n == 2:
						faint = true
					case n == 22:
						bold, faint = false, false
					case n == 39:
						fg = ""
					case n == 49:
						bg = ""
					case (n == 38 || n == 48) && k+4 < len(ps) && ps[k+1] == "2":
						rr, _ := strconv.Atoi(ps[k+2])
						gg, _ := strconv.Atoi(ps[k+3])
						bb, _ := strconv.Atoi(ps[k+4])
						c := fmt.Sprintf("#%02X%02X%02X", rr, gg, bb)
						if n == 38 {
							fg = c
						} else {
							bg = c
						}
						k += 4
					}
				}
			}
			i = j
		case r == '\r' || r < 0x20:
		default:
			cur = append(cur, termCell{r, fg, bg, bold, faint})
			for w := runewidth.RuneWidth(r); w > 1; w-- {
				cur = append(cur, termCell{0, fg, bg, bold, faint})
			}
		}
	}
	lines = append(lines, cur)
	for len(lines) > 0 && strings.TrimSpace(cellText(lines[len(lines)-1])) == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

func cellText(cs []termCell) string {
	var b strings.Builder
	for _, c := range cs {
		if c.r != 0 {
			b.WriteRune(c.r)
		}
	}
	return b.String()
}

func xmlEsc(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;").Replace(s)
}

// ansiToSVG draws a terminal window. Every run of text is placed at its exact column, and
// runs with non-ASCII glyphs (braille, box drawing) are placed glyph by glyph, so a fallback
// font with different widths can't push the columns out of line.
func ansiToSVG(ansiText, title string) string {
	const cw, lh, fs, pad, bar = 8.4, 18.0, 14.0, 18.0, 34.0
	lines := parseANSI(ansiText)
	cols := 40
	for _, l := range lines {
		n := len(l)
		for n > 0 && (l[n-1].r == ' ' || l[n-1].r == 0) && l[n-1].bg == "" {
			n--
		}
		cols = max(cols, n)
	}
	W := float64(cols)*cw + 2*pad
	H := bar + float64(len(lines))*lh + 2*pad - 4
	var b strings.Builder
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" width="%.0f" height="%.0f" viewBox="0 0 %.0f %.0f">`, W, H, W, H)
	b.WriteString(`<style>text{font-family:"SF Mono",ui-monospace,Menlo,Monaco,"DejaVu Sans Mono",Consolas,monospace;font-size:14px;white-space:pre}</style>`)
	fmt.Fprintf(&b, `<rect width="%.0f" height="%.0f" rx="10" fill="%s"/>`, W, H, termBG)
	fmt.Fprintf(&b, `<path d="M10 0H%.0fa10 10 0 0 1 10 10V%.0fH0V10A10 10 0 0 1 10 0z" fill="#1A1D26"/>`, W-10, bar)
	for i, c := range []string{"#FF5F57", "#FEBC2E", "#28C840"} {
		fmt.Fprintf(&b, `<circle cx="%d" cy="17" r="6" fill="%s"/>`, 20+i*20, c)
	}
	fmt.Fprintf(&b, `<text x="%.0f" y="22" fill="#8B93A1" text-anchor="middle" style="font-size:12px">%s</text>`, W/2, xmlEsc(title))
	for li, l := range lines {
		y := bar + pad + float64(li)*lh
		for i := 0; i < len(l); {
			j := i
			for j < len(l) && l[j].bg == l[i].bg {
				j++
			}
			if l[i].bg != "" {
				fmt.Fprintf(&b, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" fill="%s"/>`, pad+float64(i)*cw, y-13.5, float64(j-i)*cw+0.5, lh+0.6, l[i].bg)
			}
			i = j
		}
		for i := 0; i < len(l); {
			c := l[i]
			j := i
			ascii := true
			for j < len(l) && l[j].fg == c.fg && l[j].bold == c.bold && l[j].faint == c.faint {
				if l[j].r > 0x7e {
					ascii = false
				}
				j++
			}
			fill := c.fg
			if fill == "" {
				fill = termFG
			}
			attrs := fmt.Sprintf(` fill="%s"`, fill)
			if c.bold {
				attrs += ` font-weight="700"`
			}
			if c.faint {
				attrs += ` opacity="0.6"`
			}
			if ascii {
				txt := strings.TrimRight(cellText(l[i:j]), " ")
				if txt != "" {
					// textLength pins the run to its columns even if a bold or fallback face is wider.
					fmt.Fprintf(&b, `<text x="%.1f" y="%.1f" textLength="%.1f" lengthAdjust="spacingAndGlyphs"%s>%s</text>`,
						pad+float64(i)*cw, y, float64(runewidth.StringWidth(txt))*cw, attrs, xmlEsc(txt))
				}
			} else {
				for k := i; k < j; k++ {
					x := pad + float64(k)*cw
					switch r := l[k].r; {
					case r == ' ' || r == 0:
					case drawGlyph(&b, r, x, y-13.5, cw, lh, fill):
					default:
						fmt.Fprintf(&b, `<text x="%.1f" y="%.1f"%s>%s</text>`, x, y, attrs, xmlEsc(string(r)))
					}
				}
			}
			i = j
		}
	}
	b.WriteString(`</svg>`)
	return b.String()
}

// drawGlyph draws braille dots and block elements as shapes, so they look the same as in a
// terminal whatever font the viewer falls back to. It reports whether it handled r.
func drawGlyph(b *strings.Builder, r rune, x, top, cw, lh float64, fill string) bool {
	switch {
	case r >= 0x2800 && r <= 0x28FF:
		bits := int(r - 0x2800)
		dw, dh := cw/2, lh/4
		for dy := 0; dy < 4; dy++ {
			for dx := 0; dx < 2; dx++ {
				if bits&brailleBit[dy][dx] != 0 {
					fmt.Fprintf(b, `<rect x="%.2f" y="%.2f" width="%.2f" height="%.2f" rx="0.6" fill="%s"/>`,
						x+float64(dx)*dw+0.35, top+float64(dy)*dh+0.35, dw-0.7, dh-0.7, fill)
				}
			}
		}
		return true
	case r == '█':
		fmt.Fprintf(b, `<rect x="%.2f" y="%.2f" width="%.2f" height="%.2f" fill="%s"/>`, x, top+2, cw+0.3, lh-4, fill)
		return true
	case r >= '▉' && r <= '▏':
		eighths := float64(8 - (r - '█'))
		fmt.Fprintf(b, `<rect x="%.2f" y="%.2f" width="%.2f" height="%.2f" fill="%s"/>`, x, top+2, cw*eighths/8, lh-4, fill)
		return true
	}
	return false
}
