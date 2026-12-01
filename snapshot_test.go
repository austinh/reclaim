package main

import (
	"github.com/charmbracelet/x/ansi"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/exp/golden"
	"github.com/muesli/termenv"
)

// Goldens hold no colour codes, whatever terminal the tests run in.
func TestMain(m *testing.M) {
	lipgloss.SetColorProfile(termenv.Ascii)
	os.Exit(m.Run())
}

func days(n int) int64 { return time.Now().Add(-time.Duration(n) * 24 * time.Hour).Unix() }

// fixtureModel is a finished scan with a mix of categories, risks, hardlink sharing and
// regen kinds, so the screens can be snapshotted without touching the real disk.
func fixtureModel() *model {
	home = "/Users/me"
	led := &ledger{NetBytesPerSec: 25e6, Costs: map[string]costEntry{"install:yarn": {Seconds: 107}}}
	sc := &Scanner{w: newWalker(), led: led, srcTotal: 12}
	sc.w.files.Store(3_512_000)
	m := newModel(sc)
	m.free0, m.total, m.w, m.h = uint64(231*GB), uint64(995*GB), 150, 34
	items := []*Item{
		{Cat: CatWorktrees, Title: "feature/old-experiment", Sub: "~/code/webapp-old-experiment", Risk: Safe, Action: ActTrash, Measure: true,
			Note: "clean · last commit 41d ago · merged into master.", Paths: []string{"/Users/me/code/webapp-old-experiment"},
			Regen: RegenRebuild + "worktree:webapp", MinShow: -1, Active: time.Unix(days(41), 0)},
		{Cat: CatPackages, Title: "Yarn global store", Sub: "~/.yarn/berry/store", Risk: Caution, Action: ActTrash, Measure: true,
			Note: "Yarn's store for nmMode: hardlinks-global. node_modules files hardlink into it.", Paths: []string{"/Users/me/.yarn/berry/store"},
			Regen: RegenDownload, MinShow: MB},
		{Cat: CatPackages, Title: "Bun install cache", Sub: "~/.bun/install/cache", Risk: Safe, Action: ActTrash, Measure: true,
			Note: "Re-downloaded on demand. Location from `bun pm cache`.", Paths: []string{"/Users/me/.bun/install/cache"}, Regen: RegenDownload, MinShow: MB},
		{Cat: CatBuild, Title: "node_modules", Sub: "webapp · git active 2h ago", Risk: Caution, Action: ActTrash, Measure: true,
			Note: "Restore with yarn install.", Paths: []string{"/Users/me/code/webapp/node_modules"},
			Regen: RegenRebuild + "install:yarn:webapp", MinShow: 50 * MB, Active: time.Now().Add(-2 * time.Hour)},
		{Cat: CatDevTools, Title: "iOS 18.1 simulator runtime", Sub: "build 22B81", Risk: Caution, Action: ActCommand, Estimate: 8600 * MB,
			Note: "Older runtime; iOS 27.2 is kept.", Cmds: [][]string{{"xcrun", "simctl", "runtime", "delete", "ABC"}}, Regen: RegenDownload, MinShow: -1},
		{Cat: CatBranches, Title: "12 merged branches", Sub: "webapp", Risk: Safe, Action: ActCommand, MinShow: -1,
			Note: "Merged into master.", Cmds: [][]string{{"git", "-C", "/Users/me/code/webapp", "branch", "-D", "feature/merged-thing"}},
			Restore: `git -C "/Users/me/code/webapp" branch "feature/merged-thing" 1a2b3c4d`, Regen: RegenRefs},
		{Cat: CatBig, Title: "Footage.zip", Sub: "Downloads · modified 300d ago", Risk: Caution, Action: ActTrash, Measure: true,
			Note: `The extracted folder "Footage" is right next to it.`, Paths: []string{"/Users/me/Downloads/Footage.zip"}, Regen: RegenNone, MinShow: 500 * MB},
	}
	sizes := []struct{ bytes, uniq, newest int64 }{
		{1500 * MB, 1500 * MB, days(41)}, {11 * GB, 5 * GB, days(0)}, {1500 * MB, 1500 * MB, days(61)},
		{5200 * MB, 200 * MB, days(110)}, {}, {}, {2 * GB, 2 * GB, days(300)},
	}
	for i, it := range items {
		it.ID = i
		m.apply(itemMsg{it})
		if it.Measure {
			s := sizes[i]
			m.apply(sizedMsg{id: i, bytes: s.bytes, uniq: s.uniq, files: s.bytes / 40_000, newest: s.newest})
		}
	}
	m.apply(scanDoneMsg{buckets: []bucket{{items: []int{1, 3}, bytes: 5 * GB}}, pinned: map[int]int64{1: 1 * GB}, elapsed: 41 * time.Second})
	return m
}

func TestBrowseScreen(t *testing.T) {
	m := fixtureModel()
	m.touched = true
	m.cursorID = 1
	m.byID[2].Selected = true
	m.byID[5].Selected = true
	golden.RequireEqual(t, []byte(m.View()))
}

func TestReviewScreen(t *testing.T) {
	m := fixtureModel()
	for _, id := range []int{0, 2, 4, 5, 6} {
		m.byID[id].Selected = true
	}
	m.phase = phConfirm
	golden.RequireEqual(t, []byte(m.View()))
}

func TestDoneScreen(t *testing.T) {
	m := fixtureModel()
	m.queue = []*Item{m.byID[0], m.byID[2], m.byID[5]}
	m.queue[0].ex, m.queue[0].exMsg = exOK, "moved to Trash"
	m.queue[1].ex, m.queue[1].exMsg = exOK, "moved to Trash"
	m.queue[2].ex, m.queue[2].exMsg = exFail, "error: branch checked out at ~/code/webapp-x"
	m.runPos, m.phase = 3, phDone
	m.trashed, m.free1 = 3*GB, uint64(234*GB)
	m.log = &journal{path: "/Users/me/.local/state/reclaim/runs/20261116-120000.json"}
	m.emptyAsk, m.emptyN = askOpen, 2
	golden.RequireEqual(t, []byte(m.View()))
}

// Truncating an already-styled label cut its escape codes and garbled the row; goldens
// render without color, so check the colored review explicitly.
func TestReviewRowsSurviveColor(t *testing.T) {
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(termenv.Ascii) })
	m := fixtureModel()
	for _, id := range []int{0, 2, 4} {
		m.byID[id].Selected = true
	}
	m.phase = phConfirm
	plain := ansi.Strip(m.View())
	for _, want := range []string{"Trash", "delete"} {
		if !strings.Contains(plain, want+"  \n") && !strings.Contains(plain, want+"   \n") && !strings.Contains(plain, want+" ") {
			t.Errorf("review lost the %q label:\n%s", want, plain)
		}
	}
	for _, l := range strings.Split(plain, "\n") {
		if strings.Contains(l, "\x1b") || strings.ContainsRune(l, '�') {
			t.Errorf("broken escape in review row: %q", l)
		}
	}
}
