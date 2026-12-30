package cli

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/commonfabric/bay/internal/config"
	"github.com/commonfabric/bay/internal/engine"
	"github.com/commonfabric/bay/internal/git"
	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/manifest/manifesttest"
	"github.com/commonfabric/bay/internal/monitor"
	"github.com/commonfabric/bay/internal/panes"
	"github.com/commonfabric/bay/internal/tmux"
)

// othersServer returns a mock tmux server that has the dock "work", with the
// session ID "one", of the data folder other.
func othersServer(t *testing.T) (mock *tmux.Mock, other string) {
	t.Helper()
	home := t.TempDir()
	other = filepath.Join(home, ".local", "share", "bay")
	saveDock(t, other, "one")
	mock = tmux.NewMock()
	mock.ServerEnv = map[string]string{"HOME": home}
	if err := mock.NewSession("work"); err != nil {
		t.Fatal(err)
	}
	if err := mock.SetSessionOption("work", tmux.SessionIDOption, "one"); err != nil {
		t.Fatal(err)
	}
	return mock, other
}

// saveDock records the dock "work" with the session ID id in dir.
func saveDock(t *testing.T, dir, id string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	mf := manifest.New()
	mf.Docks = []manifest.Dock{{Name: "work", SessionID: id}}
	if err := manifesttest.Save(filepath.Join(dir, "manifest.json"), mf); err != nil {
		t.Fatal(err)
	}
}

// unguarded are the methods of a pane layer that change nothing, or only
// show something to the person who runs the command.
var unguarded = map[string]bool{
	"HasGroup": true, "ListGroups": true, "Running": true, "Started": true, "StartedWith": true,
	"ListTabs": true, "TabExists": true, "EditorTab": true,
	"Read": true, "ReadAll": true, "ListPanes": true, "ListAllPanes": true, "PaneRows": true, "ProcessOf": true,
	"ProgramOf": true, "PaneExists": true, "Snapshot": true, "CursorRow": true, "ShownPanes": true,
	"Marker": true, "WaitingTabs": true, "WaitingPanes": true,
	"CurrentGroup": true, "CurrentTab": true, "CurrentPaneID": true, "CurrentPane": true,
	"Message": true, "MessageAsync": true, "PopupCommand": true, "Popup": true,
	"ScreenWidth": true, "TabBarReserved": true, "Keys": true, "AttachArgs": true, "Attach": true,
}

// TestGuardedHost_RefusesEveryChange calls every method that is not in
// unguarded, so that a new method must be guarded or named there.
func TestGuardedHost_RefusesEveryChange(t *testing.T) {
	mock, _ := othersServer(t)
	host := reflect.ValueOf(newGuardedHost(panes.Tmux(mock), t.TempDir()))
	methods := reflect.TypeFor[panes.Host]()
	for i := range methods.NumMethod() {
		name := methods.Method(i).Name
		if unguarded[name] {
			continue
		}
		method := host.MethodByName(name)
		var args []reflect.Value
		for j := range method.Type().NumIn() {
			args = append(args, reflect.Zero(method.Type().In(j)))
		}
		results := method.Call(args)
		err, _ := results[len(results)-1].Interface().(error)
		var refused *monitor.OtherOwnerError
		if !errors.As(err, &refused) {
			t.Errorf("%s = %v, want an OtherOwnerError", name, err)
		}
	}
}

func TestServerGuard_Allows(t *testing.T) {
	mock, other := othersServer(t)
	if err := newGuardedHost(panes.Tmux(mock), other).RenameTab("@0", "x"); errors.As(err, new(*monitor.OtherOwnerError)) {
		t.Errorf("the server's own data: %v", err)
	}
	// With no server there are no bays of others on it.
	if err := newGuardedHost(panes.Tmux(tmux.NewMock()), t.TempDir()).NewGroup("mine"); err != nil {
		t.Errorf("no server: %v", err)
	}
	// Nor without a tmux program.
	t.Setenv("PATH", t.TempDir())
	if err := newGuardedHost(panes.Tmux(tmux.NewReal()), t.TempDir()).guard.check(); err != nil {
		t.Errorf("no tmux program: %v", err)
	}
}

