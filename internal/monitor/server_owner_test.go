package monitor

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/manifest/manifesttest"
	"github.com/commonfabric/bay/internal/panes"
	"github.com/commonfabric/bay/internal/tmux"
)

// dataOf makes the data folder of a home, with a record of the dock "work"
// that has the session ID id, and returns the folder.
func dataOf(t *testing.T, home, id string) string {
	t.Helper()
	dir := filepath.Join(home, ".local", "share", "bay")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	mf := manifest.New()
	mf.Docks = []manifest.Dock{{Name: "work", SessionID: id}}
	manifesttest.Save(filepath.Join(dir, "manifest.json"), mf)
	return dir
}

// monitorIn returns a monitor of the data folder dir on mock.
func monitorIn(t *testing.T, dir string, mock tmux.Interface) *Monitor {
	t.Helper()
	patterns := filepath.Join(t.TempDir(), "waiting-patterns.txt")
	if err := os.WriteFile(patterns, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	return New(panes.Tmux(mock), filepath.Join(dir, "manifest.json"), patterns, filepath.Join(dir, "monitor.pid"), 1)
}

func TestCheckOwner(t *testing.T) {
	for _, tt := range []struct {
		name string
		// serverID is the session ID that the server's own data has for
		// the dock; "none" makes no data there.
		serverID string
		live     string // the ID of the session that runs
		own      bool   // the monitor uses the server's data
		noEnv    bool   // the server has neither variable
		want     bool   // refused
	}{
		{name: "the server's own data", serverID: "one", live: "one", own: true},
		{name: "a private home, or a copy of the data", serverID: "one", live: "one", want: true},
		{name: "a server without the other data's sessions", serverID: "one", live: "two"},
		{name: "no data in the server's home", serverID: "none", live: "one"},
		{name: "a server without HOME", serverID: "one", live: "one", noEnv: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			serverHome := t.TempDir()
			mock := &silentTmux{Mock: tmux.NewMock()}
			if !tt.noEnv {
				mock.ServerEnv = map[string]string{"HOME": serverHome}
			}
			startSession(t, mock, tt.live)
			// The monitor's data names the same dock and session ID.
			dir := dataOf(t, t.TempDir(), "one")
			if tt.serverID != "none" {
				if server := dataOf(t, serverHome, tt.serverID); tt.own {
					dir = server
				}
			}
			err := monitorIn(t, dir, mock).CheckOwner()
			if ofOtherOwner(err) != tt.want || (!tt.want && err != nil) {
				t.Errorf("CheckOwner = %v, want refused %v", err, tt.want)
			}
		})
	}
}

func TestCheckOwner_XDGDataHomeAndLinks(t *testing.T) {
	home, link := t.TempDir(), filepath.Join(t.TempDir(), "link")
	dir := dataOf(t, home, "one")
	if err := os.Symlink(filepath.Dir(dir), link); err != nil {
		t.Fatal(err)
	}
	mock := &silentTmux{Mock: tmux.NewMock()}
	mock.ServerEnv = map[string]string{"HOME": t.TempDir(), "XDG_DATA_HOME": link}
	startSession(t, mock, "one")
	if err := monitorIn(t, dir, mock).CheckOwner(); err != nil {
		t.Errorf("the same folder by a link: %v", err)
	}
	if err := monitorIn(t, dataOf(t, t.TempDir(), "one"), mock).CheckOwner(); !ofOtherOwner(err) {
		t.Errorf("another folder: %v, want an OtherOwnerError", err)
	}
}

func TestCheckOwner_NotKnown(t *testing.T) {
	home := t.TempDir()
	other := dataOf(t, home, "one")
	mock := &silentTmux{Mock: tmux.NewMock()}
	mock.ServerEnv = map[string]string{"HOME": home}
	startSession(t, mock, "one")
	m := monitorIn(t, dataOf(t, t.TempDir(), "one"), mock)

	mock.silent = true
	if err := m.CheckOwner(); err == nil || ofOtherOwner(err) {
		t.Errorf("tmux does not answer: %v, want another error", err)
	}
	mock.silent = false
	if err := os.WriteFile(filepath.Join(other, "manifest.json"), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := m.CheckOwner(); err == nil || ofOtherOwner(err) {
		t.Errorf("the other record cannot be read: %v, want another error", err)
	}
}

func TestStart_RefusesTheServerOfOtherData(t *testing.T) {
	home := t.TempDir()
	dataOf(t, home, "one")
	mock := &silentTmux{Mock: tmux.NewMock()}
	mock.ServerEnv = map[string]string{"HOME": home}
	startSession(t, mock, "one")
	old := executable
	executable = func() (string, error) {
		t.Error("Start went on to start a program")
		return "", errors.New("not in this test")
	}
	t.Cleanup(func() { executable = old })
	m := monitorIn(t, dataOf(t, t.TempDir(), "one"), mock)
	if err := m.Start(); !ofOtherOwner(err) {
		t.Errorf("Start = %v, want an OtherOwnerError", err)
	}
	if err := m.Run(context.Background()); !ofOtherOwner(err) || !EndedItself(err) {
		t.Errorf("Run = %v, want an OtherOwnerError", err)
	}
}

// TestRun_EndsWhenTheServerGetsOtherBays starts a monitor before the other
// data has a record of the session. The mock is not changed while Run reads
// it.
func TestRun_EndsWhenTheServerGetsOtherBays(t *testing.T) {
	home := t.TempDir()
	mock := &silentTmux{Mock: tmux.NewMock()}
	mock.ServerEnv = map[string]string{"HOME": home}
	startSession(t, mock, "one")
	m := monitorIn(t, dataOf(t, t.TempDir(), "one"), mock)
	if err := runUntil(t, m, func() { dataOf(t, home, "one") }); !ofOtherOwner(err) {
		t.Fatalf("Run = %v, want an OtherOwnerError", err)
	}
}
