package main

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/mattn/go-runewidth"
)

var (
	cAccent = lipgloss.Color("#B48CFF")
	cGreen  = lipgloss.Color("#7EE787")
	cYellow = lipgloss.Color("#F2CC60")
	cRed    = lipgloss.Color("#FF7B72")
	cDim    = lipgloss.Color("#6E7681")
	cText   = lipgloss.Color("#E6EDF3")
	cCyan   = lipgloss.Color("#79C0FF")

	sDim    = lipgloss.NewStyle().Foreground(cDim)
	sText   = lipgloss.NewStyle().Foreground(cText)
	sBold   = lipgloss.NewStyle().Foreground(cText).Bold(true)
	sAccent = lipgloss.NewStyle().Foreground(cAccent).Bold(true)
	sGreen  = lipgloss.NewStyle().Foreground(cGreen)
	sYellow = lipgloss.NewStyle().Foreground(cYellow)
	sRed    = lipgloss.NewStyle().Foreground(cRed)
	sCyan   = lipgloss.NewStyle().Foreground(cCyan)
	sLogo   = lipgloss.NewStyle().Foreground(lipgloss.Color("#1B1033")).Background(cAccent).Bold(true).Padding(0, 1)
)

type phase int

const (
	phBrowse phase = iota
	phConfirm
	phRun
	phDone
)

const (
	askNone = iota
	askOpen
	askEmptying
	askEmptied
	askKept
)

type emptyDoneMsg struct{ r emptyResult }

type execDoneMsg struct {
	id     int
	out    string
	landed map[string]string
	err    error
}

type model struct {
	sc        *Scanner
	items     []*Item
	byID      map[int]*Item
	cursorID  int
	touched   bool
	offset    int
	phase     phase
	spin      spinner.Model
	w, h      int
	showAll   bool
	help      bool
	mapView   bool
	topH      int
	mapSel    int
	revOffset int
	emptyAsk  int
	emptyN    int
	emptyRes  *emptyResult
	revSeen   int
	sortBy    int
	scanDone  bool
	elapsed   time.Duration
	start     time.Time
	buckets   []bucket
	free0     uint64
	total     uint64
	free1     uint64
	queue     []*Item
	runPos    int
	rate      float64
	lastFiles int64
	lastTick  time.Time
	flash     string
	log       *journal
	trashed   int64
	cmdFreed  int64
	stopping  bool
	cancel    context.CancelFunc
	moved     map[int]bool
	logErr    error
}

func newModel(sc *Scanner) *model {
	f, t := diskFree(home)
	return &model{
		sc: sc, byID: map[int]*Item{}, cursorID: -1, w: 110, h: 32, start: time.Now(), lastTick: time.Now(),
		free0: f, total: t,
		spin: spinner.New(spinner.WithSpinner(spinner.MiniDot), spinner.WithStyle(sAccent)),
	}
}

func (m *model) Init() tea.Cmd { return m.spin.Tick }

