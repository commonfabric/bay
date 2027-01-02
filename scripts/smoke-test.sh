#!/bin/bash
# Bay smoke test — exercises the core workflow in an isolated environment.
# Run from the bay repo root: ./scripts/smoke-test.sh
#
# Requires: tmux, go (bay must be built)
# Does NOT require: agents, editors, fzf
set -euo pipefail

echo "=== Bay Smoke Test ==="
echo ""

# Everything the test makes is in one folder. Its path is short, because the
# path of tmux's socket must be.
ROOT=$(mktemp -d /tmp/bay-smoke.XXXXXX)
# A tmux server of its own.
unset TMUX TMUX_PANE
export TMUX_TMPDIR="$ROOT/tmux"
mkdir "$TMUX_TMPDIR"
trap 'tmux kill-server 2>/dev/null || true; rm -rf "$ROOT"' EXIT

# Build bay, with the account's own Go caches
echo "Building bay..."
BAY="$ROOT/bay"
go build -o "$BAY" ./cmd/bay

# Isolated home, config, data and docket dirs
export HOME="$ROOT/home"
export XDG_CONFIG_HOME="$ROOT/config"
export XDG_DATA_HOME="$ROOT/data"
export DOCKET_STATE="$ROOT/docket"
mkdir "$HOME" "$XDG_CONFIG_HOME" "$XDG_DATA_HOME" "$DOCKET_STATE"
# Keep these commands from starting a monitor for the temporary data dir.
export BAY_NO_MONITOR_AUTOSTART=1

# Create a test git repo, with no remote
echo "Creating test repo..."
git init "$ROOT/bay-smoke-repo" --initial-branch main -q
cd "$ROOT/bay-smoke-repo"
git config user.name "Bay Smoke Test"
git config user.email "bay@example.test"
echo "hello" > README.md
git add . && git commit -m "init" -q

# has TEXT COMMAND... runs the command, prints what it prints, and fails
# unless it succeeds and prints the text.
has() {
    local text=$1 out
    shift
    if ! out=$("$@" 2>&1); then
        echo "$out"
        echo "FAIL: the command failed: $*"
        return 1
    fi
    echo "$out"
    if ! grep -qF -- "$text" <<<"$out"; then
        echo "FAIL: '$text' is not in the output of: $*"
        return 1
    fi
}

# 1. Zero-config: bay new with no config file
echo ""
echo "--- 1. Zero-config bay creation ---"
"$BAY" new smoke-bay --shell
WORKTREES="$ROOT/bay-smoke-repo-worktrees"
ID=$(ls "$WORKTREES" | grep '^b[0-9]')
# A bay is named on the command line by its dock and ID.
ID="bay-smoke-repo:${ID%%.*}"
echo "PASS: bay created"

# 2. Check it exists
echo ""
echo "--- 2. List bays ---"
has "smoke-bay" "$BAY" ls
echo "PASS: ls works"

# 3. Show bay details
echo ""
echo "--- 3. Bay show ---"
has "smoke-bay" "$BAY" show "$ID"
echo "PASS: bay show works"

# 4. Add a surface (shell split)
echo ""
echo "--- 4. Add a surface ---"
"$BAY" sf new shell shell-2 --split v --bay "${ID#*:}" --dock bay-smoke-repo
has "shell-2" "$BAY" tree
echo "PASS: surface added"

# 5. Describe bay
echo ""
echo "--- 5. Describe bay ---"
"$BAY" describe "$ID" "a smoke test bay"
has "a smoke test bay" "$BAY" show "$ID"
echo "PASS: bay describe works"

# 6. Rename bay
echo ""
echo "--- 6. Rename bay ---"
"$BAY" rename "$ID" renamed-bay
has "renamed-bay" "$BAY" ls
echo "PASS: bay rename works"

# 7. PWD context
echo ""
echo "--- 7. PWD ---"
(cd "$WORKTREES/${ID#*:}"* && has "${ID#*:}" "$BAY" pwd --json)
echo "PASS: pwd works"

# 8. Dock init
echo ""
echo "--- 8. Dock init ---"
"$BAY" dock init bay-smoke-repo
grep -q "bay agent-guide" "$WORKTREES/CLAUDE.md"
echo "PASS: agents are pointed at the guide"

# 9. Doctor. It exits with an error when this machine lacks something, such
# as an agent program, so only its output is checked.
echo ""
echo "--- 9. Doctor ---"
OUTPUT=$("$BAY" doctor 2>&1 || true)
echo "$OUTPUT"
grep -q "tmux" <<<"$OUTPUT"
echo "PASS: doctor runs"

# 10. Recovery, with the tmux server gone
echo ""
echo "--- 10. Recovery ---"
tmux kill-server
"$BAY" recover
tmux has-session -t bay-smoke-repo
echo "PASS: recover makes the session again"

# 11. Close bay
echo ""
echo "--- 11. Close bay ---"
"$BAY" close "$ID" --force
echo "PASS: bay close works"

# 12. Verify cleanup
echo ""
echo "--- 12. Verify cleanup ---"
OUTPUT=$("$BAY" ls 2>&1)
if grep -q "renamed-bay" <<<"$OUTPUT" || ls "$WORKTREES" | grep -q '^b[0-9]'; then
    echo "FAIL: bay still there after close"
    exit 1
fi
echo "PASS: bay removed"

echo ""
echo "=== All smoke tests passed ==="
