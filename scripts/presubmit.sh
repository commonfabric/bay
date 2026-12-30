#!/usr/bin/env bash
# Local presubmit — mirrors .github/workflows/ci.yml.
# Runs automatically as a pre-push hook; skip with: git push --no-verify
set -euo pipefail

cd "$(git rev-parse --show-toplevel)"

echo "▸ build"
go build ./cmd/bay

echo "▸ gofmt"
unformatted=$(gofmt -l .)
if [ -n "$unformatted" ]; then
  echo "These files need gofmt:"
  echo "$unformatted"
  exit 1
fi

echo "▸ go vet"
go vet ./...

echo "▸ staticcheck"
if command -v staticcheck &>/dev/null; then
  staticcheck ./...
else
  echo "  (skipped — install with: go install honnef.co/go/tools/cmd/staticcheck@2026.1)"
fi

echo "▸ tests"
# A package's tests can take longer than go test's default 10 minutes on a
# busy machine; the limit here is for a whole package.
# The tests run with no tmux server named and with tmux's socket folder in a
# folder of their own, so that none of them can reach the server of the
# session that runs presubmit, or the default server of the account.
tmux_dir=$(mktemp -d)
trap 'rm -rf "$tmux_dir"' EXIT
env -u TMUX -u TMUX_PANE TMUX_TMPDIR="$tmux_dir" go test ./... -race -timeout=30m

echo "✓ presubmit passed"
