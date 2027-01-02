package cli

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/commonfabric/bay/internal/engine"
	"github.com/commonfabric/bay/internal/manifest"
)

// TestRunSurfaceRestore_EmptyQueueEmitsTmuxToast regresses the first
// local-testing bug: Option+W → Option+Z on an empty queue printed to
// stderr only, which is invisible from tmux run-shell. The fix routes
// the message through tmux display-message, which stays visible.
func TestRunSurfaceRestore_EmptyQueueEmitsTmuxToast(t *testing.T) {
	eng, mockTmux, _, _ := testNavEngine(t)
	mockTmux.SetCurrentSession("labs")
	t.Setenv("TMUX", "/nonexistent/tmux,12345,0")

	if err := runSurfaceRestore(eng, false); err != nil {
		t.Fatalf("runSurfaceRestore: %v", err)
	}

	msgs := mockTmux.DisplayMessages()
	if len(msgs) == 0 {
		t.Fatal("expected a tmux display-message on empty queue; got none")
	}
	if !strings.Contains(msgs[len(msgs)-1], "Nothing to restore") {
		t.Errorf("last tmux message = %q; want substring %q", msgs[len(msgs)-1], "Nothing to restore")
	}
}

// TestRunSurfaceRestore_SuccessEmitsNoToast regression-tests the opposite
// of the "empty queue needs feedback" test: on successful restore we
// must NOT emit a tmux display-message. The restored pane appearing is
// the user-visible feedback, and a status-line message here correlates
// with a visible stall in the new pane's content rendering.
func TestRunSurfaceRestore_SuccessEmitsNoToast(t *testing.T) {
	eng, mockTmux, _, _ := testNavEngine(t)
	mockTmux.SetCurrentSession("labs")
	t.Setenv("TMUX", "/nonexistent/tmux,12345,0")

	if _, err := eng.BayNew(engine.BayNewOptions{Dock: "labs"}); err != nil {
		t.Fatalf("BayNew: %v", err)
	}
	if err := eng.SurfaceAdd(engine.SurfaceAddOptions{
		DockName: "labs", BayName: "b1001",
		Type: manifest.SurfaceTypeShell, Name: "logs", SplitDir: "v",
	}); err != nil {
		t.Fatalf("SurfaceAdd: %v", err)
	}
	if err := eng.SurfaceClose("labs", "b1001", "logs", false); err != nil {
		t.Fatalf("SurfaceClose: %v", err)
	}

	before := len(mockTmux.DisplayMessages())
	if err := runSurfaceRestore(eng, false); err != nil {
		t.Fatalf("runSurfaceRestore: %v", err)
	}

	if len(mockTmux.DisplayMessages()) != before {
		t.Errorf("successful restore must not emit a tmux display-message; new messages: %v",
			mockTmux.DisplayMessages()[before:])
	}
}

func TestRunSurfaceRestore_DiscoversDeadSurfaceBeforeRestore(t *testing.T) {
	eng, mockTmux, _, _ := testNavEngine(t)
	mockTmux.SetCurrentSession("labs")
	t.Setenv("TMUX", "/nonexistent/tmux,12345,0")

	if _, err := eng.BayNew(engine.BayNewOptions{Dock: "labs"}); err != nil {
		t.Fatalf("BayNew: %v", err)
	}
	if err := eng.SurfaceAdd(engine.SurfaceAddOptions{
		DockName: "labs", BayName: "b1001",
		Type: manifest.SurfaceTypeShell, Name: "logs", SplitDir: "v",
	}); err != nil {
		t.Fatalf("SurfaceAdd: %v", err)
	}

	bay, _ := eng.BayShow("labs", "b1001")
	logs := bay.FindSurface("logs")
	if logs == nil || logs.Tmux == nil {
		t.Fatalf("logs surface missing tmux attrs: %+v", bay.Surfaces)
	}
	if err := mockTmux.KillPane(logs.Tmux.PaneID); err != nil {
		t.Fatalf("KillPane: %v", err)
	}

	if err := runSurfaceRestore(eng, false); err != nil {
		t.Fatalf("runSurfaceRestore: %v", err)
	}

	bay, _ = eng.BayShow("labs", "b1001")
	if bay.FindSurface("logs") == nil {
		t.Fatal("expected runSurfaceRestore to discover and restore dead surface")
	}
	entries, err := eng.ListClosedEntries("labs")
	if err != nil {
		t.Fatalf("ListClosedEntries: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected queue drained after restore, got %d entries", len(entries))
	}
}

func TestRunSurfaceRestore_KeepsQueuedCloseBlockAheadOfDiscoveredDeadSurface(t *testing.T) {
	eng, mockTmux, _, _ := testNavEngine(t)
	mockTmux.SetCurrentSession("labs")
	t.Setenv("TMUX", "/nonexistent/tmux,12345,0")

	if _, err := eng.BayNew(engine.BayNewOptions{Dock: "labs"}); err != nil {
		t.Fatalf("BayNew: %v", err)
	}
	for _, name := range []string{"logs", "notes", "scratch"} {
		if err := eng.SurfaceAdd(engine.SurfaceAddOptions{
			DockName: "labs", BayName: "b1001",
			Type: manifest.SurfaceTypeShell, Name: name, SplitDir: "v",
		}); err != nil {
			t.Fatalf("SurfaceAdd %s: %v", name, err)
		}
	}
	if err := eng.SurfaceClose("labs", "b1001", "logs", false); err != nil {
		t.Fatalf("SurfaceClose logs: %v", err)
	}
	if err := eng.SurfaceClose("labs", "b1001", "notes", false); err != nil {
		t.Fatalf("SurfaceClose notes: %v", err)
	}

	bay, _ := eng.BayShow("labs", "b1001")
	scratch := bay.FindSurface("scratch")
	if scratch == nil || scratch.Tmux == nil {
		t.Fatalf("scratch surface missing tmux attrs: %+v", bay.Surfaces)
	}
	if err := mockTmux.KillPane(scratch.Tmux.PaneID); err != nil {
		t.Fatalf("KillPane scratch: %v", err)
	}

	for i, want := range []string{"notes", "logs", "scratch"} {
		if err := runSurfaceRestore(eng, false); err != nil {
			t.Fatalf("runSurfaceRestore %d: %v", i+1, err)
		}
		bay, _ = eng.BayShow("labs", "b1001")
		if bay.FindSurface(want) == nil {
			t.Fatalf("restore %d restored wrong surface; expected %q in %+v", i+1, want, bay.Surfaces)
		}
	}
}

