package headless

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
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

func TestInspectBaseAcceptsABareRepository(t *testing.T) {
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Env = append(withoutRepositoryEnv(os.Environ()), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_SYSTEM="+os.DevNull,
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.invalid", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.invalid")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s: %v", args, out, err)
		}
	}
	work, bare := filepath.Join(dir, "work"), filepath.Join(dir, "bare.git")
	run("init", "-q", "--template=", work)
	run("-C", work, "commit", "-q", "--allow-empty", "-m", "base")
	run("clone", "-q", "--bare", work, bare)
	base, err := inspectBase(bare)
	if err != nil || base.BaseCommit == "" || base.BaseDirty {
		t.Fatalf("bare repository base = %+v, %v", base, err)
	}
}

func TestRoundArgsCarryTheEffort(t *testing.T) {
	r := &Record{Role: Review, Model: "m", Effort: "high"}
	for program, want := range map[string]string{"codex": "-c model_reasoning_effort=high", "claude": "--effort high"} {
		a, err := programAdapter(program)
		if err != nil {
			t.Fatal(err)
		}
		args, err := a.startArgs(r)
		if err != nil || !strings.Contains(strings.Join(args, " "), want) {
			t.Errorf("%s args = %q, %v; want %q", program, args, err, want)
		}
	}
}