func (m *model) apply(msg tea.Msg) bool {
	switch msg := msg.(type) {
	case itemMsg:
		m.items = append(m.items, msg.it)
		m.byID[msg.it.ID] = msg.it
	case updateMsg:
		if it := m.byID[msg.id]; it != nil {
			n := msg.it
			it.Cat, it.Prio, it.Title, it.Sub, it.Note, it.Risk, it.MinShow = n.Cat, n.Prio, n.Title, n.Sub, n.Note, n.Risk, n.MinShow
			it.Regen, it.Active = n.Regen, n.Active
		}
	case dropMsg:
		if it := m.byID[msg.id]; it != nil {
			delete(m.byID, msg.id)
			for i, o := range m.items {
				if o == it {
					m.items = append(m.items[:i], m.items[i+1:]...)
					break
				}
			}
		}
	case sizedMsg:
		if it := m.byID[msg.id]; it != nil {
			it.sized, it.bytes, it.uniq, it.files = true, msg.bytes, msg.uniq, msg.files
			it.newest, it.ages, it.denied = msg.newest, msg.ages, msg.denied
		}
	case scanDoneMsg:
		m.scanDone, m.elapsed, m.buckets = true, msg.elapsed, msg.buckets
		for _, it := range m.items {
			it.excl, it.exclUp = it.uniq, 0
			it.pinned = msg.pinned[it.ID]
		}
		for _, b := range m.buckets {
			if len(b.items) == 1 {
				if it := m.byID[b.items[0]]; it != nil {
					if b.clone {
						it.exclUp += b.bytes
					} else {
						it.excl += b.bytes
					}
				}
				continue
			}
			for _, id := range b.items {
				if it := m.byID[id]; it != nil {
					var others []int
					for _, o := range b.items {
						if o != id {
							others = append(others, o)
						}
					}
					it.shared = append(it.shared, share{others, b.bytes})
				}
			}
		}
		for _, it := range m.items {
			sort.Slice(it.shared, func(a, b int) bool { return it.shared[a].bytes > it.shared[b].bytes })
		}
	default:
		return false
	}
	return true
}

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if m.apply(msg) {
		return m, nil
	}
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
	case spinner.TickMsg:
		var cmd tea.Cmd
		m.spin, cmd = m.spin.Update(msg)
		if now := time.Now(); now.Sub(m.lastTick) >= 400*time.Millisecond {
			f := m.sc.w.files.Load()
			r := float64(f-m.lastFiles) / now.Sub(m.lastTick).Seconds()
			m.rate = 0.6*r + 0.4*m.rate
			m.lastFiles, m.lastTick = f, now
		}
		return m, cmd
	case execDoneMsg:
		it := m.byID[msg.id]
		if msg.err != nil {
			it.ex, it.exMsg = exFail, msg.err.Error()
		} else {
			it.ex, it.exMsg = exOK, msg.out
		}
		// An item is sized by its first path. If that was gone before the run (a worktree
		// removed since the scan, leaving only its admin folder to move), it freed nothing.
		if len(it.Paths) > 0 {
			if _, ok := msg.landed[it.Paths[0]]; ok {
				m.moved[it.ID] = true
			}
		}
		m.runPos++
		// Without a journal entry undo can't find what moved, so nothing further runs.
		if err := m.log.record(m.runPos-1, msg.out, msg.landed, msg.err); err != nil {
			m.logErr = fmt.Errorf("%w; %s", err, landedList(msg.landed))
			m.finishRun()
			return m, nil
		}
		if m.stopping {
			m.finishRun()
			return m, nil
		}
		return m, m.execNext()
	case emptyDoneMsg:
		m.emptyAsk, m.emptyRes = askEmptied, &msg.r
		m.free1, _ = diskFree(home)
	case tea.KeyMsg:
		return m.key(msg)
	}
	return m, nil
}

func (m *model) rows() []*Item {
	var r []*Item
	for _, it := range m.items {
		if (it.Visible(m.showAll) && (it.Action != ActNone || m.showAll)) || it.Selected {
			r = append(r, it)
		}
	}
	sort.SliceStable(r, func(i, j int) bool {
		a, b := r[i], r[j]
		if a.Cat != b.Cat {
			return a.Cat < b.Cat
		}
		// Low risk first inside each category; the sort mode orders within a tier.
		if a.Risk != b.Risk {
			return a.Risk < b.Risk
		}
		switch m.sortBy {
		case sortWorth:
			if wa, wb := m.worthOf(a), m.worthOf(b); wa != wb {
				return wa > wb
			}
		case sortStale:
			if ta, tb := a.LastUsed(), b.LastUsed(); !ta.Equal(tb) {
				return ta.Before(tb)
			}
		}
		if sa, sb := a.Size(), b.Size(); sa != sb {
			return sa > sb
		}
		return a.ID < b.ID
	})
	return r
}

const (
	sortWorth = iota
	sortSize
	sortStale
)

var sortNames = []string{"worth", "size", "stalest"}

// regen prices a download on everything the item holds: trashing a store loses every
// entry, including the ones whose bytes stay alive through hardlinks elsewhere.
func (m *model) regen(it *Item) (float64, string, bool) {
	return regenCost(it, m.sc.led, max(it.Size(), it.Frees(m.scanDone)))
}

func (m *model) worthOf(it *Item) float64 {
	if it.Action == ActNone {
		return -1
	}
	c, _, ok := m.regen(it)
	return worth(it.Frees(m.scanDone), it.LastUsed(), c, ok)
}

func (m *model) cursorIndex(rows []*Item) int {
	for i, it := range rows {
		if it.ID == m.cursorID {
			return i
		}
	}
	return 0
}

func (m *model) selected() []*Item {
	var s []*Item
	for _, it := range m.items {
		if it.Selected && it.Action != ActNone {
			s = append(s, it)
		}
	}
	sort.SliceStable(s, func(i, j int) bool { return runOrder(s[i]) < runOrder(s[j]) })
	return s
}

// runOrder puts git gc ahead of worktree removal: while a worktree still exists gc keeps
// the commits only it reaches, so putting the worktree back later finds them.
func runOrder(it *Item) int {
	if it.Cat == CatGit {
		return -1
	}
	return int(it.Cat)
}

// freeOf is the space a set surely frees: private bytes plus hardlinked bytes whose every
// link is in the set. Clone families only count toward freeRange's upper bound.
func (m *model) freeOf(items []*Item) int64 {
	lo, _ := m.freeRange(items)
	return lo
}