// TestMessagesAreShownInTmuxAsWritten checks that each way bay shows a
// message in tmux hands it text that tmux shows as it is.
func TestMessagesAreShownInTmuxAsWritten(t *testing.T) {
	eng, mockTmux, _, _ := testNavEngine(t)
	const text = "b#1 is 100% done\x1b[31m"
	const want = `b####1 is 100%% done\u{1b}[31m`
	notify(eng, text)
	_ = tmuxFlash(eng)(text, 1)
	_ = homeCloseFlash(eng)(text, 1)
	msgs := mockTmux.DisplayMessages()
	if len(msgs) != 3 {
		t.Fatalf("messages %q, want 3", msgs)
	}
	for _, got := range msgs {
		if got != want {
			t.Errorf("tmux was given %q, want %q", got, want)
		}
	}
}

// A key's stderr is not seen, so what a restore passes over or refuses is on
// the tmux message line too.
func TestRunSurfaceRestore_SaysWhatItPassesOver(t *testing.T) {
	setup := func(t *testing.T) (*engine.Engine, func() string, []*manifest.Bay) {
		eng, mockTmux, _, _ := testNavEngine(t)
		mockTmux.SetCurrentSession("labs")
		t.Setenv("TMUX", "/nonexistent/tmux,12345,0")
		var bays []*manifest.Bay
		for range 2 {
			bay, err := eng.BayNew(engine.BayNewOptions{Dock: "labs"})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(bay.Path, 0o755); err != nil {
				t.Fatal(err)
			}
			bays = append(bays, bay)
		}
		last := func() string {
			msgs := mockTmux.DisplayMessages()
			if len(msgs) == 0 {
				return ""
			}
			return msgs[len(msgs)-1]
		}
		return eng, last, bays
	}
	// shut closes the bay. One on an item can never open again here.
	shut := func(t *testing.T, eng *engine.Engine, bay *manifest.Bay, onItem bool) {
		t.Helper()
		if onItem {
			eng.ItemOpen = nil
			if err := eng.BaySetItem("labs", bay.ID, "job-"+bay.ID, nil, false); err != nil {
				t.Fatal(err)
			}
			eng.ItemOpen = func(string, string) error { return errors.New("the item is closed") }
		}
		if err := eng.BayClose("labs", bay.ID, true); err != nil {
			t.Fatal(err)
		}
		if err := os.RemoveAll(bay.Path); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("then restores", func(t *testing.T) {
		eng, last, bays := setup(t)
		shut(t, eng, bays[0], false)
		shut(t, eng, bays[1], true)
		if err := runSurfaceRestore(eng, false); err != nil {
			t.Fatal(err)
		}
		if _, err := eng.BayShow("labs", bays[0].ID); err != nil {
			t.Error(err)
		}
		if got := last(); got != "passed over: labs:"+bays[1].ID+" stays closed: the item is closed" {
			t.Errorf("message %q", got)
		}
	})
	t.Run("then fails", func(t *testing.T) {
		eng, last, bays := setup(t)
		shut(t, eng, bays[0], false)
		shut(t, eng, bays[1], true)
		if err := os.WriteFile(bays[0].Path, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := runSurfaceRestore(eng, false); err == nil {
			t.Fatal("opened over a file")
		}
		if got := last(); !strings.Contains(got, "could not be made again") || !strings.HasSuffix(got, "; passed over: labs:"+bays[1].ID+" stays closed: the item is closed") {
			t.Errorf("message %q", got)
		}
	})
	t.Run("with nothing else", func(t *testing.T) {
		eng, last, bays := setup(t)
		shut(t, eng, bays[0], true)
		shut(t, eng, bays[1], true)
		if err := runSurfaceRestore(eng, false); err == nil {
			t.Fatal("no error")
		}
		if got := last(); strings.Count(got, "stays closed: the item is closed") != 2 || strings.Contains(got, "\n") {
			t.Errorf("message %q", got)
		}
	})
}

// The docket view leaves out a tab that is being closed. It is told when the
// tab is opened again.
func TestRunSurfaceRestore_TellsTheViewOfABay(t *testing.T) {
	eng, _, _, _ := testNavEngine(t)
	dir := t.TempDir()
	bay, err := eng.BayNew(engine.BayNewOptions{Dock: "labs", Dir: dir, Shell: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := eng.BayClose("labs", bay.ID, true); err != nil {
		t.Fatal(err)
	}
	var told []string
	was := tellViewClosing
	tellViewClosing = func(ref string, closing bool) { told = append(told, fmt.Sprint(ref, " ", closing)) }
	t.Cleanup(func() { tellViewClosing = was })
	if err := runBayRestore(eng, "labs:"+bay.ID); err != nil {
		t.Fatal(err)
	}
	if want := "labs/" + bay.ID + " false"; len(told) != 1 || told[0] != want {
		t.Errorf("the view was told %q, want %q", told, want)
	}
}