func TestServerGuard_RefusesWhileTheOwnerIsNotKnown(t *testing.T) {
	mock, other := othersServer(t)
	if err := os.WriteFile(filepath.Join(other, "manifest.json"), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := newGuardedHost(panes.Tmux(mock), t.TempDir()).NewGroup("mine"); err == nil {
		t.Error("NewGroup went on")
	}
	if ok, _ := mock.HasSession("mine"); ok {
		t.Error("the session was made")
	}
}

// TestRecover_LeavesTheSessionOfOtherData recovers a stale copy of a record
// on the server of the data it was copied from.
func TestRecover_LeavesTheSessionOfOtherData(t *testing.T) {
	for _, guard := range []bool{true, false} {
		mock, other := othersServer(t)
		dir := t.TempDir()
		saveDock(t, dir, "stale")
		var host panes.Host = panes.Tmux(mock)
		if guard {
			host = newGuardedHost(host, dir)
		}
		eng := engine.New(config.DefaultConfig(), "", filepath.Join(dir, "manifest.json"), filepath.Join(dir, "archive.json"), host, git.NewMock())
		_, err := eng.Recover()
		id, idErr := mock.GetSessionOption("work", tmux.SessionIDOption)
		if idErr != nil {
			t.Fatal(idErr)
		}
		if guard && (id != "one" || err == nil || !strings.Contains(err.Error(), "this tmux server has the bays of "+other)) {
			t.Errorf("the session's ID is %q, and Recover = %v; want one, refused", id, err)
		}
		// Without the guard the same recovery takes the session over.
		if !guard && id == "one" {
			t.Error("the recovery does not reach the session, so this test shows nothing")
		}
	}
}

// TestClose_RefusedBeforeTheWorktreeGoes closes a bay and its dock by an
// exact copy of the record, on the server of the data it was copied from.
func TestClose_RefusedBeforeTheWorktreeGoes(t *testing.T) {
	mock, _ := othersServer(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "manifest.json")
	mf := manifest.New()
	mf.Docks = []manifest.Dock{{Name: "work", SessionID: "one", Path: t.TempDir(), Bays: []manifest.Bay{
		{ID: "b1", Name: "first", Type: manifest.BayTypeWorktree, Path: t.TempDir(), Worktree: &manifest.WorktreeAttrs{}, Surfaces: []manifest.Surface{}},
	}}}
	if err := manifesttest.Save(path, mf); err != nil {
		t.Fatal(err)
	}
	host, repo := newGuardedHost(panes.Tmux(mock), dir), git.NewMock()
	eng := engine.New(config.DefaultConfig(), "", path, filepath.Join(dir, "archive.json"), host, repo)
	eng.MayClose = host.guard.check
	for name, err := range map[string]error{
		"BayClose":  eng.BayClose("work", "b1", true),
		"DockClose": eng.DockClose("work", true),
	} {
		if !errors.As(err, new(*monitor.OtherOwnerError)) {
			t.Errorf("%s = %v, want an OtherOwnerError", name, err)
		}
	}
	if calls := repo.Calls("RemoveWorktree"); len(calls) > 0 {
		t.Errorf("the worktree was removed: %v", calls)
	}
	m, err := eng.LoadManifest()
	if err != nil {
		t.Fatal(err)
	}
	if m.FindDock("work") == nil || m.FindDock("work").FindBayByID("b1") == nil {
		t.Error("the record no longer has the bay")
	}
}

func TestChangesTmux(t *testing.T) {
	for _, tt := range []struct {
		args []string
		want bool
	}{
		{[]string{"list-panes", "-a"}, false},
		{[]string{"show-options", "-gv", "x"}, false},
		{[]string{"display-message", "-p", "kill-window"}, false},
		{[]string{"has-session", "-t", "x", ";", "list-windows"}, false},
		{[]string{"send-keys", "-t", "%1", "x"}, true},
		{[]string{"list-panes", ";", "kill-window", "-t", "@1"}, true},
		{[]string{"new-session", "-d"}, true},
		{[]string{"source-file", "x"}, true},
	} {
		if got := changesTmux(tt.args); got != tt.want {
			t.Errorf("changesTmux(%q) = %v, want %v", tt.args, got, tt.want)
		}
	}
}
