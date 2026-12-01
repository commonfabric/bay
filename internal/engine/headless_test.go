package engine

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/config"
	"github.com/commonfabric/bay/internal/headless"
	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/tmux"
	"golang.org/x/sys/unix"
)

func TestSurfaceNamesRespectOpenHeadlessAgents(t *testing.T) {
	eng, dir := testEngine(t)
	if err := eng.Tmux.NewSession("labs"); err != nil {
		t.Fatal(err)
	}
	bayDir := filepath.Join(dir, "work")
	if err := os.Mkdir(bayDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := eng.withManifest(func(m *manifest.Manifest) error {
		return m.FindDock("labs").AddBay(manifest.Bay{
			ID: "b1010", Path: bayDir, Type: manifest.BayTypeExternal,
			Surfaces: []manifest.Surface{{ID: 1, Name: "current", Type: manifest.SurfaceTypeShell}},
		})
	}); err != nil {
		t.Fatal(err)
	}
	data := `{"agents":[{"number":1,"name":"review","dock":"labs","bay_id":"b1010","state":"open","rounds":[{"state":"done"}]},{"number":2,"name":"current-2","dock":"labs","bay_id":"b1010","state":"open","rounds":[{"state":"done"}]}]}`
	if err := os.WriteFile(filepath.Join(dir, "headless.json"), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ requested, want string }{{"review", "review-2"}, {"current", "current-3"}} {
		if err := eng.SurfaceAdd(SurfaceAddOptions{DockName: "labs", BayName: "b1010", Name: tc.requested, Type: manifest.SurfaceTypeShell}); err != nil {
			t.Fatalf("add %s: %v", tc.requested, err)
		}
		bay, err := eng.BayShow("labs", "b1010")
		if err != nil {
			t.Fatal(err)
		}
		if got := bay.Surfaces[len(bay.Surfaces)-1].Name; got != tc.want {
			t.Errorf("added surface %q, want %q", got, tc.want)
		}
	}
	if err := eng.SurfaceRename("labs", "b1010", "current", "review"); err == nil || !strings.Contains(err.Error(), "open headless agent") {
		t.Fatalf("rename = %v", err)
	}
	store := headless.NewStore(eng.manifestPath)
	if err := store.End("labs", "b1010", "review"); err != nil {
		t.Fatal(err)
	}
	if err := eng.SurfaceRename("labs", "b1010", "current", "review"); err != nil {
		t.Fatal(err)
	}
	if err := store.Reopen("labs", "b1010", "review"); err == nil || !strings.Contains(err.Error(), "in use by a surface") {
		t.Fatalf("reopen = %v", err)
	}
}

func TestBayNewDoesNotReadHeadlessStore(t *testing.T) {
	for _, mode := range []string{"missing", "unreadable", "corrupt"} {
		t.Run(mode, func(t *testing.T) {
			eng, dir := testEngine(t)
			path := filepath.Join(dir, "headless.json")
			switch mode {
			case "unreadable":
				if err := os.Mkdir(path, 0o700); err != nil {
					t.Fatal(err)
				}
			case "corrupt":
				if err := os.WriteFile(path, []byte(`{"agents":`), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			work := filepath.Join(dir, "work")
			if err := os.Mkdir(work, 0o700); err != nil {
				t.Fatal(err)
			}
			bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Dir: work, Shell: true})
			if err != nil {
				t.Fatalf("bay new with %s headless store: %v", mode, err)
			}
			if mode != "missing" {
				err := eng.SurfaceAdd(SurfaceAddOptions{DockName: "labs", BayName: bay.ID, Name: "extra", Type: manifest.SurfaceTypeShell})
				if err == nil || !strings.Contains(err.Error(), path) {
					t.Fatalf("surface add error = %v, want headless store path %q", err, path)
				}
			}
		})
	}
}

type headlessWindowHook struct {
	tmux.Interface
	afterWindow func()
}

func (m headlessWindowHook) NewWindow(dock, name, cwd string) (string, error) {
	window, err := m.Interface.NewWindow(dock, name, cwd)
	if err == nil {
		m.afterWindow()
	}
	return window, err
}

func TestSurfaceAddChecksHeadlessNamesWhenSaving(t *testing.T) {
	eng, dir := testEngine(t)
	work := filepath.Join(dir, "work")
	if err := os.Mkdir(work, 0o700); err != nil {
		t.Fatal(err)
	}
	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Dir: work, Shell: true})
	if err != nil {
		t.Fatal(err)
	}
	eng.Tmux = headlessWindowHook{eng.Tmux, func() {
		if err := manifest.WithLock(eng.manifestPath, func() error {
			data := fmt.Appendf(nil, `{"agents":[{"number":1,"name":"review","dock":"labs","bay_id":%q,"state":"open","rounds":[{"state":"done"}]}]}`, bay.ID)
			return os.WriteFile(filepath.Join(dir, "headless.json"), data, 0o600)
		}); err != nil {
			t.Fatal(err)
		}
	}}
	if err := eng.SurfaceAdd(SurfaceAddOptions{DockName: "labs", BayName: bay.ID, Name: "review", Type: manifest.SurfaceTypeShell}); err != nil {
		t.Fatal(err)
	}
	bay, err = eng.BayShow("labs", bay.ID)
	if err != nil || bay.FindSurface("review-2") == nil || bay.FindSurface("review") != nil {
		t.Fatalf("surface names after concurrent headless create: %+v, %v", bay, err)
	}
}

