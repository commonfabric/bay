package engine

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/commonfabric/bay/internal/git"
	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/running"
)

func closedBay(t *testing.T, eng *Engine) *manifest.Bay {
	t.Helper()
	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Name: "work", Description: "what it is for"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(bay.Path, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := eng.SurfaceAdd(SurfaceAddOptions{DockName: "labs", BayName: bay.ID, Type: manifest.SurfaceTypeShell, Name: "logs", SplitDir: "h"}); err != nil {
		t.Fatal(err)
	}
	if err := eng.BayClose("labs", bay.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(bay.Path); err != nil {
		t.Fatal(err)
	}
	return bay
}

func TestUndoCloseOpensAClosedBayAgain(t *testing.T) {
	eng, _ := testEngine(t)
	was := closedBay(t, eng)
	entry, _, err := eng.SurfaceRestore("labs")
	if err != nil {
		t.Fatal(err)
	}
	if entry.Kind != manifest.ClosedKindBay || entry.Bay != was.ID {
		t.Fatalf("restored %+v", entry)
	}
	m, err := eng.LoadManifest()
	if err != nil {
		t.Fatal(err)
	}
	bay := m.FindDock("labs").FindBayByID(was.ID)
	if bay == nil {
		t.Fatal("the bay is not open")
	}
	if bay.Path != was.Path || bay.Name != "work" || bay.Description != "what it is for" || bay.Saved != "" || bay.RemovingSince != 0 {
		t.Errorf("the bay is %+v", bay)
	}
	var names []string
	for _, s := range bay.Surfaces {
		names = append(names, s.Name)
		if s.Tmux == nil || s.Tmux.PaneID == "" || s.Tmux.WindowID == "" {
			t.Errorf("%s has no pane: %+v", s.Name, s.Tmux)
		}
	}
	if !slices.Equal(names, []string{"agent", "logs"}) {
		t.Errorf("panes %v", names)
	}
	calls := eng.Git.(*git.Mock).Calls("RestoreWorktree")
	if len(calls) != 1 || calls[0].Args[1] != was.Path || calls[0].Args[2] != git.SavedRefs+was.ID+"-1" {
		t.Errorf("RestoreWorktree calls: %v", calls)
	}
	archive, err := manifest.LoadArchive(eng.archivePath)
	if err != nil {
		t.Fatal(err)
	}
	if archive.FindDock("labs").FindBayByID(was.ID) != nil {
		t.Error("the archive still has the bay")
	}
	if _, _, err := eng.SurfaceRestore("labs"); err != ErrNothingToRestore {
		t.Errorf("a second restore: %v", err)
	}
	// It can close, and open, once more.
	if err := eng.BayClose("labs", was.ID, true); err != nil {
		t.Fatal(err)
	}
	_ = os.RemoveAll(was.Path)
	if _, err := eng.BayRestore("labs", was.ID); err != nil {
		t.Error(err)
	}
}

func TestAClosedBayGoesBackToTheBranchItWasOn(t *testing.T) {
	eng, _ := testEngine(t)
	bay, err := eng.BayNew(BayNewOptions{Dock: "labs"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(bay.Path, 0o755); err != nil {
		t.Fatal(err)
	}
	g := eng.Git.(*git.Mock)
	g.SetBranch(bay.Path, "made-since")
	if err := eng.BayClose("labs", bay.ID, true); err != nil {
		t.Fatal(err)
	}
	_ = os.RemoveAll(bay.Path)
	if _, err := eng.BayRestore("labs", bay.ID); err != nil {
		t.Fatal(err)
	}
	if calls := g.Calls("RestoreWorktree"); len(calls) != 1 || calls[0].Args[3] != "made-since" {
		t.Errorf("RestoreWorktree calls: %v", calls)
	}
}

func TestBayRestoreRefuses(t *testing.T) {
	eng, _ := testEngine(t)
	was := closedBay(t, eng)
	refused := func(id, want string) {
		t.Helper()
		if _, err := eng.BayRestore("labs", id); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", id, err, want)
		}
	}
	refused("b9999", "no closed bay")
	if err := manifest.UpdateDock(eng.archivePath, "labs", func(_ *manifest.Manifest, dock *manifest.Dock) (bool, error) {
		dock.FindBayByID(was.ID).Saved = ""
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
	refused(was.ID, "were not saved")
	open, err := eng.BayNew(BayNewOptions{Dock: "labs"})
	if err != nil {
		t.Fatal(err)
	}
	refused(open.ID, "is open")
}

// archived changes the closed bays of the dock labs.
func archived(t *testing.T, eng *Engine, change func(dock *manifest.Dock)) {
	t.Helper()
	if err := manifest.UpdateDock(eng.archivePath, "labs", func(_ *manifest.Manifest, dock *manifest.Dock) (bool, error) {
		change(dock)
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestAClosedBayWhoseIDWasUsedBefore(t *testing.T) {
	eng, _ := testEngine(t)
	was := closedBay(t, eng)
	// An older bay had the same ID and the same name.
	archived(t, eng, func(dock *manifest.Dock) {
		older, newer := dock.Bays[0], dock.Bays[0]
		older.Saved, older.Description = git.SavedRefs+"older", "the older one"
		newer.Name = "work-2"
		dock.Bays = []manifest.Bay{older, newer}
	})
	if _, _, err := eng.SurfaceRestore("labs"); err != nil {
		t.Fatal(err)
	}
	bay, err := eng.BayShow("labs", was.ID)
	if err != nil {
		t.Fatal(err)
	}
	if bay.Description != "what it is for" || bay.Name != "work" {
		t.Errorf("opened %q, %q", bay.Name, bay.Description)
	}
	left := 0
	archived(t, eng, func(dock *manifest.Dock) {
		left = len(dock.Bays)
		if left != 1 || dock.Bays[0].Description != "the older one" {
			t.Errorf("the archive has %+v", dock.Bays)
		}
	})
}

func TestAClosedBayThatCannotOpenLeavesTheQueue(t *testing.T) {
	eng, _ := testEngine(t)
	closedBay(t, eng)
	archived(t, eng, func(dock *manifest.Dock) { dock.Bays = nil })
	if _, _, err := eng.SurfaceRestore("labs"); err == nil || !strings.Contains(err.Error(), "no closed bay") {
		t.Fatalf("%v", err)
	}
	if _, _, err := eng.SurfaceRestore("labs"); err != ErrNothingToRestore {
		t.Errorf("the second time: %v", err)
	}
	// One that a later try can open stays.
	was := closedBay(t, eng)
	if err := os.WriteFile(was.Path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := eng.SurfaceRestore("labs"); err == nil {
		t.Fatal("opened over a file")
	}
	if entries, err := eng.ListClosedEntries("labs"); err != nil || len(entries) != 1 {
		t.Errorf("the queue has %v, %v", entries, err)
	}
}

func TestAConversationThatGoesOnElsewhereIsNotResumed(t *testing.T) {
	file := filepath.Join(t.TempDir(), "c.jsonl")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	conversation := manifest.Conversation{Program: "claude", ID: "c", File: file}
	for name, c := range map[string]struct {
		why    string
		change func(eng *Engine, bay *manifest.Bay)
	}{
		"as it was": {"", func(*Engine, *manifest.Bay) {}},
		"in another pane": {"runs in another pane", func(eng *Engine, _ *manifest.Bay) {
			eng.RunningFresh = func() *running.List {
				return &running.List{Panes: []running.Pane{{Agent: &running.Agent{Program: "claude", Conversation: "c", File: file}}}}
			}
		}},
		"another login's copy in another pane": {"", func(eng *Engine, _ *manifest.Bay) {
			eng.RunningFresh = func() *running.List {
				return &running.List{Panes: []running.Pane{{Agent: &running.Agent{Program: "claude", Conversation: "c", File: "/other/c.jsonl"}}}}
			}
		}},
		"under another login": {"went on under another login", func(_ *Engine, bay *manifest.Bay) {
			bay.Left = []manifest.LeftConversation{{ID: "c", File: file}}
		}},
		"when what runs cannot be read": {"may run in another pane", func(eng *Engine, _ *manifest.Bay) {
			eng.RunningFresh = func() *running.List { return nil }
		}},
		"with no file": {"has no file", func(_ *Engine, bay *manifest.Bay) {
			bay.Surfaces[0].Conversation.File = file + ".gone"
		}},
	} {
		t.Run(name, func(t *testing.T) {
			eng, _ := testEngine(t)
			one := conversation
			bay := &manifest.Bay{ID: "b1", Surfaces: []manifest.Surface{{ID: 7, Name: "agent", Type: manifest.SurfaceTypeAgent, Agent: new("claude"), Conversation: &one}}}
			eng.RunningFresh = func() *running.List { return &running.List{} }
			c.change(eng, bay)
			startNew, why := eng.notResumable(bay)
			if got := strings.Join(why, ""); !strings.Contains(got, c.why) || (got == "") != (c.why == "") || startNew[7] != (c.why != "") {
				t.Errorf("new %v, because %q", startNew, got)
			}
			m, err := eng.LoadManifest()
			if err != nil {
				t.Fatal(err)
			}
			start, err := eng.startIn("labs", bay, &bay.Surfaces[0], "%9", "/w", m, startNew[7], func(string) {})
			if err != nil {
				t.Fatal(err)
			}
			if resumes := strings.Contains(start.Command, "--resume c") || strings.Contains(start.Command, "--continue"); resumes != (c.why == "") {
				t.Errorf("starts %q", start.Command)
			}
		})
	}
}

// An agent pane whose conversation is not known starts a new one, and not
// the newest one in the folder.
func TestAnAgentWithNoRecordedConversationStartsNew(t *testing.T) {
	eng, _ := testEngine(t)
	bay := &manifest.Bay{ID: "b1", Surfaces: []manifest.Surface{
		{ID: 7, Name: "agent", Type: manifest.SurfaceTypeAgent, Agent: new("claude")},
		{ID: 8, Name: "logs", Type: manifest.SurfaceTypeShell},
	}}
	startNew, why := eng.notResumable(bay)
	if len(why) != 0 || !startNew[7] || startNew[8] {
		t.Fatalf("new %v, because %v", startNew, why)
	}
	m, err := eng.LoadManifest()
	if err != nil {
		t.Fatal(err)
	}
	start, err := eng.startIn("labs", bay, &bay.Surfaces[0], "%9", "/w", m, startNew[7], func(string) {})
	if err != nil || strings.Contains(start.Command, "--continue") || strings.Contains(start.Command, "--resume") {
		t.Errorf("starts %+v, %v", start, err)
	}
}

// One restore passes over the bays that can never open, and opens the one
// that closed before them.
func TestUndoClosePassesOverWhatCanNeverOpen(t *testing.T) {
	eng, _ := testEngine(t)
	bays := []*manifest.Bay{}
	for range 3 {
		bay, err := eng.BayNew(BayNewOptions{Dock: "labs"})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(bay.Path, 0o755); err != nil {
			t.Fatal(err)
		}
		bays = append(bays, bay)
	}
	for _, bay := range bays {
		if err := eng.BayClose("labs", bay.ID, true); err != nil {
			t.Fatal(err)
		}
		if err := os.RemoveAll(bay.Path); err != nil {
			t.Fatal(err)
		}
	}
	archived(t, eng, func(dock *manifest.Dock) {
		dock.Bays = slices.DeleteFunc(dock.Bays, func(b manifest.Bay) bool { return b.ID != bays[0].ID })
	})
	entry, _, err := eng.SurfaceRestore("labs")
	if err != nil || entry == nil || entry.Bay != bays[0].ID {
		t.Fatalf("restored %+v, %v", entry, err)
	}
	if entries, err := eng.ListClosedEntries("labs"); err != nil || len(entries) != 0 {
		t.Errorf("the queue has %v, %v", entries, err)
	}
}
