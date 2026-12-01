# reclaim

**Take your disk back.** reclaim finds what's using space on your Mac: package caches, build
output, old worktrees and branches, simulator runtimes, Docker leftovers, big downloads. It ranks
them by what removing each one actually frees, how long since it was used, and what it costs to get
back. Then it cleans only what you approve, and every run can be undone.

```bash
git clone https://github.com/austinh/reclaim.git ~/.local/share/reclaim/src && ~/.local/share/reclaim/src/install.sh
```

That's the whole install: it checks for Go and the Xcode command line tools, builds reclaim, puts
it in `~/.local/bin`, and offers to add that to your `PATH`. Run
`~/.local/share/reclaim/src/install.sh` again any time to update. Prefer to do it by hand? See
[Build it yourself](#build-it-yourself).

<p align="center"><img src="docs/screens/01-list.svg" alt="reclaim's first screen: a donut of the whole disk by category above a list of reclaimable items" width="900"></p>

<sub>Screenshots in this README are rendered from a made-up demo disk by the real screen code (see
[Regenerating the screenshots](#regenerating-the-screenshots)).</sub>


> Use at your own risk, see [LICENSE](LICENSE). reclaim asks before it changes anything and journals every run so it can be undone, but review what you approve.

## Contents

- [Install](#install)
  - [With the install script](#with-the-install-script)
  - [Build it yourself](#build-it-yourself)
- [Quick start](#quick-start)
- [Screens](#screens)
- [Keys](#keys)
- [Commands](#commands)
- [What it promises](#what-it-promises)
- [How it works](#how-it-works)
- [Files it writes](#files-it-writes)
- [Development](#development)

## Install

reclaim is a single Go binary for macOS. It uses cgo for two macOS APIs (`getattrlistbulk` and
CoreFoundation), so it builds from source on your Mac.

| You need | Check | Get it |
| --- | --- | --- |
| macOS on APFS | `diskutil info / \| grep APFS` | |
| Xcode command line tools (clang, for cgo) | `xcode-select -p` | `xcode-select --install` |
| Go 1.21 or newer (it fetches the 1.27 toolchain itself) | `go version` | `brew install go` |

### With the install script

```bash
git clone https://github.com/austinh/reclaim.git ~/.local/share/reclaim/src
~/.local/share/reclaim/src/install.sh
```

The script:

1. checks for macOS, the Xcode command line tools, git and Go, and says exactly what to install if
   something is missing
2. pulls the latest source (when run from `~/.local/share/reclaim/src`) or builds the checkout
   it's in (when run from your own clone)
3. builds with `CGO_ENABLED=1` and stamps the commit into `reclaim --version`
4. installs to `~/.local/bin/reclaim`
5. if that folder isn't on your `PATH`, asks before adding one line to `~/.zshrc`
   (`~/.bash_profile` for bash)

To update, run the script again. Options are environment variables:

| Variable | Default | What |
| --- | --- | --- |
| `INSTALL_DIR` | `~/.local/bin` | where the binary goes |
| `RECLAIM_SRC` | `~/.local/share/reclaim/src` | where the script clones and pulls |
| `RECLAIM_REPO` | `https://github.com/austinh/reclaim.git` | what it clones |

For example, `INSTALL_DIR=/usr/local/bin ~/.local/share/reclaim/src/install.sh`.
`install.sh --help` prints the same.

### Build it yourself

From a clone, the build is one `go build`:

```bash
git clone https://github.com/austinh/reclaim.git
cd reclaim
CGO_ENABLED=1 go build -trimpath -ldflags="-s -w -X main.commit=$(git rev-parse --short HEAD)" -o ~/.local/bin/reclaim .
```

- `CGO_ENABLED=1` is the default on a Mac with the Xcode tools; it's spelled out because reclaim
  won't build without cgo.
- `-trimpath -ldflags="-s -w"` makes a smaller binary without local paths in it.
- `-X main.commit=…` is optional. It makes `reclaim --version` print the commit, which helps when
  you report a bug.
- Drop `-o ~/.local/bin/reclaim` to build `./reclaim` in the repo instead, or use `go run .` to try
  it without installing.

Then make sure the folder is on your `PATH` and check it runs:

```bash
echo 'export PATH="$HOME/.local/bin:$PATH"' >> ~/.zshrc   # only if `command -v reclaim` finds nothing
reclaim --version
```

To update: `git pull`, then the same `go build`. To uninstall: move `~/.local/bin/reclaim` and
`~/.local/state/reclaim` to the Trash.

### Full Disk Access (optional)

macOS hides some folders (app sandboxes under `~/Library/Containers`, Mail, Messages, the contents
of `~/.Trash`) from terminal apps. Without access reclaim still works, but sizes under those folders
undercount and the header says how many folders it couldn't read. To fix it, add your terminal app
in **System Settings → Privacy & Security → Full Disk Access** and restart the terminal.

## Quick start

```bash
reclaim            # scan, pick, review, clean
```

1. Wait for the scan (about a minute for a few million files). Rows appear as they're measured.
2. Move with `↑` `↓`, press `space` on what you want gone, or `s` to select every low-risk row.
3. Press `enter` to review. Nothing happens until you press `y`.
4. When it's done, reclaim asks whether to empty what it just moved to the Trash.
5. Changed your mind? `reclaim undo` puts it back.

Just looking? `reclaim report` prints the same list and changes nothing. `reclaim account` shows
where every gigabyte on the disk went.

## Screens

### The list

Each row is one thing you could remove. The checkbox color is its risk tier: green is **low risk**
(comes back on its own: caches, build output, logs), yellow **needs a look** (costs a reinstall,
rebuild or review), red **your data** (files or uncommitted work). Inside each category low-risk
rows come first. The hint on the right is the one fact worth a glance: `frees X` when the row
shares blocks with other rows, or `idle 3mo` when nothing in it has been written for a while.

The donut at the top splits the whole disk by category, plus everything reclaim doesn't list and
free space. The slice for the cursor's category pops out and gets the `❯` in the legend. Short
terminals hide it.

The three lines under the list describe the row you're on: what it is, why it's here, and what
removing it does (frees how much, shared with what, last used when, how long to get it back).

### While it scans

Rows pop in once they pass their size threshold, each with a spinner until it's measured. You can
select and browse during the scan; review opens once it's done, so sizes include the hardlink and
clone math.

<img src="docs/screens/02-scanning.svg" alt="the list mid-scan with spinners on rows still being measured" width="900">

### Disk map

`tab` opens a map: the donut again, and below it a treemap of the selected category's items, sized
by bytes. `↑` `↓` pick a category, `enter` jumps to it in the list, `tab` goes back.

<img src="docs/screens/04-map.svg" alt="disk map with a donut by category and a treemap of build output" width="900">

### More keys

The footer shows four keys. `?` swaps the detail lines for the rest.

<img src="docs/screens/03-help.svg" alt="the list with the help pane open" width="900">

### Review

Risky rows are listed first. If the list is longer than the screen, `y` waits until you've scrolled
through every row. The summary splits what goes to the Trash from what a tool deletes for good.
`p` saves the list as a plan file instead of running it.

<img src="docs/screens/05-review.svg" alt="review screen listing eight items, risky ones first" width="900">

### Cleaning

<img src="docs/screens/06-cleaning.svg" alt="cleaning in progress, one item done and one running" width="900">

`ctrl+c` stops after the current item; a second `ctrl+c` kills a command that hangs.

### Done, and the Trash question

Moving something to the Trash doesn't free space until the Trash is emptied, so reclaim asks
whether to empty what this run moved. It only ever touches those items, never anything else in
your Trash.

<img src="docs/screens/07-done.svg" alt="done screen asking whether to empty this run's items from the Trash" width="900">

Saying yes deletes them and records how much space the disk actually got back next to the
prediction:

<img src="docs/screens/08-emptied.svg" alt="done screen after emptying, showing measured and predicted space" width="900">

### `reclaim report`

The same list as plain output, for a quick look or a pipe.

<img src="docs/screens/09-report.svg" alt="reclaim report output" width="900">

### `reclaim account`

Walks the entire Data volume and reconciles it with what APFS says is used: per-volume usage,
purgeable space, snapshots, shared blocks counted once, and the folders it couldn't read.

<img src="docs/screens/10-account.svg" alt="reclaim account output reconciling walked bytes with APFS usage" width="900">

### `reclaim apply`, `undo` and `history`

A saved plan runs only after it's re-checked and you confirm again. `undo` moves trashed paths back
by name and recreates deleted branches at their old commits.

<img src="docs/screens/12-apply-undo.svg" alt="apply a plan, undo it, and list history" width="900">

### `reclaim empty`

Empties a run's items from the Trash later, if you said no on the done screen.

<img src="docs/screens/13-empty.svg" alt="reclaim empty removing a run's items from the Trash" width="900">

## Keys

**List**

| Key | Does |
| --- | --- |
| `↑` `↓` or `k` `j` | move |
| `g` `G`, `pgup` `pgdn` | top, bottom, page |
| `space` (or `x`) | select or unselect the row |
| `s` | select every low-risk row (branches excluded; use `c`) |
| `c` | select or unselect the whole category |
| `n` | select none |
| `h` | show small rows and info-only rows |
| `o` | sort within each tier: worth, size, stalest |
| `tab` | disk map |
| `?` | more keys |
| `enter` | review the selection |
| `q`, `ctrl+c` | quit |

**Disk map:** `↑` `↓` pick a category, `enter` show it in the list, `tab` back to the list.

**Review:** `y` run, `n` or `esc` back, `p` save as a plan, `j` `k` `space` `G` scroll.

**Cleaning:** `ctrl+c` stops after the current item; again to kill it.

**Done:** `y` empty this run's items from the Trash, `n` keep them, `o` open the Trash in Finder,
`q` quit.

## Commands

| Command | What it does |
| --- | --- |
| `reclaim` | Scan, pick, review, clean. |
| `reclaim report` | Print what's reclaimable. Changes nothing. |
| `reclaim account` | Walk the whole Data volume and reconcile it with APFS's used space. |
| `reclaim undo [RUN]` | Put a run's trashed items back and recreate its deleted branches. Latest run by default. |
| `reclaim empty [RUN]` | Permanently remove a run's items from the Trash and measure what it freed. Latest run by default. |
| `reclaim apply [PLAN]` | Run a plan saved with `p` on the review screen. Refuses plans over a day old, skips paths that are gone, shows today's sizes, and asks again. |
| `reclaim history` | List past runs. |
| `reclaim time KEY -- CMD` | Run `CMD`, time it, and record it as the rebuild cost for `KEY`. |

| Flag | Does |
| --- | --- |
| `-a`, `--all` | Also show small and info-only rows (same as `h`). |
| `--roots DIRS` | Comma-separated folders whose child git repos are scanned. Default `~/code`. |
| `-h`, `--help` | Print help. |
| `-v`, `--version` | Print the version. |

`RUN` and `PLAN` are journal paths from `~/.local/state/reclaim/runs/` and `.../plans/`; leave them
out to use the latest.

**Examples**

```bash
reclaim --roots ~/code,~/work                       # scan repos in two folders
reclaim report --all | less -R                      # everything, including small rows
reclaim time install:pnpm:webapp -- pnpm install    # teach reclaim what reinstalling webapp costs
reclaim apply                                       # run the plan you saved with p
reclaim undo                                        # put the last run back
```

`reclaim time` keys are looked up most-specific first: `install:pnpm:webapp`, then `install:pnpm`.
Rebuild costs you haven't measured rank at half value and say so in the detail line.

<details>
<summary><code>reclaim --help</code></summary>

<img src="docs/screens/11-help-text.svg" alt="reclaim --help output" width="900">

</details>

## What it promises

- **Nothing is preselected**, and nothing runs until you press `y` on the review screen.
- **Paths go to the Trash** (`/usr/bin/trash`), never `rm`. The only permanent delete reclaim does
  itself is emptying a run's own items from the Trash, and only when you say yes. It only deletes
  paths that run's journal recorded inside a Trash folder.
- **Tool-native cleanups are labelled.** Rows removed by `git branch -D`, `git gc`,
  `brew cleanup`, `xcrun simctl` or `docker system prune` say "deleted by …" in the detail line and
  "delete" on the review screen.
- **Every run writes a journal first.** `reclaim undo` moves trashed paths back by name and
  replays restore lines. Worktree admin folders go to the Trash with the worktree instead of being
  pruned, so a removed worktree comes back whole.
- **Undo survives `git gc`.** Deleted branches and worktrees keep their commits under
  `refs/reclaim/<scan>/`. Keep-refs older than 30 days show up as a row you can clear.
- **Branches can't be deleted after they move.** Each delete is guarded by a check that fails if
  the branch tip changed since the scan.

## How it works

### Sizes

- One `getattrlistbulk` call per directory reads allocated size, link count, inode, mtime and
  extent flags. On real trees this is 3 to 20 times faster than `du` and agrees with it to the byte.
- APFS private size (`ATTR_CMNEXT_PRIVATESIZE`), clone id and clone refcount are asked per file
  for anything flagged as sharing blocks or 256 KiB and up. `EF_MAY_SHARE_BLOCKS` misses old clones
  (Xcode, simulator assets), and asking for private size on every file triples the walk. Smaller
  unflagged files are assumed private; `reclaim account` prints their total.
- **Hardlinks** free only when a selection holds every link. Yarn's `hardlinks-global` store and a
  project's `node_modules` free their shared bytes only when both are selected.
- **Clone families** are shown as a range, like `0–4.2 GB`: an edited copy elsewhere can still hold
  the shared blocks, and APFS doesn't say which files share which blocks.
- Folders it can't read are counted and shown, because sizes under them come out low.

### Ranking

Within each category, low-risk rows come first. Inside a tier, `o` picks the order:

- **worth** (default): bytes freed × staleness × cost to get back.
- **size**: biggest first.
- **stalest**: longest since last use first.

Last use is the newest file write or git activity. atime is ignored, because reads don't update it
on this volume. Cost to get back is the bytes divided by a measured download rate (a timed public
npm tarball, cached for a day) or a rebuild time recorded with `reclaim time`.

### What it looks at

Cache locations come from each tool where it can say: `npm config get cache`, `pnpm store path`,
`bun pm cache`, `uv cache dir`, `pip3 cache dir`, `brew --cache`, `go env`, `conda info`,
`.yarnrc.yml` and `.bazelrc`. Documented defaults are the fallback. It also scans:

- gitignored build output (`node_modules`, `.next`, `.venv`, `dist`, `.tsbuild`, …) in repos under
  `--roots`
- the unused parts of Yarn's cache and store: cache zips that no `yarn.lock` in a checkout under
  `--roots` resolves to (old version bumps pile up there), and store files that no `node_modules`
  hardlinks any more. These rows sit inside the whole-folder Yarn rows, so the category total
  counts their bytes twice. Pick the part or the whole, not both.
- git worktrees, merged branches and branches whose remote is gone, loose git objects
- Xcode DerivedData, device support files and older simulator runtimes
- Bazel output bases and caches, Docker unused data, Homebrew old versions, unused nvm Node versions
- app caches in `~/Library/Caches` and `~/.cache`, logs
- Downloads over 500 MB and apps over 2 GB

launchd jobs whose scripts or logs point inside an item are named in its note, so you know when
something will just write it again.

## Files it writes

Everything lives under `~/.local/state/reclaim/`:

| Path | What |
| --- | --- |
| `runs/<time>.json` | One journal per run: the plan, each result, where every path landed in the Trash, restore lines, and the measured space after emptying. `reclaim undo`, `empty` and `history` read these. |
| `plans/<time>.json` | Plans saved with `p`, for `reclaim apply`. |
| `costs.json` | Measured download rate and rebuild times from `reclaim time`. |
| `emptying/` | Short-lived staging for emptying. macOS won't let a terminal app open `~/.Trash`, so items are moved out by name and deleted here. |

## Development

```bash
go vet ./...
go test ./...
```

Some tests touch real things, so they only run when asked:

| Env var | Test | What it does |
| --- | --- | --- |
| `RECLAIM_SANDBOX=1` | `PredictedFrees`, `TrashThenEmpty` | Creates a throwaway APFS sparse image, seeds hardlinks and clones, and checks predicted frees against the real `statfs` change. |
| `RECLAIM_TRASH_TEST=1` | `TrashAndPutBack`, `EmptyWorksOnTheProtectedTrash` | Moves a temp file through your real Trash and back, and empties a temp folder through the protected `~/.Trash`. |
| `RECLAIM_BENCH=dir1,dir2` | `BenchAgainstDu` | Times the walker against `du -sk` on those folders and checks they agree on bytes. |
| `RECLAIM_DOCS=1` | `DocsScreens` | Regenerates the screenshots in `docs/screens/`. |

Snapshot tests pin each screen (`testdata/*.golden`). After an intended screen change, update them
with `go test -run Screen ./... -update` and read the diff.

### Regenerating the screenshots

The screenshots come from `docs_test.go`: a made-up disk (`demoModel`) rendered through the real
`View` code in true color, then turned into SVG terminal windows. Braille dots and block characters
are drawn as shapes so they look right in any font.

```bash
RECLAIM_DOCS=1 go test -run DocsScreens ./...
```

The `apply`, `undo` and `empty` screenshots are captured from the real commands run against a
throwaway `HOME` with a fake repo, then converted with
`RECLAIM_DOCS_ANSI=<dir of .ansi captures> RECLAIM_DOCS=1 go test -run DocsScreens ./...`
(the first line of each `.ansi` file is the window title).

### Evidence

Measured on a real Mac, Nov 2026:

| Check | Result |
| --- | --- |
| Sandbox APFS image: hardlinks, full, partial and diverged clones | hardlink cases exact within 16 KB on 52 MB; every clone case's measured free is inside the predicted range |
| Sandbox: real `/usr/bin/trash`, then empty from the journal | predicted 52.4 MB, `statfs` gained 52.4 MB |
| 25 random hardlink graphs, every selection vs a brute-force inode count | exact |
| Walker vs `du -sk` | bytes equal on all trees; 3.1× faster on a 1.1M-file repo, 19.6× on `~/.yarn`, 3.1× on `/Applications` |
| Keyboard tests through the real `Update` | nothing preselected, no review before the scan ends, nothing runs before `y`, `y` refused until every row was shown, `n` keeps the Trash; the review-gate test fails when the gate is removed |
