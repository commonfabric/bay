package headless

import (
	"context"
	"errors"
	"os/exec"
	"testing"
	"time"
)

func TestSuperviseCodexSignalsStopAlreadyRequestedAtLaunch(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "sleep", "30")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if err := requestStop(dir); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatal(err)
	}
	noOp := func() error { return nil }
	if err := superviseCodex(dir, cmd, nil, noOp, noOp); !errors.Is(err, errStop) {
		t.Fatalf("stop requested at launch with polling disabled returned %v", err)
	}
}

func TestSuperviseCodexKeepsCompletionWhenStopArrivesAfterExit(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "true")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	noOp := func() error { return nil }
	readEvents := func() error { return requestStop(dir) }
	if err := superviseCodex(dir, cmd, nil, noOp, readEvents); err != nil {
		t.Fatalf("stop requested after Codex exited changed its outcome: %v", err)
	}
}