const renameHeadlessRecords = `{"agents":[
{"number":1,"name":"review","dock":"labs","bay_id":"b1010","state":"open","rounds":[{"state":"done"}]},
{"number":2,"name":"past","dock":"labs","bay_id":"b1010","state":"ended","rounds":[{"state":"failed"}]},
{"number":3,"name":"review","dock":"other","bay_id":"b1010","state":"open","rounds":[{"state":"done"}]}
]}`

func dockRenameFixture(t *testing.T) (*Engine, string) {
	t.Helper()
	eng, dir := testEngine(t)
	if err := eng.Tmux.NewSession("labs"); err != nil {
		t.Fatal(err)
	}
	eng.Config.Docks["labs"] = config.DockConfig{Agent: "claude"}
	if err := eng.SaveConfig(); err != nil {
		t.Fatal(err)
	}
	return eng, filepath.Join(dir, "headless.json")
}

func assertDockRenameState(t *testing.T, eng *Engine, want, absent string) {
	t.Helper()
	m, err := eng.LoadManifest()
	if err != nil || m.FindDock(want) == nil || m.FindDock(absent) != nil {
		t.Fatalf("manifest dock names = %+v, %v. Want %q present and %q absent", m, err, want, absent)
	}
	for name, present := range map[string]bool{want: true, absent: false} {
		if got, err := eng.Tmux.HasSession(name); err != nil || got != present {
			t.Fatalf("tmux session %q = %v, %v, want %v", name, got, err, present)
		}
	}
	cfg, err := config.Load(eng.configPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, docks := range []map[string]config.DockConfig{cfg.Docks, eng.Config.Docks} {
		if _, found := docks[absent]; docks[want].Agent != "claude" || found {
			t.Fatalf("config docks = %+v. Want %q present and %q absent", docks, want, absent)
		}
	}
}

func TestDockRenameMovesHeadlessRecords(t *testing.T) {
	eng, path := dockRenameFixture(t)
	if err := os.WriteFile(path, []byte(renameHeadlessRecords), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := eng.DockRename("labs", "renamed"); err != nil {
		t.Fatal(err)
	}
	assertDockRenameState(t, eng, "renamed", "labs")
	store := headless.NewStore(eng.manifestPath)
	for dock, count := range map[string]int{"renamed": 2, "labs": 0, "other": 1} {
		agents, err := store.List(dock, "b1010")
		if err != nil || len(agents) != count {
			t.Fatalf("%s agents = %+v, %v; want %d", dock, agents, err, count)
		}
	}
}

func TestDockRenameHeadlessWriteFailureLeavesDockUnrenamed(t *testing.T) {
	eng, path := dockRenameFixture(t)
	// Feed a valid store to the reader, then make the destination a directory
	// before it tries to rename the temporary file into place.
	if err := unix.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- eng.DockRename("labs", "renamed") }()
	deadline := time.Now().Add(30 * time.Second)
	var fd int
	for {
		var err error
		fd, err = unix.Open(path, unix.O_WRONLY|unix.O_NONBLOCK, 0)
		if err == nil {
			break
		}
		if err != unix.ENXIO || time.Now().After(deadline) {
			t.Fatalf("open store writer: %v", err)
		}
		select {
		case err := <-done:
			t.Fatalf("dock rename returned before reading the agent store: %v", err)
		default:
		}
		time.Sleep(10 * time.Millisecond)
	}
	file := os.NewFile(uintptr(fd), path)
	defer file.Close()
	err := manifest.LockedUpdateMaybeWithin(eng.manifestPath, 50*time.Millisecond, func(*manifest.Manifest) (bool, error) {
		return false, nil
	})
	if !errors.Is(err, manifest.ErrLocked) {
		t.Fatalf("manifest lock while reading headless records = %v, want %v", err, manifest.ErrLocked)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteString(renameHeadlessRecords); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "writing "+path) {
			t.Fatalf("dock rename returned %v, want a write error for %q", err, path)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("dock rename did not finish")
	}
	assertDockRenameState(t, eng, "labs", "renamed")
}

func TestDockRenameRollsBackHeadlessOnManifestWriteFailure(t *testing.T) {
	eng, path := dockRenameFixture(t)
	if err := os.WriteFile(path, []byte(renameHeadlessRecords), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(eng.manifestPath+".tmp", 0o700); err != nil {
		t.Fatal(err)
	}
	if err := eng.DockRename("labs", "renamed"); err == nil || !strings.Contains(err.Error(), "writing manifest") {
		t.Fatalf("dock rename returned %v, want manifest write error", err)
	}
	assertDockRenameState(t, eng, "labs", "renamed")
	store := headless.NewStore(eng.manifestPath)
	if agents, err := store.List("labs", "b1010"); err != nil || len(agents) != 2 {
		t.Fatalf("old dock agents = %+v, %v", agents, err)
	}
	if agents, err := store.List("renamed", "b1010"); err != nil || len(agents) != 0 {
		t.Fatalf("new dock agents = %+v, %v", agents, err)
	}
}
