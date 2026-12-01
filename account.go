package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
)

const dataRoot = "/System/Volumes/Data"

var roleNotes = map[string]string{
	"Data":     "your files, apps, caches",
	"VM":       "swap and sleep image, shrinks after a reboot",
	"Preboot":  "boot files and Cryptex OS parts (Safari, dyld caches)",
	"System":   "sealed read-only macOS",
	"Recovery": "recoveryOS",
	"Update":   "OS update staging",
}

type acctItem struct {
	label string
	path  string
	a     *acc
}

func acctItems() []*acctItem {
	var items []*acctItem
	add := func(label, p string) { items = append(items, &acctItem{label, p, &acc{}}) }
	ents, _ := os.ReadDir(dataRoot)
	for _, e := range ents {
		p := filepath.Join(dataRoot, e.Name())
		if e.Name() != "Users" {
			add("/"+e.Name(), p)
			continue
		}
		users, _ := os.ReadDir(p)
		for _, u := range users {
			up := filepath.Join(p, u.Name())
			if "/Users/"+u.Name() != home {
				add("/Users/"+u.Name(), up)
				continue
			}
			kids, _ := os.ReadDir(up)
			for _, k := range kids {
				add("~/"+k.Name(), filepath.Join(up, k.Name()))
			}
		}
	}
	return items
}