func (m *model) freeRange(items []*Item) (int64, int64) {
	sel := map[int]bool{}
	var b, hi int64
	for _, it := range items {
		sel[it.ID] = true
		switch {
		case !it.Measure:
			b += max(it.Estimate, 0)
		case m.scanDone:
			b += it.uniq
		default:
			b += it.Size()
		}
	}
	if m.scanDone {
		for _, bk := range m.buckets {
			all := true
			for _, id := range bk.items {
				if !sel[id] {
					all = false
					break
				}
			}
			if all {
				if bk.clone {
					hi += bk.bytes
				} else {
					b += bk.bytes
				}
			}
		}
	}
	return b, b + hi
}

// rangeText is "4.2 GB", or "64 KB–4.2 GB" when clone families make the upper bound bigger.
func rangeText(lo, hi int64) string {
	if hi <= lo || hi-lo < max(lo/20, MB) {
		return human(lo)
	}
	return human(lo) + "–" + human(hi)
}

func (m *model) key(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	s := k.String()
	m.flash = ""
	switch m.phase {
	case phBrowse:
		if s == "tab" {
			m.mapView = !m.mapView
			return m, nil
		}
		if m.mapView {
			return m.mapKey(s)
		}
		rows := m.rows()
		idx := m.cursorIndex(rows)
		var cur *Item
		if idx < len(rows) {
			cur = rows[idx]
		}
		switch s {
		case "ctrl+c", "q":
			return m, tea.Quit
		case "up", "k":
			idx--
		case "down", "j":
			idx++
		case "pgup", "ctrl+u":
			idx -= m.listHeight() / 2
		case "pgdown", "ctrl+d":
			idx += m.listHeight() / 2
		case "home", "g":
			idx = 0
		case "end", "G":
			idx = len(rows) - 1
		case " ", "x":
			if cur != nil {
				if cur.Action == ActNone {
					m.flash = "info only, nothing to clean there"
				} else {
					cur.Selected = !cur.Selected
					idx++
				}
			}
		case "s":
			n := 0
			for _, it := range rows {
				if it.Risk == Safe && it.Action != ActNone && it.Cat != CatBranches && !it.Selected {
					it.Selected = true
					n++
				}
			}
			m.flash = fmt.Sprintf("selected %d low-risk items (branches: use c)", n)
		case "c":
			if cur != nil {
				all := true
				for _, it := range rows {
					if it.Cat == cur.Cat && it.Action != ActNone && !it.Selected {
						all = false
					}
				}
				for _, it := range rows {
					if it.Cat == cur.Cat && it.Action != ActNone {
						it.Selected = !all
					}
				}
			}
		case "n":
			for _, it := range m.items {
				it.Selected = false
			}
		case "h":
			m.showAll = !m.showAll
		case "?":
			m.help = !m.help
		case "o":
			m.sortBy = (m.sortBy + 1) % len(sortNames)
			m.flash = "sorted by " + sortNames[m.sortBy]
		case "enter":
			if len(m.selected()) == 0 {
				m.flash = "nothing selected: press space on a row"
			} else if !m.scanDone {
				m.flash = "still measuring: review opens when the scan finishes"
			} else {
				m.phase, m.revOffset, m.revSeen = phConfirm, 0, 0
			}
		}
		if len(rows) > 0 {
			idx = max(0, min(idx, len(rows)-1))
			m.cursorID = rows[idx].ID
			m.touched = true
		}
	case phConfirm:
		n := len(m.selected())
		switch s {
		case "j", "down":
			m.revOffset = min(m.revOffset+1, max(0, n-m.reviewRoom()))
		case "k", "up":
			m.revOffset = max(0, m.revOffset-1)
		case "pgdown", "ctrl+d", " ":
			m.revOffset = min(m.revOffset+m.reviewRoom(), max(0, n-m.reviewRoom()))
		case "pgup", "ctrl+u":
			m.revOffset = max(0, m.revOffset-m.reviewRoom())
		case "G", "end":
			m.revOffset = max(0, n-m.reviewRoom())
		case "y", "Y":
			if m.revSeen < n {
				m.flash = fmt.Sprintf("%d rows below haven't been shown: scroll down first", n-m.revSeen)
				return m, nil
			}
			return m, m.startRun()
		case "p", "P":
			plan := newJournal("plan", m.selected(), m.scanDone)
			if err := plan.save(); err != nil {
				m.flash = "couldn't save plan: " + err.Error()
			} else {
				m.flash = "plan saved, nothing run: reclaim apply " + tilde(plan.path)
			}
			m.phase = phBrowse
		case "ctrl+c":
			return m, tea.Quit
		case "n", "N", "esc", "q", "backspace":
			m.phase = phBrowse
		}
	case phRun:
		// Quitting mid-item would orphan the command and leave it out of the journal.
		// The first ctrl+c stops after this item; the second kills a command that hangs.
		if s == "ctrl+c" {
			if m.stopping && m.cancel != nil {
				m.cancel()
			}
			m.stopping = true
		}
	case phDone:
		asking := m.emptyAsk == askOpen
		switch s {
		case "y", "Y":
			if asking {
				m.emptyAsk = askEmptying
				j := m.log
				return m, func() tea.Msg { return emptyDoneMsg{emptyRun(j)} }
			}
		case "n", "N":
			if asking {
				m.emptyAsk = askKept
			}
		case "q", "ctrl+c", "esc", "enter":
			if m.emptyAsk != askEmptying {
				return m, tea.Quit
			}
		case "o":
			_ = exec.Command("open", home+"/.Trash").Start()
		}
	}
	return m, nil
}

