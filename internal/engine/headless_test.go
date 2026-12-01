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
	"github.com/commonfabric/bay/internal/git"
	"github.com/commonfabric/bay/internal/headless"
	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/tmux"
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
	data := fmt.Sprintf(`{"agents":[{"number":1,"name":"review","dock":"labs","bay_id":"b1010","worktree":%q,"state":"open","rounds":[{"state":"done"}]},{"number":2,"name":"current-2","dock":"labs","bay_id":"b1010","worktree":%q,"state":"open","rounds":[{"state":"done"}]}]}`, bayDir, bayDir)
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
	if err := store.End(bayDir, "b1010", "review"); err != nil {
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
			data := fmt.Appendf(nil, `{"agents":[{"number":1,"name":"review","dock":"labs","bay_id":%q,"worktree":%q,"state":"open","rounds":[{"state":"done"}]}]}`, bay.ID, bay.Path)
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

func TestHeadlessActiveRoundBlocksForcedBayAndDockClose(t *testing.T) {
	eng, dir := testEngine(t)
	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Shell: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(bay.Path, 0o700); err != nil {
		t.Fatal(err)
	}
	writeHeadlessCloseFixture(t, dir, bay)
	for _, close := range []func() error{
		func() error { return eng.BayClose("labs", bay.ID, true) },
		func() error { return eng.DockClose("labs", true) },
	} {
		if err := close(); err == nil || !strings.Contains(err.Error(), "review") || !strings.Contains(err.Error(), "stop") {
			t.Fatalf("close during review = %v, want refusal naming review", err)
		}
	}
	if _, err := os.Stat(bay.Path); err != nil {
		t.Fatal(err)
	}
}

func writeHeadlessCloseFixture(t *testing.T, dir string, bay *manifest.Bay) {
	t.Helper()
	path := filepath.Join(dir, "headless.json")
	data := fmt.Appendf(nil, `{"agents":[{"number":1,"name":"review","dock":"labs","bay_id":%q,"worktree":%q,"state":"open","rounds":[{"state":"waiting","runner_pid":1234,"runner_start":"2026-01-02T00:00:00Z"}]}]}`, bay.ID, bay.Path)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "bin")
	if err := os.MkdirAll(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\nprintf '%s\\n' '1234 1 1234 S Fri Jan 2 00:00:00 2026 bay'\nprintf '%d 1 %d S Fri Jan 2 00:00:00 2026 closer\\n' \"$PPID\" \"$PPID\"\n"
	if err := os.WriteFile(filepath.Join(bin, "ps"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
}

func TestHeadlessCorruptStoreRefusesBeforePaneLaunch(t *testing.T) {
	eng, dir := testEngine(t)
	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Shell: true})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "headless.json")
	if err := os.WriteFile(path, []byte(`{"agents":`), 0o600); err != nil {
		t.Fatal(err)
	}
	mock := eng.Tmux.(*tmux.Mock)
	before := len(mock.Calls)
	err = eng.SurfaceAdd(SurfaceAddOptions{DockName: "labs", BayName: bay.ID, Name: "cmd", Type: manifest.SurfaceTypeCmd, Command: "fake headless test command"})
	if err == nil || !strings.Contains(err.Error(), path) {
		t.Fatalf("surface add = %v", err)
	}
	for _, call := range mock.Calls[before:] {
		if call.Method == "SendKeys" || call.Method == "NewWindow" {
			t.Fatalf("pane launched before store validation: %+v", call)
		}
	}
}

func TestHeadlessReservedSavedProfileCanResume(t *testing.T) {
	eng, _ := testEngine(t)
	eng.Config.Agents["show"] = config.AgentConfig{Command: "fake-agent", ResumeArgs: "--resume"}
	if _, err := eng.buildAgentCommand("show", nil, nil, false); err == nil {
		t.Fatal("new pane accepted reserved profile")
	}
	if command, err := eng.buildAgentCommand("show", nil, nil, true); err != nil || command != "fake-agent --resume" {
		t.Fatalf("saved profile resumed with %q, %v", command, err)
	}
}

func TestHeadlessAutomaticCloseKeepsPending(t *testing.T) {
	defer withZeroGrace()()
	eng, dir := testEngine(t)
	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Shell: true})
	if err != nil {
		t.Fatal(err)
	}
	writeHeadlessCloseFixture(t, dir, bay)
	if err := eng.Tmux.KillPane(bay.Surfaces[0].Tmux.PaneID); err != nil {
		t.Fatal(err)
	}
	eng.SyncAll()
	current, err := eng.BayShow("labs", bay.ID)
	if err != nil || current.PendingCloseAt == 0 {
		t.Fatalf("bay did not keep its pending close: %+v, %v", current, err)
	}
	path := filepath.Join(dir, "headless.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Replace(string(data), `"waiting"`, `"done"`, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	eng.SyncAll()
	if _, err := eng.BayShow("labs", bay.ID); err == nil {
		t.Fatal("bay did not close after the review ended")
	}
}

type failingHeadlessRemoval struct {
	git.Interface
	beforeFailure func()
}

func (g failingHeadlessRemoval) RemoveWorktree(string, string, bool, ...*os.File) error {
	g.beforeFailure()
	return errors.New("fixture worktree removal failed")
}

