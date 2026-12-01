package main

import (
	"context"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func keyMsg(k string) tea.KeyMsg {
	switch k {
	case "enter":
		return tea.KeyMsg{Type: tea.KeyEnter}
	case "space":
		return tea.KeyMsg{Type: tea.KeySpace, Runes: []rune(" ")}
	case "ctrl+c":
		return tea.KeyMsg{Type: tea.KeyCtrlC}
	}
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)}
}

// press sends keys through the real Update, then runs whatever commands come back
// (the run queue) until the model settles.
func press(m *model, keys ...string) {
	for _, k := range keys {
		_, cmd := m.Update(keyMsg(k))
		for cmd != nil {
			msg := cmd()
			if msg == nil {
				break
			}
			_, cmd = m.Update(msg)
		}
	}
}

// fakeRun records which items the TUI asked to run and pretends each moved its paths.
func fakeRun(t *testing.T) *[]string {
	t.Helper()
	var ran []string
	executeFn = func(_ context.Context, it *Item) (string, map[string]string, error) {
		ran = append(ran, it.Title)
		landed := map[string]string{}
		for _, p := range it.Paths {
			landed[p] = home + "/.Trash/" + it.Title
		}
		if it.Action == ActTrash {
			return "moved to Trash", landed, nil
		}
		return "done", nil, nil
	}
	t.Cleanup(func() { executeFn = execute })
	return &ran
}

func TestNothingIsSelectedAfterAScan(t *testing.T) {
	m := fixtureModel()
	for _, it := range m.items {
		if it.Selected {
			t.Fatalf("%s was preselected", it.Title)
		}
	}
	ran := fakeRun(t)
	press(m, "enter")
	if m.phase != phBrowse || len(*ran) != 0 || !strings.Contains(m.flash, "nothing selected") {
		t.Fatalf("enter with nothing selected: phase %d, ran %v, flash %q", m.phase, *ran, m.flash)
	}
}

func TestSelectSafeSkipsRiskyRowsAndBranches(t *testing.T) {
	m := fixtureModel()
	press(m, "s")
	for _, it := range m.items {
		want := it.Risk == Safe && it.Action != ActNone && it.Cat != CatBranches
		if it.Selected != want {
			t.Errorf("%s: selected=%v after s, want %v", it.Title, it.Selected, want)
		}
	}
}

func TestReviewWaitsForTheScan(t *testing.T) {
	m := fixtureModel()
	m.scanDone = false
	m.byID[2].Selected = true
	press(m, "enter")
	if m.phase != phBrowse {
		t.Fatal("review opened before the scan finished")
	}
}

func TestNothingRunsUntilYAndNBacksOut(t *testing.T) {
	m := fixtureModel()
	ran := fakeRun(t)
	m.byID[2].Selected = true
	press(m, "enter")
	if m.phase != phConfirm || len(*ran) != 0 {
		t.Fatalf("enter should only open the review: phase %d, ran %v", m.phase, *ran)
	}
	press(m, "n")
	if m.phase != phBrowse || len(*ran) != 0 {
		t.Fatalf("n should go back without running: phase %d, ran %v", m.phase, *ran)
	}
}

func TestYIsRefusedUntilEveryReviewRowWasShown(t *testing.T) {
	home = t.TempDir()
	m := fixtureModel()
	home = t.TempDir()
	m.h = 14
	ran := fakeRun(t)
	for _, it := range m.items {
		if it.Action != ActNone {
			it.Selected = true
		}
	}
	press(m, "enter")
	_ = m.View()
	press(m, "y")
	if len(*ran) != 0 || m.phase != phConfirm {
		t.Fatalf("y ran %v before the hidden rows were shown", *ran)
	}
	press(m, "G")
	_ = m.View()
	press(m, "y")
	if len(*ran) != len(m.selected()) {
		t.Fatalf("after scrolling, y ran %v, want all %d", *ran, len(m.selected()))
	}
	if m.phase != phDone {
		t.Fatalf("run didn't finish: phase %d", m.phase)
	}
}