func (m *model) startRun() tea.Cmd {
	m.queue = m.selected()
	m.phase, m.runPos, m.moved = phRun, 0, map[int]bool{}
	m.log = newJournal("run", m.queue, m.scanDone)
	if err := m.log.save(); err != nil {
		m.phase, m.queue, m.log = phBrowse, nil, nil
		m.flash = "can't write the run journal, nothing done: " + err.Error()
		return nil
	}
	return m.execNext()
}

// finishRun totals what the succeeded items free together, shared blocks included.
func (m *model) finishRun() {
	// A Trash item whose follow-up command failed still moved its paths; one that moved
	// only some of them is left out rather than counted in full.
	var trash, all []*Item
	for _, it := range m.queue {
		switch {
		case it.Action == ActTrash && m.moved[it.ID] && !anyExists(it.Paths):
			trash = append(trash, it)
			all = append(all, it)
		case it.Action != ActTrash && it.ex == exOK:
			all = append(all, it)
		}
	}
	m.trashed = m.freeOf(trash)
	m.cmdFreed = m.freeOf(all) - m.trashed
	m.phase = phDone
	m.free1, _ = diskFree(home)
	if err := m.log.finish(); err != nil && m.logErr == nil {
		m.logErr = err
	}
	if n, _ := pendingTrash(m.log); n > 0 && m.logErr == nil {
		m.emptyAsk, m.emptyN = askOpen, n
	}
}

func (m *model) execNext() tea.Cmd {
	if m.runPos >= len(m.queue) {
		m.finishRun()
		return nil
	}
	it := m.queue[m.runPos]
	it.ex = exRunning
	ctx, cancel := context.WithCancel(context.Background())
	m.cancel = cancel
	return func() tea.Msg {
		defer cancel()
		out, landed, err := executeFn(ctx, it)
		return execDoneMsg{it.ID, out, landed, err}
	}
}

func fit(s string, w int) string {
	if w <= 0 {
		return ""
	}
	return runewidth.FillRight(runewidth.Truncate(s, w, "…"), w)
}

func spread(left, right string, w int) string {
	gap := w - lipgloss.Width(left) - lipgloss.Width(right)
	if gap < 1 {
		return left
	}
	return left + strings.Repeat(" ", gap) + right
}

func bar(frac float64, width int, c lipgloss.Color) string {
	frac = max(0, min(1, frac))
	eighths := int(frac*float64(width*8) + 0.5)
	if frac > 0 && eighths == 0 {
		eighths = 1
	}
	full, rem := eighths/8, eighths%8
	s := strings.Repeat("█", full)
	if rem > 0 && full < width {
		s += []string{"", "▏", "▎", "▍", "▌", "▋", "▊", "▉"}[rem]
	}
	pad := width - runewidth.StringWidth(s)
	return lipgloss.NewStyle().Foreground(c).Render(s) + sDim.Render(strings.Repeat("·", max(0, pad)))
}

func riskColor(r Risk) lipgloss.Color {
	return []lipgloss.Color{cGreen, cYellow, cRed}[r]
}

// riskTagPad is riskTag padded to the longest tier name, for aligned columns.
func riskTagPad(r Risk) string {
	return lipgloss.NewStyle().Foreground(riskColor(r)).Render(fit("● "+riskWords[r], 14))
}

func riskTag(r Risk) string {
	return lipgloss.NewStyle().Foreground(riskColor(r)).Render("● " + riskWords[r])
}

func (m *model) header() string {
	used := 1 - float64(m.free0)/float64(m.total)
	uc := cGreen
	if used > 0.9 {
		uc = cRed
	} else if used > 0.75 {
		uc = cYellow
	}
	right := sBold.Render(human(int64(m.free0))) + sDim.Render(" free of "+human(int64(m.total))+"  ") + bar(used, 20, uc)
	var l2 string
	if m.phase != phBrowse {
		return spread(sLogo.Render("reclaim"), right, m.w)
	}
	if !m.scanDone {
		l2 = m.spin.View() + sDim.Render(fmt.Sprintf(" Scanning · %s files", count(m.sc.w.files.Load())))
	} else {
		l2 = m.found()
	}
	return spread(sLogo.Render("reclaim"), right, m.w) + "\n" + l2
}