func TestHeadlessCloseReservationClearsOnFailure(t *testing.T) {
	eng, dir := testEngine(t)
	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Shell: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(bay.Path, 0o700); err != nil {
		t.Fatal(err)
	}
	writeHeadlessCloseFixture(t, dir, bay)
	path := filepath.Join(dir, "headless.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Replace(string(data), `"waiting"`, `"done"`, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	eng.Git = failingHeadlessRemoval{eng.Git, func() {
		if err := manifest.LockedUpdateMaybeWithin(eng.manifestPath, 100*time.Millisecond, func(*manifest.Manifest) (bool, error) {
			return false, nil
		}); err != nil {
			t.Fatalf("manifest locked during removal: %v", err)
		}
		_, err := headless.NewStore(eng.manifestPath).BeginClose(bay.Path)
		if err == nil || !strings.Contains(err.Error(), "is closing") {
			t.Fatalf("second close during worktree removal = %v", err)
		}
	}}
	if err := eng.BayClose("labs", bay.ID, false); err == nil || !strings.Contains(err.Error(), "fixture worktree removal failed") {
		t.Fatalf("close = %v", err)
	}
	release, err := headless.NewStore(eng.manifestPath).BeginClose(bay.Path)
	if err != nil {
		t.Fatalf("close reservation remained after failed removal: %v", err)
	}
	if err := release.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestReviewCloseProtectsNestedBayWithAnotherID(t *testing.T) {
	eng, dir := testEngine(t)
	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Shell: true})
	if err != nil {
		t.Fatal(err)
	}
	writeHeadlessCloseFixture(t, dir, &manifest.Bay{ID: "b9999", Path: filepath.Join(bay.Path, "nested")})
	if err := eng.BayClose("labs", bay.ID, true); err == nil || !strings.Contains(err.Error(), "stop it") {
		t.Fatalf("close during nested review = %v", err)
	}
}

func TestReviewClosePreviewProtectsActiveRound(t *testing.T) {
	eng, dir := testEngine(t)
	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Shell: true})
	if err != nil {
		t.Fatal(err)
	}
	writeHeadlessCloseFixture(t, dir, bay)
	closed, skipped, err := eng.BayCloseAll("labs", true, true, true)
	if err != nil || len(closed) != 0 || !strings.Contains(strings.Join(skipped, " "), "stop it") {
		t.Fatalf("preview close = %v, skipped = %v, error = %v", closed, skipped, err)
	}
}

func TestReviewFallbackHomeShellSurvivesCorruptStore(t *testing.T) {
	eng, dir := testEngine(t)
	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Shell: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "headless.json"), []byte("corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	eng.ensureHomeIfLastWindow("labs", bay.Surfaces[0].Tmux.WindowID)
	if home, err := eng.BayShow("labs", "home"); err != nil || len(home.Surfaces) == 0 {
		t.Fatalf("replacement home shell = %+v, %v", home, err)
	}
}

type reviewLaunchHook struct {
	tmux.Interface
	onLaunch func()
}

func (m reviewLaunchHook) RespawnPane(pane, cwd, command string) error {
	m.onLaunch()
	return m.Interface.RespawnPane(pane, cwd, command)
}

func TestReviewSurfaceLaunchPrecedesItsRecord(t *testing.T) {
	eng, _ := testEngine(t)
	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Shell: true})
	if err != nil {
		t.Fatal(err)
	}
	eng.Tmux = reviewLaunchHook{eng.Tmux, func() {
		bay, err := eng.BayShow("labs", bay.ID)
		if err != nil || bay.FindSurface("extra") != nil {
			t.Fatalf("surface was recorded before its command: %+v, %v", bay, err)
		}
	}}
	if err := eng.SurfaceAdd(SurfaceAddOptions{DockName: "labs", BayName: bay.ID, Name: "extra", Type: manifest.SurfaceTypeCmd, Command: "test"}); err != nil {
		t.Fatal(err)
	}
}

type reviewReleaseFailureGit struct{ git.Interface }

func (g reviewReleaseFailureGit) RemoveWorktree(repo, path string, force bool, locks ...*os.File) error {
	if len(locks) == 0 {
		return errors.New("missing close lock")
	}
	if err := locks[len(locks)-1].Close(); err != nil {
		return err
	}
	return g.Interface.RemoveWorktree(repo, path, force)
}

func TestReviewCloseReleaseErrorStillCleansWindow(t *testing.T) {
	eng, _ := testEngine(t)
	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Shell: true})
	if err != nil {
		t.Fatal(err)
	}
	eng.Git = reviewReleaseFailureGit{eng.Git}
	if err := eng.BayClose("labs", bay.ID, true); err != nil {
		t.Fatalf("descriptor close error turned successful removal into failure: %v", err)
	}
	windows, err := eng.Tmux.ListWindows("labs")
	if err != nil {
		t.Fatal(err)
	}
	for _, win := range windows {
		if win.ID == bay.Surfaces[0].Tmux.WindowID {
			t.Fatal("completed close left the old window")
		}
	}
}

func TestReviewExternalBaySavesAbsolutePath(t *testing.T) {
	eng, dir := testEngine(t)
	t.Chdir(dir)
	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Dir: ".", Shell: true})
	if err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(bay.Path) {
		t.Fatalf("relative saved bay path %q", bay.Path)
	}
}
