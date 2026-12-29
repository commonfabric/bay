package monitor

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/manifest/manifesttest"
	"github.com/commonfabric/bay/internal/panes"
	"github.com/commonfabric/bay/internal/tmux"
)

// silentTmux answers no question about a session while silent is set.
type silentTmux struct {
	*tmux.Mock
	silent bool
	// unreachable reports every session as missing and the server as not
	// answering, as real tmux does when it cannot be reached.
	unreachable bool
}

func (s *silentTmux) ServerRunning() (bool, error) {
	if s.unreachable {
		return false, errors.New("no answer")
	}
	return s.Mock.ServerRunning()
}

func (s *silentTmux) HasSession(name string) (bool, error) {
	if s.silent {
		return false, errors.New("no answer")
	}
	if s.unreachable {
		return false, nil
	}
	return s.Mock.HasSession(name)
}

// monitorOfDock returns a monitor, checking every second, whose manifest
// has the dock "work" with the session ID id, on a tmux server that has only
// a session of someone else's.
func monitorOfDock(t *testing.T, id string) (*Monitor, *silentTmux) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "bay")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	mf := manifest.New()
	mf.Docks = []manifest.Dock{{Name: "work", SessionID: id}}
	manifestPath := filepath.Join(dir, "manifest.json")
	manifesttest.Save(manifestPath, mf)
	patternsPath := filepath.Join(dir, "waiting-patterns.txt")
	if err := os.WriteFile(patternsPath, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	mock := &silentTmux{Mock: tmux.NewMock()}
	if err := mock.NewSession("someone-elses"); err != nil {
		t.Fatal(err)
	}
	return New(panes.Tmux(mock), manifestPath, patternsPath, filepath.Join(dir, "monitor.pid"), 1), mock
}

func startSession(t *testing.T, mock *silentTmux, id string) {
	t.Helper()
	if err := mock.NewSession("work"); err != nil {
		t.Fatal(err)
	}
	if id != "" {
		if err := mock.SetSessionOption("work", "@bay-session-id", id); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSessionsGone_AfterNoDockHasASessionForTheLimit(t *testing.T) {
	m, mock := monitorOfDock(t, "one")
	t0 := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	at := func(minutes int) bool { return m.sessionsGone(t0.Add(time.Duration(minutes) * time.Minute)) }

	if at(0) || at(9) {
		t.Fatal("gone before the limit")
	}
	if !at(10) {
		t.Fatal("not gone at the limit")
	}

	// The dock's session starts the time over.
	startSession(t, mock, "one")
	if at(11) || at(30) {
		t.Fatal("gone while the dock's session runs")
	}
	if err := mock.KillSession("work"); err != nil {
		t.Fatal(err)
	}
	if at(31) || at(40) {
		t.Fatal("gone before the limit after the session ended")
	}

	// A check that tmux does not answer decides nothing.
	mock.silent = true
	if at(60) {
		t.Fatal("gone when tmux did not answer")
	}
	mock.silent, mock.unreachable = false, true
	if at(61) {
		t.Fatal("gone when the server could not be reached")
	}
	mock.unreachable = false
	if !at(62) {
		t.Fatal("not gone a limit after the session ended")
	}
}

func TestSessionsGone_WhichSessionsCount(t *testing.T) {
	for _, tt := range []struct {
		name, recorded, live string
		want                 bool
	}{
		{"the recorded session", "one", "one", false},
		{"another session of the dock's name", "one", "two", true},
		{"a session without an ID", "one", "", true},
		{"a dock recorded without an ID", "", "", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			m, mock := monitorOfDock(t, tt.recorded)
			startSession(t, mock, tt.live)
			t0 := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
			m.sessionsGone(t0)
			if got := m.sessionsGone(t0.Add(NoSessionsLimit)); got != tt.want {
				t.Errorf("sessionsGone = %v, want %v", got, tt.want)
			}
		})
	}
}

// runUntil runs m, calls change once it runs, and returns what Run returns.
func runUntil(t *testing.T, m *Monitor, change func()) error {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- m.Run(ctx) }()
	time.Sleep(300 * time.Millisecond) // Run has looked at the folder
	change()
	select {
	case err := <-done:
		return err
	case <-time.After(5 * time.Second):
		t.Fatal("Run went on")
		return nil
	}
}

func TestRun_ReturnsWhenNoDockHasASession(t *testing.T) {
	old := NoSessionsLimit
	NoSessionsLimit = 0
	t.Cleanup(func() { NoSessionsLimit = old })
	m, _ := monitorOfDock(t, "one")
	if err := runUntil(t, m, func() {}); !errors.Is(err, ErrNoSessions) || !EndedItself(err) {
		t.Fatalf("Run = %v, want ErrNoSessions", err)
	}
}

func TestRun_ReturnsWhenTheDataFolderIsGone(t *testing.T) {
	for _, replaced := range []bool{false, true} {
		m, mock := monitorOfDock(t, "one")
		startSession(t, mock, "one")
		dir := m.dataFolder()
		err := runUntil(t, m, func() {
			// The old folder stays, renamed, so that a new one cannot be
			// given its inode number.
			if err := os.Rename(dir, dir+"-old"); err != nil {
				t.Error(err)
			}
			if replaced {
				if err := os.Mkdir(dir, 0o755); err != nil {
					t.Error(err)
				}
			}
		})
		if !errors.Is(err, ErrDataFolderGone) || !EndedItself(err) {
			t.Errorf("replaced %v: Run = %v, want ErrDataFolderGone", replaced, err)
		}
		if _, err := os.Stat(dir); !replaced && err == nil {
			t.Error("the monitor made the data folder again")
		}
	}
}