// found is the one-line scan result: what's safe to take, and what needs a look.
func (m *model) found() string {
	var safe, rest []*Item
	for _, it := range m.rows() {
		switch {
		case it.Action == ActNone:
		case it.Risk == Safe:
			safe = append(safe, it)
		default:
			rest = append(rest, it)
		}
	}
	out := sGreen.Render("✓ ") + sBold.Render(human(m.freeOf(safe))) + sText.Render(" low risk to remove") +
		sDim.Render("  ·  "+human(m.freeOf(rest))+" more worth a look")
	if d := m.sc.w.denied.Load(); d > 0 {
		out += sYellow.Render(fmt.Sprintf("  ·  %s folders unreadable", count(d))) + sDim.Render(", sizes may be low")
	}
	return out
}

func (m *model) riskTotals() string {
	by := [3][]*Item{}
	for _, it := range m.rows() {
		if it.Action != ActNone {
			by[it.Risk] = append(by[it.Risk], it)
		}
	}
	var parts []string
	for r := Safe; r <= Danger; r++ {
		parts = append(parts, riskTag(r)+" "+sBold.Render(human(m.freeOf(by[r]))))
	}
	return strings.Join(parts, sDim.Render(" · "))
}

// hint is the one fact worth a glance in the row: shared blocks first, then idleness.
func (m *model) hint(it *Item) string {
	switch {
	case it.Action == ActNone:
		return "info only"
	case it.Scanning():
		return ""
	case m.scanDone && it.Measure && it.bytes > 10*MB && it.excl < it.bytes*9/10:
		return "frees " + rangeText(it.excl, it.excl+it.exclUp)
	}
	if t := it.LastUsed(); !t.IsZero() && time.Since(t) > 30*24*time.Hour {
		return "idle " + ageLabel(t)
	}
	return ""
}

func (m *model) itemLine(it *Item, cur bool, plain bool) string {
	ptr := "  "
	if cur {
		ptr = sAccent.Render("❯ ")
	}
	rc := lipgloss.NewStyle().Foreground(riskColor(it.Risk))
	check := rc.Render("○")
	switch {
	case it.Action == ActNone:
		check = sDim.Render("·")
	case plain:
		check = rc.Render("●")
	case it.Selected:
		check = rc.Bold(true).Render("●")
	}
	size := it.Size()
	sizeS := sText.Render(fmt.Sprintf("%9s", human(size)))
	switch {
	case it.Scanning():
		sizeS = m.spin.View() + sText.Render(fmt.Sprintf("%8s", human(size)))
	case !it.Measure && size <= 0:
		sizeS = sDim.Render(fmt.Sprintf("%9s", "—"))
	}
	hintW := 0
	if m.w >= 100 {
		hintW = 16
	}
	avail := m.w - 2 - 2 - 9 - 2 - hintW - 1
	tw, sw := avail, 0
	if m.w >= 80 {
		tw = avail * 11 / 20
		sw = avail - tw - 2
	}
	ts := sText
	if cur {
		ts = sBold
	}
	line := ptr + check + " " + ts.Render(fit(it.Title, tw))
	if sw > 0 {
		line += "  " + sDim.Render(fit(it.Sub, sw))
	}
	line += " " + sizeS
	if hintW > 0 {
		line += "  " + sDim.Render(fit(m.hint(it), hintW))
	}
	return line
}

func (m *model) catLine(c Category, total int64) string {
	right := ""
	if total > 0 {
		right = sDim.Render(human(total)) + " "
	}
	return spread(lipgloss.NewStyle().Foreground(cAccent).Bold(true).Render(catNames[c]), right, m.w)
}

func (m *model) list(rows []*Item, ci int, plain bool) ([]string, int) {
	totals := map[Category]int64{}
	for _, it := range rows {
		if it.Action != ActNone {
			totals[it.Cat] += max(it.Size(), 0)
		}
	}
	var lines []string
	cursorLine := 0
	cat := Category(-1)
	for i, it := range rows {
		if it.Cat != cat {
			cat = it.Cat
			if len(lines) > 0 {
				lines = append(lines, "")
			}
			lines = append(lines, m.catLine(cat, totals[cat]))
		}
		if i == ci {
			cursorLine = len(lines)
		}
		lines = append(lines, m.itemLine(it, i == ci && !plain, plain))
	}
	return lines, cursorLine
}

func (m *model) listHeight() int { return max(3, m.h-3-4-1-m.topH) }

