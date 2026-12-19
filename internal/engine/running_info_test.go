package engine

import (
	"errors"
	"os"
	"testing"

	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/occupant"
	"github.com/commonfabric/bay/internal/running"
	"github.com/commonfabric/bay/internal/tmux"
)

// startWatcher runs a check before each command that is started in a pane.
type startWatcher struct {
	tmux.Interface
	check func(pane string)
}

func (w startWatcher) RespawnPane(pane, cwd, command string, env []string) error {
	w.check(pane)
	return w.Interface.RespawnPane(pane, cwd, command, env)
}

func (w startWatcher) SendKeys(pane, keys string) error {
	w.check(pane)
	return w.Interface.SendKeys(pane, keys)
}

// Recovery starts commands in the panes it makes, and not in a shell's or
// in a pane that is still there.
func TestRecover_StartsInMadePanes(t *testing.T) {
	eng, _ := testEngine(t)
	mock := eng.Tmux.(*tmux.Mock)
	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Agent: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(bay.Path, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []manifest.SurfaceType{manifest.SurfaceTypeCmd, manifest.SurfaceTypeEditor, manifest.SurfaceTypeShell} {
		if err := eng.SurfaceAdd(SurfaceAddOptions{DockName: "labs", BayName: bay.ID, Type: kind, Command: "x", Name: string(kind), SplitDir: "v"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := mock.KillSession("labs"); err != nil {
		t.Fatal(err)
	}
	started := 0
	eng.Tmux = startWatcher{mock, func(string) { started++ }}
	if _, err := eng.Recover(); err != nil {
		t.Fatal(err)
	}
	if started != 3 {
		t.Errorf("%d commands started, want 3", started)
	}

	// A pane made again in a window that is still there.
	started = 0
	m, _ := eng.LoadManifest()
	cmd := m.FindDock("labs").FindBayByID(bay.ID).FindSurface(string(manifest.SurfaceTypeCmd))
	if err := mock.KillPane(cmd.Tmux.PaneID); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.Recover(); err != nil {
		t.Fatal(err)
	}
	if started != 1 {
		t.Errorf("%d commands started in the window that was there, want 1", started)
	}
}

// Surfaces whose panes are not in the window take the panes that are there,
// in order.
func TestRecover_TakesPanesInOrder(t *testing.T) {
	eng, _ := testEngine(t)
	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Shell: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(bay.Path, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := eng.SurfaceAdd(SurfaceAddOptions{DockName: "labs", BayName: bay.ID, Type: manifest.SurfaceTypeShell, Name: "two", SplitDir: "v"}); err != nil {
		t.Fatal(err)
	}
	m, err := eng.LoadManifest()
	if err != nil {
		t.Fatal(err)
	}
	surfaces := m.FindDock("labs").FindBayByID(bay.ID).Surfaces
	one, two := surfaces[0].Tmux.PaneID, surfaces[1].Tmux.PaneID
	surfaces[0].Tmux.PaneID, surfaces[1].Tmux.PaneID = "%x", "%y"
	outcome := eng.recoverDockBays(m.FindDock("labs"), m)
	if surfaces[0].Tmux.PaneID != one || surfaces[1].Tmux.PaneID != two || !outcome.changed {
		t.Errorf("panes %s, %s, want %s, %s", surfaces[0].Tmux.PaneID, surfaces[1].Tmux.PaneID, one, two)
	}
}

// What is shown names the agent that the newest list names for a pane, while
// its process runs, and the archive keeps the conversation of a closed bay.
func TestRunningShownAndArchived(t *testing.T) {
	eng, _ := testEngine(t)
	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Shell: true})
	if err != nil {
		t.Fatal(err)
	}
	agent := &running.Agent{Program: "claude", PID: 500, Login: "/l", Conversation: "x", File: "/l/x.jsonl"}
	eng.Running = func() *running.List {
		return &running.List{Panes: []running.Pane{{Dock: "labs", Bay: bay.ID, Surface: "shell", Agent: agent}}}
	}
	claude := []occupant.Process{{PID: 500, Comm: "/opt/bin/claude"}}
	for name, tc := range map[string]struct {
		procs []occupant.Process
		err   error
		want  bool
	}{
		"running":           {claude, nil, true},
		"gone":              {nil, nil, false},
		"another program":   {[]occupant.Process{{PID: 500, Comm: "zsh"}}, nil, false},
		"cannot be checked": {nil, errors.New("ps"), false},
	} {
		eng.processes = func() ([]occupant.Process, error) { return tc.procs, tc.err }
		info, err := eng.BayInfoByName("labs", bay.ID)
		if err != nil || (info.Surfaces[0].Running != nil) != tc.want {
			t.Errorf("%s: show: %v, %+v", name, err, info.Surfaces[0].Running)
		}
		docks, err := eng.List()
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range docks {
			for _, b := range d.Bays {
				if b.ID == bay.ID && (b.Surfaces[0].Running != nil) != tc.want {
					t.Errorf("%s: tree: %+v", name, b.Surfaces[0].Running)
				}
			}
		}
	}
	eng.processes = func() ([]occupant.Process, error) { return nil, nil }
	if err := eng.BayClose("labs", bay.ID, true); err != nil {
		t.Fatal(err)
	}
	archive, err := manifest.LoadArchive(eng.archivePath)
	if err != nil {
		t.Fatal(err)
	}
	want := manifest.Conversation{Program: "claude", Login: "/l", ID: "x", File: "/l/x.jsonl"}
	if c := archive.FindDock("labs").FindBayByID(bay.ID).Surfaces[0].Conversation; c == nil || *c != want {
		t.Errorf("archive: %+v", c)
	}
}

// A pane that the list does not name keeps the conversation that the
// record holds for it; one that the list names with no conversation has
// none.
func TestClosedConversation_KeepsTheRecordsWhenTheListHasNone(t *testing.T) {
	recorded := &manifest.Conversation{Program: "claude", Login: "/l", ID: "old"}
	s := &manifest.Surface{Name: "agent", Conversation: recorded}
	if got := closedConversation(&running.List{}, "labs", "b1", s); got != recorded {
		t.Errorf("not in the list: %+v, want the recorded %+v", got, recorded)
	}
	if got := closedConversation(nil, "labs", "b1", s); got != recorded {
		t.Errorf("no list: %+v, want the recorded %+v", got, recorded)
	}
	shell := &running.List{Panes: []running.Pane{{Dock: "labs", Bay: "b1", Surface: "agent"}}}
	if got := closedConversation(shell, "labs", "b1", s); got != nil {
		t.Errorf("named with no agent: %+v, want none", got)
	}
	quiet := &running.List{Panes: []running.Pane{{Dock: "labs", Bay: "b1", Surface: "agent", Agent: &running.Agent{Program: "claude"}}}}
	if got := closedConversation(quiet, "labs", "b1", s); got != nil {
		t.Errorf("named with an agent with no conversation: %+v, want none", got)
	}
	list := &running.List{Panes: []running.Pane{{Dock: "labs", Bay: "b1", Surface: "agent", Agent: &running.Agent{Program: "claude", Login: "/l", Conversation: "new"}}}}
	if got := closedConversation(list, "labs", "b1", s); got == nil || got.ID != "new" {
		t.Errorf("in the list: %+v, want the list's", got)
	}
}
