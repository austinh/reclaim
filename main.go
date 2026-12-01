package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"
)

const version = "0.1.0"

// commit is set at build time (-ldflags "-X main.commit=…") so bug reports name the build.
var commit = ""

const usage = `reclaim: take your disk back. Finds what's using space on this Mac, ranks it,
and cleans only what you approve.

Usage:
  reclaim                 scan, pick, review, clean
  reclaim report          print what's reclaimable; changes nothing
  reclaim account         reconcile the whole Data volume with APFS's used space
  reclaim undo [RUN]      put a run's trashed items back and recreate deleted branches
  reclaim empty [RUN]     permanently remove a run's items from the Trash, then measure the gain
  reclaim apply [PLAN]    run a plan saved with p on the review screen (asks again)
  reclaim history         list past runs
  reclaim time KEY -- CMD time CMD and record it as the rebuild cost for KEY

Flags:
  -a, --all               also show small and info-only rows (same as h)
  --roots DIRS            comma-separated dirs whose child git repos are scanned (default ~/code)
  -h, --help              this help
  -v, --version           print the version

Nothing is selected by default and nothing runs until you press y on the review screen.
Paths go to the Trash. Rows a tool removes itself (git branch -D, git gc, brew cleanup,
xcrun simctl, docker system prune) are marked "delete" on the review screen. Every run
writes a journal to ~/.local/state/reclaim/runs first, which reclaim undo replays.

Keys:  space select   enter review   tab disk map   ? more keys   q quit
       s select low risk   c toggle category   n none   h small rows   o sort   p save plan
`

func main() {
	home, _ = os.UserHomeDir()
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "undo":
			runUndo(os.Args[2:])
			return
		case "empty":
			runEmpty(os.Args[2:])
			return
		case "apply":
			runApply(os.Args[2:])
			return
		case "history":
			runHistory()
			return
		case "time":
			runTime(os.Args[2:])
			return
		}
	}
	report, account, all := false, false, false
	roots := []string{filepath.Join(home, "code")}
	args := os.Args[1:]
	for i := 0; i < len(args); i++ {
		switch a := args[i]; a {
		case "report", "--report", "-r":
			report = true
		case "account":
			account = true
		case "--all", "-a":
			all = true
		case "--roots":
			i++
			if i >= len(args) {
				fmt.Fprint(os.Stderr, "reclaim: --roots needs a value\n\n"+usage)
				os.Exit(2)
			}
			roots = nil
			for _, r := range strings.Split(args[i], ",") {
				if strings.HasPrefix(r, "~/") {
					r = filepath.Join(home, r[2:])
				}
				roots = append(roots, r)
			}
		case "-h", "--help", "help":
			fmt.Print(usage)
			return
		case "-v", "--version":
			if commit != "" {
				fmt.Println("reclaim " + version + " (" + commit + ")")
			} else {
				fmt.Println("reclaim " + version)
			}
			return
		default:
			fmt.Fprintf(os.Stderr, "reclaim: unknown argument %q\n\n%s", a, usage)
			os.Exit(2)
		}
	}

	if account {
		runAccount()
		return
	}
	sc := newScanner(roots)
	if report {
		runReport(sc, all)
		return
	}
	m := newModel(sc)
	m.showAll = all
	p := tea.NewProgram(m, tea.WithAltScreen())
	sc.send = p.Send
	go sc.Run(allSources)
	if _, err := p.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "reclaim:", err)
		os.Exit(1)
	}
	if m.phase == phDone {
		fmt.Print(m.summary(true))
	}
}

func runReport(sc *Scanner, all bool) {
	m := newModel(sc)
	m.showAll = all
	m.w = termWidth()
	var mu sync.Mutex
	sc.send = func(msg tea.Msg) { mu.Lock(); m.apply(msg); mu.Unlock() }
	done := make(chan struct{})
	go func() { sc.Run(allSources); close(done) }()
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
			mu.Lock()
			defer mu.Unlock()
			fmt.Println(m.header())
			fmt.Println()
			lines, _ := m.list(m.rows(), -1, true)
			fmt.Println(strings.Join(lines, "\n"))
			fmt.Println()
			fmt.Println(m.reportTotals())
			return
		case <-t.C:
			if tty {
				fmt.Fprintf(os.Stderr, "\r\033[K%s %s", sAccent.Render(frames[i%len(frames)]),
					sDim.Render(fmt.Sprintf("scanning · %s files · sources %d/%d", count(sc.w.files.Load()), sc.srcDone.Load(), sc.srcTotal)))
			}
		}
	}
}

func (m *model) reportTotals() string {
	return "  " + sDim.Render("reclaimable: ") + m.riskTotals() + "\n  " +
		sDim.Render("run ") + sAccent.Render("reclaim") + sDim.Render(" to pick items and clean them")
}