func (m *model) View() string {
	switch m.phase {
	case phConfirm:
		return m.viewConfirm()
	case phRun, phDone:
		return m.viewRun()
	}
	if m.mapView {
		return m.viewMap()
	}
	rows := m.rows()
	ci := m.cursorIndex(rows)
	if len(rows) > 0 && !m.touched {
		m.cursorID, ci = rows[0].ID, 0
	}
	var top []string
	if ci < len(rows) {
		top = m.listTop(rows[ci].Cat, true)
	} else {
		top = m.listTop(0, false)
	}
	m.topH = len(top)
	if m.topH > 0 {
		m.topH++
	}
	lines, cl := m.list(rows, ci, false)
	lh := m.listHeight()
	if cl-1 < m.offset {
		m.offset = max(0, cl-1)
	}
	if cl >= m.offset+lh {
		m.offset = cl - lh + 1
	}
	m.offset = max(0, min(m.offset, len(lines)-lh))
	vis := lines[m.offset:min(len(lines), m.offset+lh)]
	if len(rows) == 0 {
		vis = []string{"  " + m.spin.View() + sDim.Render(" looking around…")}
	}
	for len(vis) < lh {
		vis = append(vis, "")
	}
	var cur *Item
	if ci < len(rows) {
		cur = rows[ci]
	}
	bottom := m.detail(cur)
	if m.help {
		bottom = m.helpPane()
	}
	head := m.header() + "\n\n"
	if len(top) > 0 {
		head += strings.Join(top, "\n") + "\n\n"
	}
	return head + strings.Join(vis, "\n") + "\n" + bottom + "\n" + m.footer()
}

func (m *model) titles(ids []int) string {
	var t []string
	for _, id := range ids {
		if it := m.byID[id]; it != nil {
			t = append(t, it.Title)
		}
	}
	return strings.Join(t, " + ")
}

var riskWords = []string{"low risk", "needs a look", "your data"}

// detail is three lines about the cursor row: what it is, why, and what removing it does.
func (m *model) detail(it *Item) string {
	W := m.w
	rule := sDim.Render(strings.Repeat("─", W))
	if it == nil {
		return rule + "\n\n\n"
	}
	l1 := spread(sBold.Render(runewidth.Truncate(it.Title, W*2/3, "…")),
		lipgloss.NewStyle().Foreground(riskColor(it.Risk)).Render(riskWords[it.Risk]), W)
	if it.Action == ActNone {
		l1 = spread(sBold.Render(runewidth.Truncate(it.Title, W*2/3, "…")), sDim.Render("info only"), W)
	}
	note := sDim.Render(runewidth.Truncate(strings.ReplaceAll(it.Note, "\n", " "), W, "…"))
	return rule + "\n" + l1 + "\n" + note + "\n" + lipgloss.NewStyle().MaxWidth(W).Render(m.facts(it))
}

func (m *model) facts(it *Item) string {
	var fs []string
	switch it.Action {
	case ActTrash:
		fs = append(fs, sCyan.Render("goes to the Trash"))
	case ActCommand:
		fs = append(fs, sYellow.Render("deleted by "+filepath.Base(it.Cmds[len(it.Cmds)-1][0])))
	}
	switch {
	case it.Measure && it.Scanning():
		fs = append(fs, human(it.Size())+" so far")
	case it.Measure && m.scanDone:
		f := "frees " + rangeText(it.excl, it.excl+it.exclUp)
		if it.excl < it.bytes {
			f += " of " + human(it.bytes)
		}
		fs = append(fs, f)
		if len(it.shared) > 0 {
			fs = append(fs, human(it.shared[0].bytes)+" shared with "+m.titles(it.shared[0].with))
		}
	case it.Estimate > 0:
		fs = append(fs, "frees ≈ "+human(it.Estimate))
	}
	if t := it.LastUsed(); !t.IsZero() {
		fs = append(fs, "last used "+ago(t))
	}
	if it.Action != ActNone {
		c, label, ok := m.regen(it)
		switch {
		case label == "gone":
			fs = append(fs, sRed.Render("can't be rebuilt"))
		case ok && c > 0:
			fs = append(fs, "back in "+label)
		case ok:
			fs = append(fs, "comes back on its own")
		}
	}
	if it.Restore != "" && !strings.HasPrefix(it.Restore, "#") {
		fs = append(fs, "undo restores it")
	}
	if it.denied > 0 {
		fs = append(fs, sYellow.Render(fmt.Sprintf("%s folders unreadable, so it may be bigger", count(it.denied))))
	}
	return strings.Join(fs, sDim.Render(" · "))
}

