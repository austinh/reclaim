package main

import "time"

type Risk int

const (
	Safe Risk = iota
	Caution
	Danger
)

type Action int

const (
	ActTrash Action = iota
	ActCommand
	ActNone
)

type Category int

const (
	CatWorktrees Category = iota
	CatGit
	CatPackages
	CatBuild
	CatCaches
	CatDevTools
	CatLogs
	CatBranches
	CatBig
	numCats
)

var catNames = [numCats]string{
	"Git worktrees",
	"Git objects",
	"Package manager caches",
	"Build output & caches",
	"App & tool caches",
	"Dev tools",
	"Logs & Trash",
	"Git branches",
	"Big files & apps",
}

const (
	MB = int64(1_000_000)
	GB = 1000 * MB
)

type execState int

const (
	exPending execState = iota
	exRunning
	exOK
	exFail
)

// Item is one thing reclaim can clean. Trash items move Paths to the Trash, then run Cmds.
// Command items run Cmds and are measured through Paths when Measure is set, else Estimate.
type Item struct {
	ID       int
	Cat      Category
	Prio     int
	Title    string
	Sub      string
	Note     string
	Paths    []string
	Measure  bool
	Cmds     [][]string
	Dir      string
	Estimate int64
	Risk     Risk
	Action   Action
	Restore  string
	MinShow  int64
	Regen    string
	Active   time.Time

	acc    *acc
	sized  bool
	bytes  int64
	uniq   int64
	files  int64
	excl   int64
	exclUp int64
	denied int64
	newest int64
	ages   [len(ageEdges) + 1]int64
	shared []share
	pinned int64

	Selected bool
	ex       execState
	exMsg    string
}

type share struct {
	with  []int
	bytes int64
}

func (it *Item) Size() int64 {
	switch {
	case !it.Measure:
		return it.Estimate
	case it.sized:
		return it.bytes
	case it.acc != nil:
		return it.acc.bytes.Load()
	}
	return 0
}

func (it *Item) Scanning() bool { return it.Measure && !it.sized }

func (it *Item) Visible(all bool) bool {
	if it.MinShow < 0 {
		return true
	}
	if all {
		return it.Size() > 0
	}
	return it.Size() >= it.MinShow
}

func (it *Item) Frees(scanDone bool) int64 {
	switch {
	case !it.Measure:
		return max(it.Estimate, 0)
	case scanDone:
		return it.excl
	}
	return it.Size()
}

// LastUsed is the newest signal we trust: a file write inside the item, or git activity
// for repo items. atime is ignored because this volume doesn't update it on read.
func (it *Item) LastUsed() time.Time {
	var t time.Time
	if it.sized && it.newest > 0 {
		t = time.Unix(it.newest, 0)
	} else if it.acc != nil {
		if n := it.acc.newest.Load(); n > 0 {
			t = time.Unix(n, 0)
		}
	}
	if it.Active.After(t) {
		t = it.Active
	}
	return t
}

// ColdShare is the fraction of bytes last written more than 90 days ago.
func (it *Item) ColdShare() float64 {
	var tot, cold int64
	for i, b := range it.ages {
		tot += b
		if i >= 3 {
			cold += b
		}
	}
	if tot == 0 {
		return 0
	}
	return float64(cold) / float64(tot)
}

func (it *Item) trappedBytes() int64 {
	if it.acc == nil {
		return 0
	}
	return it.acc.trapped.Load()
}
