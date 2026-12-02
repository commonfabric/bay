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

func TestRoundOutcomeKeepsCompletionAfterLateInterrupt(t *testing.T) {
	t.Parallel()
	empty := errors.New("review result is empty")
	for _, c := range []struct {
		name      string
		waitErr   error
		exitCode  int
		resultErr error
		want      error
	}{
		{"finished before the interrupt", errStop, 0, nil, nil},
		{"interrupted", errStop, 130, nil, errStop},
		{"interrupted with no result", errStop, 0, empty, errStop},
		{"finished", nil, 0, nil, nil},
		{"finished with no result", nil, 0, empty, empty},
	} {
		if got := roundOutcome("codex", c.waitErr, c.exitCode, c.resultErr); !errors.Is(got, c.want) || (c.want == nil && got != nil) {
			t.Errorf("%s: roundOutcome = %v, want %v", c.name, got, c.want)
		}
	}
}