func (m *model) helpPane() string {
	k := func(key, what string) string { return sAccent.Render(key) + " " + sDim.Render(what) }
	rule := sDim.Render(strings.Repeat("─", m.w))
	return rule + "\n" +
		strings.Join([]string{k("space", "select"), k("s", "select every low-risk row"), k("c", "toggle this category"), k("n", "select none")}, "   ") + "\n" +
		strings.Join([]string{k("o", "sort: "+sortNames[m.sortBy]), k("h", "show small and info rows"), k("j k ↑ ↓", "move"), k("g G", "top, bottom")}, "   ") + "\n" +
		strings.Join([]string{k("enter", "review"), k("tab", "disk map"), k("p", "on review: save a plan"), k("q", "quit"), k("?", "close")}, "   ")
}

func (m *model) footer() string {
	sel := m.selected()
	approx := ""
	if !m.scanDone {
		approx = "~"
	}
	left := sText.Render(fmt.Sprintf("%d selected", len(sel)))
	if len(sel) > 0 {
		lo, hi := m.freeRange(sel)
		left += sDim.Render(" · ") + lipgloss.NewStyle().Foreground(cGreen).Bold(true).Render(approx+rangeText(lo, hi))
	}
	keys := sDim.Render("space select   enter review   tab map   ? keys   q quit")
	if m.flash != "" {
		keys = sYellow.Render(m.flash)
	}
	return spread(left, keys, m.w)
}

func (m *model) reviewRoom() int { return max(3, m.h-11) }

// reviewOrder lists risky rows first so they are on the first screen, not under a fold.
func (m *model) reviewOrder() []*Item {
	sel := m.selected()
	sort.SliceStable(sel, func(i, j int) bool {
		if sel[i].Risk != sel[j].Risk {
			return sel[i].Risk > sel[j].Risk
		}
		return sel[i].Frees(m.scanDone) > sel[j].Frees(m.scanDone)
	})
	return sel
}

func (m *model) viewConfirm() string {
	sel := m.reviewOrder()
	var b strings.Builder
	b.WriteString(m.header() + "\n\n")
	b.WriteString("  " + sBold.Render(fmt.Sprintf("Review %d items", len(sel))) + sDim.Render("  ·  nothing happens until you press y") + "\n\n")
	room := m.reviewRoom()
	end := min(len(sel), m.revOffset+room)
	m.revSeen = max(m.revSeen, end)
	var trash, cmds []*Item
	tools := map[string]bool{}
	for _, it := range sel {
		if it.Action == ActTrash {
			trash = append(trash, it)
		} else {
			cmds = append(cmds, it)
			tools[filepath.Base(it.Cmds[len(it.Cmds)-1][0])] = true
		}
	}
	if m.revOffset > 0 {
		b.WriteString(sDim.Render(fmt.Sprintf("  ↑ %d more above", m.revOffset)) + "\n")
	} else {
		b.WriteString("\n")
	}
	for _, it := range sel[m.revOffset:end] {
		how := sCyan.Render(fit("Trash", 6))
		if it.Action == ActCommand {
			how = sYellow.Render(fit("delete", 6))
		}
		size := "—"
		if f := it.Frees(m.scanDone); f > 0 || it.exclUp > 0 {
			size = rangeText(f, f+it.exclUp)
		}
		dot := lipgloss.NewStyle().Foreground(riskColor(it.Risk)).Render("●")
		left := "  " + dot + " " + sText.Render(fit(it.Title, 42)) + "  " + sDim.Render(fit(it.Sub, max(10, m.w-80)))
		b.WriteString(spread(left, sText.Render(fmt.Sprintf("%9s", size))+"   "+how+"  ", m.w) + "\n")
	}
	if end < len(sel) {
		b.WriteString(sYellow.Render(fmt.Sprintf("  ↓ %d more below: scroll with j or space before you can run", len(sel)-end)) + "\n")
	} else {
		b.WriteString("\n")
	}
	b.WriteString("\n")
	var parts []string
	if len(trash) > 0 {
		lo, hi := m.freeRange(trash)
		parts = append(parts, sText.Render(rangeText(lo, hi)+" goes to the Trash"))
	}
	if len(cmds) > 0 {
		var ts []string
		for t := range tools {
			ts = append(ts, t)
		}
		sort.Strings(ts)
		parts = append(parts, sYellow.Render(human(m.freeOf(cmds))+" is deleted for good by "+strings.Join(ts, ", ")))
	}
	b.WriteString("  " + strings.Join(parts, sDim.Render("  ·  ")) + "\n")
	keys := sGreen.Render("y") + sDim.Render(" run   ") + sRed.Render("n") + sDim.Render(" back   ") + sCyan.Render("p") + sDim.Render(" save as a plan instead")
	if m.flash != "" {
		keys = sYellow.Render(m.flash)
	}
	b.WriteString("\n  " + keys + "\n")
	return b.String()
}

