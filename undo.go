package main

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
)

func journals(kind string) []string {
	ps, _ := filepath.Glob(filepath.Join(stateDir(kind+"s"), "*.json"))
	sort.Strings(ps)
	return ps
}

func pickJournal(kind string, args []string) *journal {
	p := ""
	if len(args) > 0 {
		p = args[0]
	} else if js := journals(kind); len(js) > 0 {
		p = js[len(js)-1]
	}
	if p == "" {
		fmt.Fprintf(os.Stderr, "reclaim: no %ss in %s\n", kind, tilde(stateDir(kind+"s")))
		os.Exit(1)
	}
	j, err := loadJournal(p)
	if err != nil {
		fmt.Fprintln(os.Stderr, "reclaim:", err)
		os.Exit(1)
	}
	return j
}

func confirm(q string) bool {
	if !isTTY(os.Stdin) {
		fmt.Fprintln(os.Stderr, "reclaim: needs a terminal to confirm; nothing done")
		return false
	}
	fmt.Print(q + " " + sGreen.Render("y") + sDim.Render("/") + sRed.Render("N") + " ")
	line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	return strings.EqualFold(strings.TrimSpace(line), "y")
}

type undoStep struct {
	desc string
	do   func() error
}

// undoSteps lists what can be reversed, and what a tool deleted for good.
func undoSteps(j *journal) (steps []undoStep, cant []string) {
	type step = undoStep
	// Newest first: a branch deleted after its worktree is recreated before the worktree needs it.
	for i := len(j.Items) - 1; i >= 0; i-- {
		p := &j.Items[i]
		// A command killed mid-flight may have deleted before it was recorded as failed.
		// Replaying its restore is safe once its paths are gone: git refuses to recreate
		// a branch that still exists.
		restorable := p.Status == "ok"
		if p.Status == "failed" && p.Action == "run" && p.Restore != "" {
			restorable = true
			for _, path := range p.Paths {
				if exists(path) {
					restorable = false
				}
			}
		}
		if !restorable && len(p.Trashed) == 0 {
			continue
		}
		if r := p.Restore; restorable && r != "" && !strings.HasPrefix(r, "#") {
			// One step per line, so a group of branches restores branch by branch.
			for _, line := range strings.Split(r, "\n") {
				if line = strings.TrimSpace(line); line == "" || strings.HasPrefix(line, "#") {
					continue
				}
				steps = append(steps, step{"run " + strings.ReplaceAll(line, home, "~"), func() error {
					if out, err := exec.Command("/bin/sh", "-c", line).CombinedOutput(); err != nil {
						return fmt.Errorf("%s", lastLine(out))
					}
					return nil
				}})
			}
		} else if restorable && p.Action == "run" {
			hint := strings.TrimSpace(strings.TrimPrefix(r, "#"))
			if hint == "" {
				hint = "the tool deleted it permanently"
			}
			cant = append(cant, p.Title+": "+hint)
		}
		// A failed item can still have moved some paths before it failed.
		origs := make([]string, 0, len(p.Trashed))
		for orig := range p.Trashed {
			origs = append(origs, orig)
		}
		sort.Strings(origs)
		for _, orig := range origs {
			dest := p.Trashed[orig]
			if p.Emptied[orig] {
				cant = append(cant, tilde(orig)+": emptied from the Trash")
				continue
			}
			steps = append(steps, step{"put back " + tilde(orig), func() error {
				if exists(orig) {
					return fmt.Errorf("%s exists again; left the Trash copy at %s", tilde(orig), tilde(dest))
				}
				if !exists(dest) {
					return fmt.Errorf("no longer in the Trash (emptied?)")
				}
				if err := os.MkdirAll(filepath.Dir(orig), 0o755); err != nil {
					return err
				}
				return os.Rename(dest, orig)
			}})
		}
	}
	return steps, cant
}

// runUndo puts trashed paths back and replays restore lines from a run journal.
// What a tool deleted itself (git gc, brew cleanup, simctl) is listed as not reversible.
func runUndo(args []string) {
	j := pickJournal("run", args)
	steps, cant := undoSteps(j)
	fmt.Println(sLogo.Render("reclaim") + "  " + sBold.Render("undo run "+j.Created.Local().Format("Jan 2 15:04")) + sDim.Render("  "+tilde(j.path)))
	for _, s := range steps {
		fmt.Println("  " + sCyan.Render("↺") + " " + sText.Render(s.desc))
	}
	for _, c := range cant {
		fmt.Println("  " + sDim.Render("✗ can't undo "+c))
	}
	if len(steps) == 0 {
		fmt.Println(sDim.Render("  nothing reversible in this run"))
		return
	}
	if !confirm("\n  Undo these?") {
		return
	}
	ok := 0
	for _, s := range steps {
		if err := s.do(); err != nil {
			fmt.Println("  " + sRed.Render("✗ "+s.desc+": "+err.Error()))
			continue
		}
		ok++
		fmt.Println("  " + sGreen.Render("✓ ") + sText.Render(s.desc))
	}
	fmt.Println(sDim.Render(fmt.Sprintf("\n  %d of %d undone", ok, len(steps))))
}

