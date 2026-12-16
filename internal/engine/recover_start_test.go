package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/running"
	"github.com/commonfabric/bay/internal/tmux"
)

// recoverBay makes a bay in dock labs with a claude agent pane and a
// shell pane, and returns it and the names of the two panes.
func recoverBay(t *testing.T, eng *Engine) (bay *manifest.Bay, agent, shell string) {
	t.Helper()
	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Agent: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	if err := eng.SurfaceAdd(SurfaceAddOptions{DockName: "labs", BayName: bay.ID, Type: manifest.SurfaceTypeShell, Name: "sh"}); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(bay.Path, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, s := range agentBay(t, eng, bay.ID).Surfaces {
		if s.Type == manifest.SurfaceTypeAgent {
			agent = s.Name
		}
	}
	return bay, agent, "sh"
}

func agentBay(t *testing.T, eng *Engine, id string) *manifest.Bay {
	t.Helper()
	m, err := eng.LoadManifest()
	if err != nil {
		t.Fatal(err)
	}
	for i := range m.Docks {
		for j := range m.Docks[i].Bays {
			if m.Docks[i].Bays[j].ID == id {
				return &m.Docks[i].Bays[j]
			}
		}
	}
	t.Fatalf("no bay %s", id)
	return nil
}

func startFor(t *testing.T, starts []Start, surface string) Start {
	t.Helper()
	for _, s := range starts {
		if s.Surface == surface {
			return s
		}
	}
	t.Fatalf("no start for %s in %+v", surface, starts)
	return Start{}
}

// Recovery resumes each pane's conversation that the list names, under
// its login: in the agent pane, and in a shell pane where one ran. With
// DeferStarts it types nothing until SendStart.
func TestRecover_ResumesFromList(t *testing.T) {
	eng, login := accountEngine(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	bay, agent, shell := recoverBay(t, eng)

	mock := eng.Tmux.(*tmux.Mock)
	mock.Reset()
	eng.RecoverFrom = &running.List{Panes: []running.Pane{
		{Dock: "labs", Bay: bay.ID, Surface: agent, Agent: &running.Agent{Program: "claude", Login: login, Conversation: "conv-a", Working: true}},
		{Dock: "labs", Bay: bay.ID, Surface: shell, Agent: &running.Agent{Program: "codex", Login: filepath.Join(home, ".codex"), Conversation: "conv-b"}},
	}}
	eng.DeferStarts = true
	results, err := eng.Recover()
	if err != nil {
		t.Fatal(err)
	}
	var starts []Start
	for _, r := range results {
		starts = append(starts, r.Starts...)
	}
	if len(starts) != 2 {
		t.Fatalf("starts = %+v", starts)
	}

	a := startFor(t, starts, agent)
	if want := "env CLAUDE_CONFIG_DIR='" + login + "' claude --resume conv-a"; a.Command != want || a.From != FromList || !a.Working || a.Shell || a.Pane == "" {
		t.Errorf("agent start = %+v, want command %q", a, want)
	}
	s := startFor(t, starts, shell)
	if want := "env -u CODEX_HOME codex resume conv-b"; s.Command != want || !s.Shell || s.Program != "codex" {
		t.Errorf("shell start = %+v, want command %q", s, want)
	}
	for _, c := range mock.Calls {
		if c.Method == "SendKeys" && strings.Contains(strings.Join(c.Args, " "), "resume") {
			t.Errorf("typed before SendStart: %v", c.Args)
		}
	}

	if err := eng.SendStart(a); err != nil {
		t.Fatal(err)
	}
	last := mock.Calls[len(mock.Calls)-1]
	if last.Method != "SendKeys" || last.Args[0] != a.Pane || last.Args[1] != a.Command {
		t.Errorf("SendStart call = %+v", last)
	}
}

// With no list, an agent pane resumes the conversation bay's record has,
// else its latest; a shell pane starts nothing. Without DeferStarts the
// start is typed at once.
func TestRecover_ResumesFromRecordOrLatest(t *testing.T) {
	eng, _ := testEngine(t)
	recorded, agent, _ := recoverBay(t, eng)
	other, _, _ := recoverBay(t, eng)
	if err := eng.withManifest(func(m *manifest.Manifest) error {
		for i := range m.Docks[0].Bays {
			b := &m.Docks[0].Bays[i]
			for j := range b.Surfaces {
				if b.ID == recorded.ID && b.Surfaces[j].Name == agent {
					b.Surfaces[j].Session = &manifest.AgentSession{Program: "claude", ID: "rec-id"}
				}
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	mock := eng.Tmux.(*tmux.Mock)
	mock.Reset()
	results, err := eng.Recover()
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range results {
		if len(r.Starts) != 0 {
			t.Errorf("starts returned without DeferStarts: %+v", r.Starts)
		}
	}
	var typed []string
	for _, c := range mock.Calls {
		if c.Method == "SendKeys" {
			typed = append(typed, c.Args[1])
		}
	}
	want := []string{"claude --resume rec-id", "claude --continue"}
	if strings.Join(typed, "|") != strings.Join(want, "|") {
		t.Errorf("typed %q, want %q (bays %s, %s)", typed, want, recorded.ID, other.ID)
	}
}

// A login that is the program's own folder is given by removing the
// variable; any other replaces what the agent's environment sets.
func TestWithLogin(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	env := launchEnvironment{set: []string{"A=1", "CLAUDE_CONFIG_DIR=/x"}}
	got := withLogin(env, "claude", "/y")
	if strings.Join(got.set, " ") != "A=1 CLAUDE_CONFIG_DIR=/y" || len(got.unset) != 0 {
		t.Errorf("other login: %+v", got)
	}
	got = withLogin(env, "claude", filepath.Join(home, ".claude")+"/")
	if strings.Join(got.set, " ") != "A=1" || strings.Join(got.unset, " ") != "CLAUDE_CONFIG_DIR" {
		t.Errorf("standard login: %+v", got)
	}
	if got := withLogin(env, "agy", "/z"); strings.Join(got.set, " ") != "A=1 CLAUDE_CONFIG_DIR=/x" {
		t.Errorf("agy: %+v", got)
	}
	if env.set[1] != "CLAUDE_CONFIG_DIR=/x" {
		t.Error("withLogin changed its argument")
	}
}

// When another program than the pane's agent ran in it, that program
// resumes as its own agent, without the pane's account.
func TestStartOf_OtherProgram(t *testing.T) {
	eng, _ := accountEngine(t)
	t.Setenv("HOME", t.TempDir())
	agent := "claude"
	s := &manifest.Surface{Name: "agent", Type: manifest.SurfaceTypeAgent, Agent: &agent, Account: "second"}
	bay := &manifest.Bay{ID: "b1", Item: "it"}
	eng.RecoverFrom = &running.List{Panes: []running.Pane{
		{Dock: "labs", Bay: "b1", Surface: "agent", Agent: &running.Agent{Program: "agy", Conversation: "g1"}},
	}}
	m, err := eng.LoadManifest()
	if err != nil {
		t.Fatal(err)
	}
	start, err := eng.startOf("labs", bay, s, "%9", m)
	if err != nil {
		t.Fatal(err)
	}
	if start.Command != "agy --conversation g1" || start.Program != "agy" || start.Item != "it" || start.Pane != "%9" {
		t.Errorf("start = %+v", start)
	}
}
