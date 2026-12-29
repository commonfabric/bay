package engine

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/panes"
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

	mock := mockOf(eng)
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
	var typed []tmux.Call
	for _, c := range mock.Calls {
		if c.Method == "SendKeys" {
			typed = append(typed, c)
		}
	}
	if len(typed) == 0 || typed[len(typed)-1].Args[0] != a.Pane || typed[len(typed)-1].Args[1] != a.Command {
		t.Errorf("SendStart typed %+v", typed)
	}
}

// With no list, an agent pane resumes its latest conversation and a shell
// pane starts nothing. Without DeferStarts the start is typed at once.
func TestRecover_ResumesLatest(t *testing.T) {
	eng, _ := testEngine(t)
	recoverBay(t, eng)
	recoverBay(t, eng)

	mock := mockOf(eng)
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
	want := []string{"claude --continue", "claude --continue"}
	if strings.Join(typed, "|") != strings.Join(want, "|") {
		t.Errorf("typed %q, want %q", typed, want)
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
	start, err := eng.startOf("labs", bay, s, "%9", "/w", m, func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	if start.Command != "agy --conversation g1" || start.Program != "agy" || start.Item != "it" || start.Pane != "%9" {
		t.Errorf("start = %+v", start)
	}
}

// A recovery that stops before it types the agents' commands leaves their
// panes marked, and the next one starts them though it makes no pane.
// Once a command is typed, its pane is no longer marked.
func TestRecover_StartsWhatAnEarlierOneLeft(t *testing.T) {
	eng, login := accountEngine(t)
	t.Setenv("HOME", t.TempDir())
	bay, agent, _ := recoverBay(t, eng)
	mock := mockOf(eng)
	if err := mock.KillSession("labs"); err != nil {
		t.Fatal(err)
	}
	eng.RecoverFrom = &running.List{Panes: []running.Pane{
		{Dock: "labs", Bay: bay.ID, Surface: agent, Agent: &running.Agent{Program: "claude", Login: login, Conversation: "conv-a"}},
	}}
	eng.DeferStarts = true
	collect := func() []Start {
		t.Helper()
		results, err := eng.Recover()
		if err != nil {
			t.Fatal(err)
		}
		var starts []Start
		for _, r := range results {
			starts = append(starts, r.Starts...)
		}
		return starts
	}
	first := collect()
	if len(first) != 1 {
		t.Fatalf("first recovery: %+v", first)
	}
	again := collect()
	if len(again) != 1 || again[0].Pane != first[0].Pane || again[0].Command != first[0].Command {
		t.Fatalf("a recovery after one that stopped: %+v, want %+v", again, first)
	}
	if err := eng.SendStart(again[0]); err != nil {
		t.Fatal(err)
	}
	if mark, _ := mock.GetPaneOption(again[0].Pane, panes.PendingStartMarker); mark != "" {
		t.Errorf("the pane is still marked after its command was typed: %q", mark)
	}
	if after := collect(); len(after) != 0 {
		t.Errorf("a recovery after the agents started: %+v", after)
	}
}

// A start is typed only at a shell prompt: a pane where another program
// runs, such as an agent someone started there, gets nothing and loses
// its mark.
func TestSendStart_OnlyAtAShell(t *testing.T) {
	eng, _ := testEngine(t)
	mock := mockOf(eng)
	bay, agent, _ := recoverBay(t, eng)
	pane := ""
	for _, s := range agentBay(t, eng, bay.ID).Surfaces {
		if s.Name == agent {
			pane = s.Tmux.PaneID
		}
	}
	if err := mock.SetPaneOption(pane, panes.PendingStartMarker, "1"); err != nil {
		t.Fatal(err)
	}
	mock.SetPaneCommand(pane, "claude")
	before := len(mock.Calls)
	err := eng.SendStart(Start{Pane: pane, Command: "claude --resume x"})
	if err == nil || !strings.Contains(err.Error(), "claude runs in the pane") {
		t.Errorf("err = %v", err)
	}
	for _, c := range mock.Calls[before:] {
		if c.Method == "SendKeys" {
			t.Errorf("typed into a pane where claude runs: %v", c.Args)
		}
	}
	if mark, _ := mock.GetPaneOption(pane, panes.PendingStartMarker); mark != "" {
		t.Errorf("mark = %q", mark)
	}
	for _, shell := range []string{"zsh", "-zsh", "bash", "/bin/sh"} {
		if !isShell(shell) {
			t.Errorf("%s is not a shell", shell)
		}
	}
}

// A conversation that works in another folder than the pane's is resumed
// there when the folder exists; one whose file is gone is not resumed,
// and the agent pane starts its latest conversation.
func TestStartOf_FolderAndGoneFile(t *testing.T) {
	eng, _ := testEngine(t)
	t.Setenv("HOME", t.TempDir())
	agent := "claude"
	s := &manifest.Surface{Name: "agent", Type: manifest.SurfaceTypeAgent, Agent: &agent}
	bay := &manifest.Bay{ID: "b1"}
	sub := filepath.Join(t.TempDir(), "sub dir")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "c.jsonl")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	m, err := eng.LoadManifest()
	if err != nil {
		t.Fatal(err)
	}
	var warned []string
	warn := func(w string) { warned = append(warned, w) }

	eng.RecoverFrom = &running.List{Panes: []running.Pane{{Dock: "labs", Bay: "b1", Surface: "agent", Agent: &running.Agent{Program: "claude", Conversation: "c", File: file, Folder: sub}}}}
	start, err := eng.startOf("labs", bay, s, "%9", "/w", m, warn)
	if err != nil {
		t.Fatal(err)
	}
	if want := "cd '" + sub + "' && claude --resume c"; start.Command != want {
		t.Errorf("command %q, want %q", start.Command, want)
	}
	eng.RecoverFrom.Panes[0].Agent.Folder = "/w"
	if start, _ := eng.startOf("labs", bay, s, "%9", "/w", m, warn); start.Command != "claude --resume c" {
		t.Errorf("in the pane's own folder: %q", start.Command)
	}
	eng.RecoverFrom.Panes[0].Agent.File = file + ".gone"
	start, err = eng.startOf("labs", bay, s, "%9", "/w", m, warn)
	if err != nil {
		t.Fatal(err)
	}
	if start.Command != "claude --continue" || start.From != FromLatest || len(warned) != 1 || !strings.Contains(warned[0], "is gone") {
		t.Errorf("gone file: %+v, warned %q", start, warned)
	}
}

// An agent pane under a login other than the default is resumed with the
// setting that keeps its memories in the default login's folder.
func TestStartOf_SharesMemory(t *testing.T) {
	eng, _ := accountEngine(t)
	t.Setenv("HOME", t.TempDir())
	eng.SharedMemory = func(login, main, cwd string) (string, error) { return "/main/memory", nil }
	agent := "claude"
	s := &manifest.Surface{Name: "agent", Type: manifest.SurfaceTypeAgent, Agent: &agent, Account: "second"}
	bay := &manifest.Bay{ID: "b1"}
	m, err := eng.LoadManifest()
	if err != nil {
		t.Fatal(err)
	}
	for name, list := range map[string]*running.List{
		"from the list": {Panes: []running.Pane{{Dock: "labs", Bay: "b1", Surface: "agent", Agent: &running.Agent{Program: "claude", Conversation: "c"}}}},
		"latest":        nil,
	} {
		eng.RecoverFrom = list
		start, err := eng.startOf("labs", bay, s, "%9", "/w", m, func(string) {})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(start.Command, `--settings '{"autoMemoryDirectory":"/main/memory"}'`) {
			t.Errorf("%s: %q", name, start.Command)
		}
	}
}

// A resumed conversation shares the memories of the login the list
// names, in the folder it ran in, whatever the pane's account.
func TestStartOf_SharesTheListsLoginMemory(t *testing.T) {
	eng, second := accountEngine(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	var asked []string
	eng.SharedMemory = func(login, main, cwd string) (string, error) {
		asked = append(asked, login+" "+cwd)
		return "/main/memory", nil
	}
	m, err := eng.LoadManifest()
	if err != nil {
		t.Fatal(err)
	}
	agent := "claude"
	folder := t.TempDir()
	for _, c := range []struct {
		name    string
		surface manifest.Surface
		login   string
		want    bool
	}{
		{"a shell pane, second login", manifest.Surface{Name: "agent", Type: manifest.SurfaceTypeShell}, second, true},
		{"an agent pane of second, standard login", manifest.Surface{Name: "agent", Type: manifest.SurfaceTypeAgent, Agent: &agent, Account: "second"}, filepath.Join(home, ".claude"), false},
	} {
		asked = nil
		eng.RecoverFrom = &running.List{Panes: []running.Pane{{Dock: "labs", Bay: "b1", Surface: "agent",
			Agent: &running.Agent{Program: "claude", Login: c.login, Conversation: "c", Folder: folder}}}}
		start, err := eng.startOf("labs", &manifest.Bay{ID: "b1"}, &c.surface, "%9", "/w", m, func(string) {})
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(start.Command, `--settings '{"autoMemoryDirectory":"/main/memory"}'`); got != c.want {
			t.Errorf("%s: %q", c.name, start.Command)
		}
		if c.want && (len(asked) != 1 || asked[0] != second+" "+folder) {
			t.Errorf("%s: asked %v", c.name, asked)
		}
	}
}

// The desk's conversation shares its login's memories in the folder it
// ran in; with no folder, or under a login the config does not name, it
// shares none.
func TestResumeCommand_SharesTheDesksLoginMemory(t *testing.T) {
	eng, second := accountEngine(t)
	t.Setenv("HOME", t.TempDir())
	var asked []string
	eng.SharedMemory = func(login, main, cwd string) (string, error) {
		asked = append(asked, login+" "+cwd)
		return "/main/memory", nil
	}
	folder := t.TempDir()
	for _, c := range []struct {
		name          string
		login, folder string
		want          bool
	}{
		{"second login, its folder", second, folder, true},
		{"second login, no folder", second, "", false},
		{"a login the config does not name", t.TempDir(), folder, false},
	} {
		asked = nil
		cmd, err := eng.ResumeCommand(&running.Agent{Program: "claude", Login: c.login, Conversation: "c", Folder: c.folder})
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(cmd, `--settings '{"autoMemoryDirectory":"/main/memory"}'`); got != c.want {
			t.Errorf("%s: %q", c.name, cmd)
		}
		if want := []string{second + " " + folder}; c.want && !slices.Equal(asked, want) {
			t.Errorf("%s: asked %v, want %v", c.name, asked, want)
		}
		if !c.want && len(asked) != 0 {
			t.Errorf("%s: asked %v", c.name, asked)
		}
	}
}
