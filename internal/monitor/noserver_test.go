package monitor

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/manifest/manifesttest"
	"github.com/commonfabric/bay/internal/panes"
	"github.com/commonfabric/bay/internal/tmux"
)

func TestRunArgs_PassesTheConfigFile(t *testing.T) {
	m := New(panes.Tmux(nil), "", "", "", 1)
	if got, want := m.RunArgs("/bin/bay"), []string{"/bin/bay", "monitor", "run"}; !slices.Equal(got, want) {
		t.Errorf("RunArgs without a config file = %q, want %q", got, want)
	}
	m.SetConfigFile("/trial/config.toml")
	want := []string{"/bin/bay", "--config", "/trial/config.toml", "monitor", "run"}
	if got := m.RunArgs("/bin/bay"); !slices.Equal(got, want) {
		t.Errorf("RunArgs = %q, want %q", got, want)
	}
}

func withNoServerLimit(t *testing.T, limit time.Duration) {
	t.Helper()
	old := NoServerLimit
	NoServerLimit = limit
	t.Cleanup(func() { NoServerLimit = old })
}

func TestServerGone_AfterTmuxReportsNoServerForTheLimit(t *testing.T) {
	withNoServerLimit(t, time.Minute)
	mock := tmux.NewMock()
	m := New(panes.Tmux(mock), "", "", "", 1)
	t0 := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)

	if m.serverGone(t0) {
		t.Fatal("gone at the first report of no server")
	}
	if m.serverGone(t0.Add(59 * time.Second)) {
		t.Fatal("gone before the limit")
	}
	if !m.serverGone(t0.Add(time.Minute)) {
		t.Fatal("not gone at the limit")
	}

	// A server that runs again starts the time over.
	if err := mock.NewSession("s"); err != nil {
		t.Fatal(err)
	}
	if m.serverGone(t0.Add(2 * time.Minute)) {
		t.Fatal("gone while the server runs")
	}
	if err := mock.KillSession("s"); err != nil {
		t.Fatal(err)
	}
	if m.serverGone(t0.Add(3 * time.Minute)) {
		t.Fatal("gone at the first report of no server after the server ran")
	}
	if !m.serverGone(t0.Add(4 * time.Minute)) {
		t.Fatal("not gone a limit after the server ended")
	}
}

func TestRun_ReturnsWhenTheServerIsGone(t *testing.T) {
	withNoServerLimit(t, 0)
	dir := t.TempDir()
	manifestPath := filepath.Join(dir, "manifest.json")
	manifesttest.Save(manifestPath, manifest.New())
	patternsPath := filepath.Join(dir, "waiting-patterns.txt")
	if err := os.WriteFile(patternsPath, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	m := New(panes.Tmux(tmux.NewMock()), manifestPath, patternsPath, filepath.Join(dir, "monitor.pid"), 1)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- m.Run(ctx) }()
	select {
	case err := <-done:
		if !errors.Is(err, ErrNoServer) {
			t.Fatalf("Run = %v, want ErrNoServer", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run went on with no tmux server")
	}
}

func TestRun_GoesOnWhileTheServerRuns(t *testing.T) {
	withNoServerLimit(t, 0)
	dir := t.TempDir()
	manifestPath := filepath.Join(dir, "manifest.json")
	manifesttest.Save(manifestPath, manifest.New())
	patternsPath := filepath.Join(dir, "waiting-patterns.txt")
	if err := os.WriteFile(patternsPath, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	mock := tmux.NewMock()
	if err := mock.NewSession("s"); err != nil {
		t.Fatal(err)
	}
	m := New(panes.Tmux(mock), manifestPath, patternsPath, filepath.Join(dir, "monitor.pid"), 1)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- m.Run(ctx) }()
	select {
	case err := <-done:
		t.Fatalf("Run returned %v while the server runs", err)
	case <-time.After(2500 * time.Millisecond):
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("Run after cancel = %v, want context.Canceled", err)
	}
}
