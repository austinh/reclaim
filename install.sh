#!/usr/bin/env bash
# Builds reclaim from source and puts it on your PATH. Safe to re-run: it updates and rebuilds.
#
#   ./install.sh            from a clone: builds that checkout
#   bash install.sh         anywhere else: clones (or updates) the repo into ~/.local/share/reclaim/src
#
# Environment:
#   INSTALL_DIR    where the binary goes         (default ~/.local/bin)
#   RECLAIM_SRC    where a standalone run clones (default ~/.local/share/reclaim/src)
#   RECLAIM_REPO   what it clones                (default https://github.com/austinh/reclaim.git)
set -euo pipefail

repo="${RECLAIM_REPO:-https://github.com/austinh/reclaim.git}"
install_dir="${INSTALL_DIR:-$HOME/.local/bin}"
src_default="${RECLAIM_SRC:-$HOME/.local/share/reclaim/src}"

if [ -t 1 ]; then
	B=$'\033[1m' G=$'\033[32m' R=$'\033[31m' Y=$'\033[33m' D=$'\033[2m' P=$'\033[35m' N=$'\033[0m'
else
	B='' G='' R='' Y='' D='' P='' N=''
fi
ok()   { printf '  %s✓%s %s\n' "$G" "$N" "$*"; }
step() { printf '%s›%s %s\n' "$P" "$N" "$*"; }
note() { printf '  %s%s%s\n' "$D" "$*" "$N"; }
fail() { printf '  %s✗%s %s\n' "$R" "$N" "$1" >&2; [ -n "${2:-}" ] && printf '    %s\n' "$2" >&2; exit 1; }

case "${1:-}" in
-h | --help)
	sed -n '2,10p' "$0" | sed 's/^# \{0,1\}//'
	exit 0
	;;
esac

printf '%s reclaim %s installer\n\n' "$B" "$N"

step "Checking what the build needs"
[ "$(uname -s)" = Darwin ] || fail "reclaim only runs on macOS (it reads APFS metadata)."
ok "macOS $(sw_vers -productVersion) on $(uname -m)"

if ! xcode-select -p >/dev/null 2>&1 || ! command -v clang >/dev/null 2>&1; then
	fail "The Xcode command line tools are missing. reclaim needs clang to build." \
		"Run: xcode-select --install   then run this script again."
fi
ok "Xcode command line tools ($(xcode-select -p))"

command -v git >/dev/null 2>&1 || fail "git isn't installed." "Run: xcode-select --install"
ok "git $(git --version | awk '{print $3}')"

if ! command -v go >/dev/null 2>&1; then
	fail "Go isn't installed." "Run: brew install go   (or get it from https://go.dev/dl), then run this script again."
fi
gover=$(go env GOVERSION)
minor=$(printf '%s' "$gover" | sed -E 's/^go1\.([0-9]+).*/\1/')
case "$minor" in
'' | *[!0-9]*) fail "Couldn't read the Go version ($gover)." ;;
esac
if [ "$minor" -lt 21 ]; then
	fail "$gover is too old." "reclaim needs Go 1.21 or newer, which then fetches the toolchain it was written for. Run: brew upgrade go"
fi
ok "$gover"

step "Getting the source"
here=""
if [ -n "${BASH_SOURCE[0]:-}" ] && [ -f "${BASH_SOURCE[0]}" ]; then
	here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
fi
default_real=""
[ -d "$src_default" ] && default_real=$(cd "$src_default" && pwd)
if [ -n "$here" ] && [ "$here" != "$default_real" ] && [ -f "$here/go.mod" ] && grep -q '^module reclaim$' "$here/go.mod"; then
	# A checkout of your own: build what's there, don't pull over your work.
	src="$here"
	ok "building this checkout: $src"
elif [ -d "$src_default/.git" ]; then
	src="$src_default"
	git -C "$src" pull --ff-only --quiet ||
		fail "Couldn't update $src." "It may have local changes. Commit or stash them, or set RECLAIM_SRC to another folder."
	ok "updated $src"
else
	src="$src_default"
	mkdir -p "$(dirname "$src")"
	git clone --quiet "$repo" "$src" ||
		fail "Couldn't clone $repo." "Check your network connection and that git can reach github.com."
	ok "cloned into $src"
fi
commit=$(git -C "$src" rev-parse --short HEAD 2>/dev/null || echo unknown)

step "Building"
note "the first build downloads the Go toolchain and modules, so it can take a minute"
mkdir -p "$install_dir"
tmp=$(mktemp -d)
if ! (cd "$src" && CGO_ENABLED=1 go build -trimpath -ldflags="-s -w -X main.commit=$commit" -o "$tmp/reclaim" .); then
	fail "The build failed (see the errors above)." "Ask in the reclaim repo's issues, with the output, macOS version and $gover."
fi
mv -f "$tmp/reclaim" "$install_dir/reclaim"
rmdir "$tmp"
ok "$("$install_dir/reclaim" --version) → $install_dir/reclaim"

step "Checking your PATH"
case ":$PATH:" in
*":$install_dir:"*)
	ok "$install_dir is on your PATH"
	;;
*)
	rc="$HOME/.zshrc"
	case "${SHELL:-}" in */bash) rc="$HOME/.bash_profile" ;; esac
	line="export PATH=\"$install_dir:\$PATH\""
	printf '  %s!%s %s isn'"'"'t on your PATH yet.\n' "$Y" "$N" "$install_dir"
	answer=n
	if [ -t 0 ] && [ -t 1 ]; then
		read -r -p "    Add it to $rc? [y/N] " answer || answer=n
	fi
	case "$answer" in
	[yY]*)
		if grep -qsF "$line" "$rc"; then
			ok "already in $rc"
		else
			printf '\n# reclaim\n%s\n' "$line" >>"$rc"
			ok "added to $rc"
		fi
		note "open a new terminal, or run: source $rc"
		;;
	*)
		note "add it yourself: echo '$line' >> $rc"
		;;
	esac
	;;
esac

printf '\n%sDone.%s Run %sreclaim%s to scan, or %sreclaim report%s for a read-only look.\n' "$B" "$N" "$B" "$N" "$B" "$N"
note "For full sizes, give your terminal Full Disk Access: System Settings → Privacy & Security → Full Disk Access."
note "To update later, run this script again."