func TestDoneAsksToEmptyAndNKeepsTheTrash(t *testing.T) {
	home = t.TempDir()
	m := fixtureModel()
	home = t.TempDir()
	ran := fakeRun(t)
	m.byID[2].Selected = true
	press(m, "enter")
	_ = m.View()
	press(m, "y")
	if len(*ran) != 1 || m.phase != phDone {
		t.Fatalf("ran %v, phase %d", *ran, m.phase)
	}
	if m.emptyAsk != askNone {
		// The fake run's Trash path doesn't exist, so there is nothing pending to empty.
		t.Fatalf("asked to empty with nothing in the Trash")
	}
	m.emptyAsk, m.emptyN = askOpen, 1
	if !strings.Contains(m.View(), "Empty these 1 items from the Trash now?") {
		t.Fatal("done screen doesn't ask about emptying")
	}
	press(m, "q")
	if m.emptyAsk != askOpen {
		t.Fatal("q should not answer the empty question")
	}
	press(m, "n")
	if m.emptyAsk != askKept || !strings.Contains(m.View(), "stays in the Trash") {
		t.Fatalf("n should keep the Trash: state %d", m.emptyAsk)
	}
}

func TestCtrlCDuringARunStopsAfterTheItem(t *testing.T) {
	home = t.TempDir()
	m := fixtureModel()
	home = t.TempDir()
	m.byID[0].Selected, m.byID[2].Selected = true, true
	press(m, "enter")
	_ = m.View()
	_, cmd := m.Update(keyMsg("y"))
	if m.phase != phRun || cmd == nil {
		t.Fatalf("y should start the run: phase %d", m.phase)
	}
	press(m, "ctrl+c")
	if !m.stopping {
		t.Fatal("first ctrl+c should ask to stop after this item")
	}
}

func TestRowsPutLowRiskFirstWithinEachCategory(t *testing.T) {
	m := fixtureModel()
	m.apply(itemMsg{&Item{ID: 99, Cat: CatPackages, Title: "risky cache", Risk: Danger, Action: ActTrash, Estimate: 50 * GB, MinShow: -1}})
	m.apply(itemMsg{&Item{ID: 98, Cat: CatPackages, Title: "tiny safe cache", Risk: Safe, Action: ActTrash, Estimate: 2 * MB, MinShow: -1}})
	for _, mode := range []int{sortWorth, sortSize, sortStale} {
		m.sortBy = mode
		rows := m.rows()
		for i := 1; i < len(rows); i++ {
			if a, b := rows[i-1], rows[i]; a.Cat == b.Cat && a.Risk > b.Risk {
				t.Fatalf("sort %s: %q (%s) before %q (%s) in %s", sortNames[mode], a.Title, riskWords[a.Risk], b.Title, riskWords[b.Risk], catNames[a.Cat])
			}
		}
	}
}

// A worktree removed after the scan leaves only its git admin folder to move. The item is
// sized by the worktree, so counting it would claim space this run never freed.
func TestDoneCountsOnlyItemsWhoseSizedPathMoved(t *testing.T) {
	for name, landedIdx := range map[string]int{"worktree moved": 0, "only the admin folder moved": 1} {
		t.Run(name, func(t *testing.T) {
			home = t.TempDir()
			m := fixtureModel()
			home = t.TempDir()
			wt := m.byID[0]
			wt.Paths = append(wt.Paths, "/Users/me/code/webapp/.git/worktrees/old-experiment")
			wt.Selected = true
			executeFn = func(_ context.Context, it *Item) (string, map[string]string, error) {
				return "moved to Trash", map[string]string{it.Paths[landedIdx]: home + "/.Trash/x"}, nil
			}
			t.Cleanup(func() { executeFn = execute })
			press(m, "enter")
			_ = m.View()
			press(m, "y")
			if m.phase != phDone {
				t.Fatalf("run did not finish: phase %d", m.phase)
			}
			if counted := m.trashed > 0; counted != (landedIdx == 0) {
				t.Errorf("trashed = %s, counted = %v", human(m.trashed), counted)
			}
		})
	}
}