func (m *model) viewRun() string {
	var b strings.Builder
	b.WriteString(m.header() + "\n\n")
	done := m.phase == phDone
	title := m.spin.View() + sBold.Render(fmt.Sprintf(" Cleaning %d of %d", min(m.runPos+1, len(m.queue)), len(m.queue)))
	if m.stopping {
		title = m.spin.View() + sBold.Render(" Stopping after this item") + sDim.Render(" · ctrl+c again kills it")
	}
	if done {
		title = sGreen.Render("✓") + sBold.Render(" Done")
	}
	b.WriteString("  " + title + "\n\n")
	room := max(3, m.h-12)
	start := max(0, min(m.runPos-room/2, len(m.queue)-room))
	for i := start; i < min(len(m.queue), start+room); i++ {
		it := m.queue[i]
		icon, msg := sDim.Render("·"), ""
		switch it.ex {
		case exRunning:
			icon = m.spin.View()
		case exOK:
			icon, msg = sGreen.Render("✓"), sDim.Render(it.exMsg)
		case exFail:
			icon, msg = sRed.Render("✗"), sRed.Render(it.exMsg)
		}
		b.WriteString(lipgloss.NewStyle().MaxWidth(m.w).Render("  "+icon+" "+sText.Render(fit(it.Title, 42))+"  "+msg) + "\n")
	}
	if done && m.runPos < len(m.queue) {
		b.WriteString(sDim.Render(fmt.Sprintf("  stopped: %d items not run\n", len(m.queue)-m.runPos)))
	}
	if done {
		b.WriteString("\n" + m.summary(true))
		if m.emptyAsk != askOpen && m.emptyAsk != askEmptying {
			b.WriteString("\n  " + sDim.Render("o open the Trash   q quit") + "\n")
		}
	}
	return b.String()
}

func (m *model) summary(styled bool) string {
	st := func(s lipgloss.Style, t string) string {
		if styled {
			return s.Render(t)
		}
		return t
	}
	var b strings.Builder
	if m.cmdFreed > 0 {
		b.WriteString("  " + st(sText, "Freed ≈ "+human(m.cmdFreed)+" right away.") +
			st(sDim, fmt.Sprintf(" Disk free went from %s to %s.", human(int64(m.free0)), human(int64(m.free1)))) + "\n")
	}
	switch m.emptyAsk {
	case askOpen:
		b.WriteString("  " + st(sText, human(m.trashed)+" is in the Trash, so it still takes up space.") + "\n\n")
		b.WriteString("  " + st(sBold, fmt.Sprintf("Empty these %d items from the Trash now?", m.emptyN)) +
			st(sDim, " Only what this run moved; you can't put them back after.") + "\n")
		b.WriteString("  " + st(sGreen, "y") + st(sDim, " empty   ") + st(sRed, "n") + st(sDim, " keep them in the Trash") + "\n")
	case askEmptying:
		b.WriteString("  " + st(sText, fmt.Sprintf("Emptying %d items from the Trash…", m.emptyN)) + "\n")
	case askEmptied:
		b.WriteString("  " + st(sGreen, "✓ ") + st(sText, m.emptyRes.String()) + "\n")
	case askKept:
		b.WriteString("  " + st(sText, human(m.trashed)+" stays in the Trash.") + st(sDim, " reclaim empty clears it later.") + "\n")
	default:
		if m.trashed > 0 {
			b.WriteString("  " + st(sText, human(m.trashed)+" is in the Trash.") + st(sDim, " Empty it to get the space back.") + "\n")
		}
	}
	if m.logErr != nil {
		b.WriteString("  " + st(sRed, "The journal wasn't fully written, so undo may miss items: "+m.logErr.Error()) + "\n")
	}
	if m.log != nil && m.log.path != "" && m.emptyAsk != askOpen {
		b.WriteString("  " + st(sDim, "Changed your mind? ") + st(sAccent, "reclaim undo") + st(sDim, " puts back what's still in the Trash.") + "\n")
	}
	return b.String()
}

func (m *model) mapKey(s string) (tea.Model, tea.Cmd) {
	switch s {
	case "q", "ctrl+c":
		return m, tea.Quit
	case "down", "j":
		m.mapSel++
	case "up", "k":
		m.mapSel = max(0, m.mapSel-1)
	case "enter":
		ss := m.slices()
		var cats []Category
		for _, sl := range ss {
			if sl.isCat {
				cats = append(cats, sl.cat)
			}
		}
		if m.mapSel < len(cats) {
			for _, it := range m.rows() {
				if it.Cat == cats[m.mapSel] {
					m.cursorID, m.touched = it.ID, true
					break
				}
			}
		}
		m.mapView = false
	}
	return m, nil
}
