//go:build integration

// This test makes bays in a real tmux. It cannot reach the user's tmux, bay
// or docket: the first tmux on PATH is a script that adds a socket in the
// test's own folder to every command, and HOME and the folders bay and
// docket use are in that folder. git is a mock.

package cli

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/commonfabric/bay/internal/config"
	"github.com/commonfabric/bay/internal/engine"
	"github.com/commonfabric/bay/internal/git"
	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/manifest/manifesttest"
	"github.com/commonfabric/bay/internal/panes"
	"github.com/commonfabric/bay/internal/tmux"
)

// TestIntegration_AdoptingASessionAtOnce has commands of several engines
// make the first bays of a dock, sync, and recover it at the same time. The dock's
// session then has the ID that is recorded for the dock.
func TestIntegration_AdoptingASessionAtOnce(t *testing.T) {
	program, err := exec.LookPath("tmux")
	if err != nil {
		t.Skip("no tmux")
	}
	// A socket's path must be short, so the folder is not t.TempDir().
	dir, err := os.MkdirTemp("/tmp", "bayad-")
	if err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(dir, "s")
	t.Cleanup(func() {
		_ = exec.Command(program, "-S", socket, "kill-server").Run()
		_ = os.RemoveAll(dir)
	})
	if err := os.MkdirAll(filepath.Join(dir, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	script := fmt.Sprintf("#!/bin/sh\nexec %s -f /dev/null -S %s \"$@\"\n", program, socket)
	if err := os.WriteFile(filepath.Join(dir, "bin", "tmux"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	for k, v := range map[string]string{
		"PATH": filepath.Join(dir, "bin") + ":" + os.Getenv("PATH"), "HOME": filepath.Join(dir, "home"), "SHELL": "/bin/sh", "ENV": "",
		"TMUX": "", "TMUX_PANE": "", "TMUX_TMPDIR": dir, "XDG_DATA_HOME": filepath.Join(dir, "data"),
		"XDG_CONFIG_HOME": filepath.Join(dir, "config"), "DOCKET_STATE": filepath.Join(dir, "docket"),
	} {
		t.Setenv(k, v)
	}
	host := panes.Tmux(tmux.NewReal())
	if err := host.NewGroup("base"); err != nil {
		t.Fatal(err)
	}

	for round := range 6 {
		dock := fmt.Sprintf("dock%d", round)
		exists := round%2 == 0
		data := filepath.Join(dir, dock)
		repo := filepath.Join(data, "repo")
		if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(data, "manifest.json")
		mf := manifest.New()
		mf.Docks = []manifest.Dock{{Name: dock, Path: repo}}
		if err := manifesttest.Save(path, mf); err != nil {
			t.Fatal(err)
		}
		if exists {
			if err := host.NewGroup(dock); err != nil {
				t.Fatal(err)
			}
		}
		newEng := func() *engine.Engine {
			g := git.NewMock()
			g.SetGlobalIgnored(true)
			return engine.New(config.DefaultConfig(), filepath.Join(data, "config.toml"), path, filepath.Join(data, "archive.json"), host, g)
		}
		var wg sync.WaitGroup
		start := make(chan struct{})
		for i := range 8 {
			eng := newEng()
			wg.Go(func() {
				<-start
				if i >= 6 {
					if _, err := eng.DockRecover(dock); err != nil {
						t.Errorf("%s: DockRecover: %v", dock, err)
					}
				} else if i%3 == 2 {
					eng.SyncAll()
				} else if _, err := eng.BayNew(engine.BayNewOptions{Dock: dock, Shell: true}); err != nil {
					t.Errorf("%s: BayNew: %v", dock, err)
				}
			})
		}
		close(start)
		wg.Wait()
		m, err := newEng().LoadManifest()
		if err != nil {
			t.Fatal(err)
		}
		marker, err := host.Marker(panes.OnGroup(dock), panes.GroupIDMarker)
		if err != nil {
			t.Fatal(err)
		}
		if got := m.FindDock(dock).SessionID; got == "" || got != strings.TrimSpace(marker) {
			t.Errorf("session there before %v: recorded ID %q, session's ID %q", exists, got, marker)
		}
	}
}