const planMaxAge = 24 * time.Hour

// runApply executes a saved plan after re-checking it and asking again.
func runApply(args []string) {
	plan := pickJournal("plan", args)
	fmt.Println(sLogo.Render("reclaim") + "  " + sBold.Render("apply plan "+plan.Created.Local().Format("Jan 2 15:04")) + sDim.Render("  "+tilde(plan.path)))
	if age := time.Since(plan.Created); age > planMaxAge {
		fmt.Printf("  %s\n", sRed.Render(fmt.Sprintf("This plan is %s old. Paths and branches change, so scan again with reclaim instead.", dur(age.Seconds()))))
		os.Exit(1)
	}
	// A plan is a list of paths from an earlier scan: re-check each one now, drop what's gone,
	// and show today's size next to the planned one.
	var items []*Item
	var planned []planItem
	var total int64
	for _, p := range plan.Items {
		it := p.item()
		note := ""
		if it.Action == ActTrash {
			var live []string
			for _, path := range it.Paths {
				if exists(path) {
					live = append(live, path)
				}
			}
			if len(live) == 0 {
				fmt.Printf("  %s  %s  %s\n", sDim.Render("skip "), sText.Render(fit(p.Title, 40)), sDim.Render("already gone"))
				continue
			}
			it.Paths = live
			a := &acc{}
			newWalker().size(0, live, a)
			now := a.bytes.Load()
			note = human(now) + " now"
			if p.Frees > 0 && (now > p.Frees*11/10 || now < p.Frees*9/10) {
				note = sYellow.Render(fmt.Sprintf("%s now, planned %s", human(now), human(p.Frees)))
			}
		}
		items = append(items, it)
		planned = append(planned, p)
		total += p.Frees
		verb := sCyan.Render("trash")
		if it.Action == ActCommand {
			verb = sYellow.Render("run  ")
		}
		fmt.Printf("  %s  %s  %s %s\n", verb, riskTagPad(it.Risk), sText.Render(fit(p.Title, 40)), sDim.Render(note))
	}
	if len(items) == 0 {
		fmt.Println(sDim.Render("  nothing in this plan is left to do"))
		return
	}
	if !confirm(fmt.Sprintf("\n  Run %d items (≈ %s)?", len(items), human(total))) {
		return
	}
	run := newJournal("run", items, true)
	for i := range run.Items {
		run.Items[i].Frees = planned[i].Frees
	}
	if err := run.save(); err != nil {
		fmt.Fprintln(os.Stderr, "reclaim: can't write the run journal, nothing done:", err)
		os.Exit(1)
	}
	// ctrl+c reaches the running command too; reclaim stays alive to record what it moved.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	frames := spinner.MiniDot.Frames
	for i, it := range items {
		if ctx.Err() != nil {
			fmt.Println(sDim.Render(fmt.Sprintf("  stopped: %d items not run", len(items)-i)))
			break
		}
		done := make(chan struct{})
		var msg string
		var landed map[string]string
		var err error
		go func() { msg, landed, err = execute(ctx, it); close(done) }()
		t := time.NewTicker(80 * time.Millisecond)
	wait:
		for f := 0; ; f++ {
			select {
			case <-done:
				break wait
			case <-t.C:
				fmt.Printf("\r  %s %s", sAccent.Render(frames[f%len(frames)]), sText.Render(it.Title))
			}
		}
		t.Stop()
		jerr := run.record(i, msg, landed, err)
		if err != nil {
			fmt.Printf("\r\033[K  %s %s %s\n", sRed.Render("✗"), sText.Render(it.Title), sRed.Render(err.Error()))
		} else {
			fmt.Printf("\r\033[K  %s %s %s\n", sGreen.Render("✓"), sText.Render(it.Title), sDim.Render(msg))
		}
		if jerr != nil {
			fmt.Println("  " + sRed.Render("▲ journal not written, stopping. undo can't see this item: "+jerr.Error()+"; "+landedList(landed)))
			break
		}
	}
	_ = run.finish()
	fmt.Println(sDim.Render("\n  journal: "+tilde(run.path)+" · undo with ") + sAccent.Render("reclaim undo"))
}

func runHistory() {
	runs := journals("run")
	if len(runs) == 0 {
		fmt.Println(sDim.Render("no runs yet"))
		return
	}
	for _, p := range runs {
		j, err := loadJournal(p)
		if err != nil {
			continue
		}
		ok, fail, trashed := 0, 0, 0
		var freed int64
		for _, it := range j.Items {
			switch it.Status {
			case "ok":
				ok++
				freed += it.Frees
				trashed += len(it.Trashed)
			case "failed":
				fail++
				trashed += len(it.Trashed)
			}
		}
		fmt.Printf("  %s  %s  %s  %s\n", sText.Render(j.Created.Local().Format("Jan 02 15:04")),
			sGreen.Render(fmt.Sprintf("%3d ok", ok)), sRed.Render(fmt.Sprintf("%2d failed", fail)),
			sDim.Render(fmt.Sprintf("%s reclaimable · %d paths in Trash · %s", human(freed), trashed, tilde(p))))
	}
}
