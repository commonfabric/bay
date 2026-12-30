package monitor

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/git"
	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/manifest/manifesttest"
	"github.com/commonfabric/bay/internal/panes"
	"github.com/commonfabric/bay/internal/tmux"
)

// callsOfPass is the number of tmux calls of one pass over the given number
// of windows, none of which waits.
func callsOfPass(t *testing.T, windows int) int {
	t.Helper()
	dir := t.TempDir()
	mock := tmux.NewMock()
	newDevSession(mock)
	id, _ := mock.GetSessionOption("dev", tmux.SessionIDOption)
	dock := manifest.Dock{Name: "dev", SessionID: id}
	for i := range windows {
		win, err := mock.NewWindow("dev", fmt.Sprint("b", i), "/tmp")
		if err != nil {
			t.Fatal(err)
		}
		dock.Bays = append(dock.Bays, manifest.Bay{ID: fmt.Sprint("b", i), Surfaces: []manifest.Surface{{
			Name: "agent", Type: manifest.SurfaceTypeAgent, Tmux: &manifest.TmuxAttrs{WindowID: win, LayoutGroup: 1},
		}}})
	}
	mf := manifest.New()
	mf.Docks = []manifest.Dock{dock}
	path := filepath.Join(dir, "manifest.json")
	if err := manifesttest.Save(path, mf); err != nil {
		t.Fatal(err)
	}
	patterns := filepath.Join(dir, "waiting-patterns.txt")
	if err := os.WriteFile(patterns, []byte("waiting\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mock.Calls = nil
	if err := New(panes.Tmux(mock), path, patterns, filepath.Join(dir, "monitor.pid"), 1).CheckOnce(); err != nil {
		t.Fatal(err)
	}
	return len(mock.Calls)
}

func TestCheckOnce_CallsDoNotGrowWithWindows(t *testing.T) {
	if one, many := callsOfPass(t, 1), callsOfPass(t, 20); one != many || one == 0 {
		t.Errorf("a pass makes %d tmux calls for 1 window and %d for 20", one, many)
	}
}

func TestDetectMerges_FetchesOncePerRepository(t *testing.T) {
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	mf := manifest.New()
	mf.Docks = []manifest.Dock{{Name: "dev"}}
	for _, repo := range []string{"one", "two"} {
		main := filepath.Join(dir, repo)
		run("init", "-q", main)
		run("-C", main, "-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false", "commit", "-q", "--allow-empty", "-m", "first")
		for i := range 3 {
			branch := fmt.Sprint(repo, "-", i)
			worktree := filepath.Join(dir, "wt-"+branch)
			run("-C", main, "worktree", "add", "-q", "-b", branch, worktree)
			mf.Docks[0].Bays = append(mf.Docks[0].Bays, manifest.Bay{
				ID: branch, Path: worktree, LastActive: time.Now().Unix(), Worktree: &manifest.WorktreeAttrs{Branch: branch},
			})
		}
	}
	g := git.NewMock()
	NewWithGit(panes.Tmux(tmux.NewMock()), g, "", "", "", 1).detectMerges(mf)
	if got := len(g.Calls("FetchOrigin")); got != 2 {
		t.Errorf("%d fetches for 2 repositories, want 2", got)
	}
	if got := len(g.Calls("IsMergedIntoDefault")); got != 6 {
		t.Errorf("%d merge checks for 6 bays, want 6", got)
	}
}

// halfAnswering is a tmux that does not list the panes in full while cut is
// set.
type halfAnswering struct {
	*tmux.Mock
	cut bool
}

func (h *halfAnswering) ListAllPanes() ([]tmux.Pane, error) {
	if h.cut {
		return nil, errors.New("unexpected list-panes output")
	}
	return h.Mock.ListAllPanes()
}

func TestCheckOnce_KeepsMarksWhenThePanesAreNotRead(t *testing.T) {
	mon, mock, _, winID := waitingWindow(t)
	half := &halfAnswering{Mock: mock, cut: true}
	mon.host = panes.Tmux(half)
	shown, err := mock.ListPanes(winID)
	if err != nil || len(shown) == 0 {
		t.Fatalf("panes = %v, %v", shown, err)
	}
	mock.SetCaptureContent(shown[0].ID, "nothing to ask")
	for _, step := range []struct {
		cut  bool
		want string
	}{{true, "1"}, {false, "0"}} {
		half.cut = step.cut
		if err := mon.CheckOnce(); err != nil {
			t.Fatal(err)
		}
		if got, _ := mock.GetWindowOption(winID, "@bay-waiting"); got != step.want {
			t.Errorf("panes not read = %v: @bay-waiting = %q, want %q", step.cut, got, step.want)
		}
	}
}