// runAccount walks the whole Data volume and reconciles it with what APFS reports as used.
func runAccount() {
	start := time.Now()
	c, err := readContainer("/")
	if err != nil {
		fmt.Fprintln(os.Stderr, "reclaim: reading APFS container:", err)
		os.Exit(1)
	}
	important := importantFree("/")
	items := acctItems()
	w := newWalker()
	for _, v := range c.vols {
		if v.role() == "Data" && len(v.snapshots) > 0 {
			w.full = true
		}
	}
	var wg sync.WaitGroup
	for i, it := range items {
		wg.Add(1)
		go func(i int, it *acctItem) { defer wg.Done(); w.size(i, []string{it.path}, it.a) }(i, it)
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	tty := isTTY(os.Stderr)
	frames := spinner.MiniDot.Frames
	t := time.NewTicker(80 * time.Millisecond)
	defer t.Stop()
	for i := 0; ; i++ {
		select {
		case <-done:
			if tty {
				fmt.Fprint(os.Stderr, "\r\033[K")
			}
			printAccount(c, important, items, w, time.Since(start))
			return
		case <-t.C:
			if tty {
				fmt.Fprintf(os.Stderr, "\r\033[K%s %s", sAccent.Render(frames[i%len(frames)]), sDim.Render(fmt.Sprintf(
					"walking the Data volume · %s files · %d unreadable dirs · %.0fs", count(w.files.Load()), w.denied.Load(), time.Since(start).Seconds())))
			}
		}
	}
}

func printAccount(c containerInfo, important int64, items []*acctItem, w *walker, took time.Duration) {
	fmt.Print(accountText(c, important, items, w, took))
}

func accountText(c containerInfo, important int64, items []*acctItem, w *walker, took time.Duration) string {
	width := min(termWidth(), 110)
	row := func(label string, n int64, scale int64, note string) string {
		return "  " + sText.Render(fit(label, 26)) + sBold.Render(fmt.Sprintf("%9s", human(n))) + " " +
			bar(float64(n)/float64(max(1, scale)), 18, cAccent) + "  " + sDim.Render(note)
	}
	var b strings.Builder
	used := c.ceiling - c.free
	b.WriteString(sLogo.Render("reclaim") + "  " + sBold.Render("where "+human(used)+" went") + "\n\n")

	b.WriteString(sAccent.Render("▌ APFS CONTAINER "+c.ref) + sDim.Render(fmt.Sprintf("  %s total · %s free", human(c.ceiling), human(c.free))))
	if important > c.free {
		b.WriteString(sDim.Render(" · ") + sGreen.Render("+"+human(important-c.free)+" purgeable"))
	}
	b.WriteString("\n")
	vols := append([]volInfo(nil), c.vols...)
	sort.Slice(vols, func(i, j int) bool { return vols[i].inUse > vols[j].inUse })
	var volSum, dataUsed int64
	for _, v := range vols {
		volSum += v.inUse
		if v.role() == "Data" {
			dataUsed = v.inUse
		}
		note := roleNotes[v.role()]
		if len(v.snapshots) > 0 {
			note += fmt.Sprintf(" · %d snapshots", len(v.snapshots))
		}
		label := v.role()
		if label == "" {
			label = v.name
		}
		b.WriteString(row(label, v.inUse, used, note) + "\n")
	}
	if meta := used - volSum; meta > 0 {
		b.WriteString(row("container metadata", meta, used, "space maps, checkpoints, not owned by a volume") + "\n")
	}

	b.WriteString("\n" + sAccent.Render("▌ DATA VOLUME, WALKED AS "+strings.ToUpper(os.Getenv("USER"))) +
		sDim.Render(fmt.Sprintf("  %s files in %.0fs · hardlinks counted once", count(w.files.Load()), took.Seconds())) + "\n")
	sort.Slice(items, func(i, j int) bool { return items[i].a.bytes.Load() > items[j].a.bytes.Load() })
	var walked int64
	for _, it := range items {
		walked += it.a.uniq.Load()
	}
	hardlinked, cloned := w.tr.sharedTotal()
	walked += hardlinked + cloned
	trapped := w.trapped.Load()
	shown := 0
	var rest int64
	for _, it := range items {
		n := it.a.bytes.Load()
		if n < GB || shown >= 22 {
			rest += n
			continue
		}
		note := ""
		if d := it.a.denied.Load(); d > 0 {
			note = fmt.Sprintf("%s unreadable dirs", count(d))
		}
		b.WriteString(row(it.label, n, dataUsed, note) + "\n")
		shown++
	}
	b.WriteString(row(fmt.Sprintf("%d smaller paths", len(items)-shown), rest, dataUsed, "") + "\n\n")

	gap := dataUsed - walked
	b.WriteString(spread("  "+sText.Render("Data volume in use"), sBold.Render(human(dataUsed))+"  ", min(width, 60)) + "\n")
	b.WriteString(spread("  "+sText.Render("found by walking"), sBold.Render(human(walked))+"  ", min(width, 60)) + "\n")
	b.WriteString(spread("  "+sDim.Render("  of which shared blocks"), sDim.Render(human(hardlinked+cloned))+"  ", min(width, 60)) + "\n")
	label, style := "unaccounted", sYellow
	if gap < 0 {
		label, style = "walked more than used", sCyan
	}
	gapS := human(abs(gap))
	if trapped > 0 && gap > 0 {
		gapS = human(max(0, gap-trapped)) + " to " + human(gap)
	}
	b.WriteString(spread("  "+style.Render(label), style.Bold(true).Render(gapS)+"  ", min(width, 60)) + "\n\n")

	b.WriteString(sAccent.Render("▌ WHAT EXPLAINS THE GAP") + "\n")
	if d := w.denied.Load(); d > 0 {
		b.WriteString("  " + sYellow.Render("●") + sText.Render(fmt.Sprintf(" %s directories I can't read", count(d))) +
			sDim.Render(" (need sudo or Full Disk Access for the terminal). Largest groups (sampled):") + "\n")
		for _, g := range denyGroups(w.denies, 8) {
			b.WriteString("      " + sDim.Render(fmt.Sprintf("%4d  ", g.n)) + sText.Render(g.prefix) + "\n")
		}
	}
	b.WriteString("  " + sCyan.Render("●") + sText.Render(fmt.Sprintf(" %s in hardlinked files, %s in full-clone families", human(hardlinked), human(cloned))) +
		sDim.Render(": each counted once, not per copy.") + "\n")
	if trapped > 0 {
		b.WriteString("  " + sCyan.Render("●") + sText.Render(" up to "+human(trapped)+" in extents shared with partial clones or snapshots") +
			sDim.Render(": counted per file, so the true gap sits in the range above.") + "\n")
	}
	if u := w.unchecked.Load(); u > 0 {
		b.WriteString("  " + sDim.Render("●") + sDim.Render(fmt.Sprintf(" %s in unflagged files under 256 KiB was assumed private (not asked, to keep the walk fast).", human(u))) + "\n")
	}
	if important > c.free {
		b.WriteString("  " + sGreen.Render("●") + sText.Render(" "+human(important-c.free)+" purgeable") +
			sDim.Render(": macOS frees it on demand (evictable iCloud files, snapshots, system caches). Counted as used above.") + "\n")
	}
	for _, v := range c.vols {
		if len(v.snapshots) > 0 {
			b.WriteString("  " + sYellow.Render("●") + sText.Render(fmt.Sprintf(" %d %s on %s", len(v.snapshots), plural(len(v.snapshots), "snapshot", "snapshots"), v.role())) +
				sDim.Render(": APFS doesn't expose their size. "+strings.Join(shortSnaps(v.snapshots), ", ")) + "\n")
		}
	}
	b.WriteString("  " + sDim.Render("●") + sDim.Render(" Open-but-deleted files and in-flight writes also count as used until closed.") + "\n")
	return b.String()
}

func abs(n int64) int64 {
	if n < 0 {
		return -n
	}
	return n
}

type denyGroup struct {
	prefix string
	n      int
}

func denyGroups(paths []string, top int) []denyGroup {
	counts := map[string]int{}
	for _, p := range paths {
		p = strings.TrimPrefix(p, dataRoot)
		parts := strings.Split(strings.TrimPrefix(p, "/"), "/")
		depth := 3
		if strings.HasPrefix(p, home) {
			depth = 4
		}
		if len(parts) > depth {
			parts = parts[:depth]
		}
		counts[tilde("/"+strings.Join(parts, "/"))]++
	}
	var gs []denyGroup
	for k, n := range counts {
		gs = append(gs, denyGroup{k, n})
	}
	sort.Slice(gs, func(i, j int) bool { return gs[i].n > gs[j].n })
	return gs[:min(top, len(gs))]
}

func shortSnaps(names []string) []string {
	var out []string
	for i, n := range names {
		if i == 3 {
			out = append(out, fmt.Sprintf("+%d more", len(names)-3))
			break
		}
		out = append(out, runeTrunc(n, 40))
	}
	return out
}

func runeTrunc(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
