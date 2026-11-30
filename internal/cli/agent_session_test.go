package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/engine"
	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/manifest/manifesttest"
	"github.com/commonfabric/bay/internal/occupant"
)

func TestRunAgentSession(t *testing.T) {
	eng, mockTmux, pids := whoFixtureTmux(t)
	pane := ""
	for _, s := range sessionBay(t, eng).Surfaces {
		pane = s.Tmux.PaneID
	}
	mockTmux.SetCurrentPaneID(pane)
	started := time.Date(2026, 11, 30, 8, 0, 0, 0, time.UTC)
	sys := &whoFakeSystem{
		procs: []occupant.Process{
			{PID: pids["shell"], PPID: 1, Comm: "-zsh"},
			{PID: 500, PPID: pids["shell"], Comm: "claude", Start: started},
			{PID: 501, PPID: 500, Comm: "sh"},
			{PID: 600, PPID: 501, Comm: "claude"},
			{PID: 601, PPID: 600, Comm: "sh"},
		},
	}
	run := func(caller int, event, id string) {
		t.Helper()
		in := strings.NewReader(`{"session_id":"` + id + `","transcript_path":"/t/` + id + `.jsonl"}`)
		if err := runAgentSession(eng, sys, agentSessionHook{CallerPID: caller, Event: event, Login: "/home/u/.claude2", In: in, Now: started}); err != nil {
			t.Fatal(err)
		}
	}
	got := func() string {
		s := sessionBay(t, eng).FindSurface("shell").Session
		if s == nil {
			return ""
		}
		return s.ID
	}

	run(501, "start", "one")
	want := manifest.AgentSession{Program: "claude", Login: "/home/u/.claude2", ID: "one", Transcript: "/t/one.jsonl", PID: 500, Start: started.Unix(), ReportedAt: started.Unix()}
	if s := sessionBay(t, eng).FindSurface("shell").Session; s == nil || *s != want {
		t.Fatalf("session = %+v, want %+v", s, want)
	}
	if run(601, "start", "nested"); got() != "one" {
		t.Errorf("a claude run by an agent's tool replaced the session: %q", got())
	}
	if run(601, "end", "one"); got() != "one" {
		t.Errorf("a claude run by an agent's tool ended the session: %q", got())
	}
	run(501, "start", "two")
	if run(501, "end", "one"); got() != "two" {
		t.Errorf("a late end removed a newer session: %q", got())
	}
	if run(501, "end", "two"); got() != "" {
		t.Errorf("session left after its end: %q", got())
	}
}

// A Claude that another agent runs does not hold the pane.
func TestRunAgentSession_UnderAnotherAgent(t *testing.T) {
	eng, mockTmux, pids := whoFixtureTmux(t)
	mockTmux.SetCurrentPaneID(sessionBay(t, eng).FindSurface("shell").Tmux.PaneID)
	sys := &whoFakeSystem{procs: []occupant.Process{
		{PID: pids["shell"], PPID: 1, Comm: "-zsh"},
		{PID: 500, PPID: pids["shell"], Comm: "/opt/bin/codex"},
		{PID: 501, PPID: 500, Comm: "sh"},
		{PID: 502, PPID: 501, Comm: "claude"},
	}}
	err := runAgentSession(eng, sys, agentSessionHook{CallerPID: 502, Event: "start", Login: "/l", In: strings.NewReader(`{"session_id":"x"}`)})
	if s := sessionBay(t, eng).FindSurface("shell").Session; err != nil || s != nil {
		t.Errorf("err = %v, session = %+v, want none", err, s)
	}
}

// Bay starts an agent before it saves the agent's pane.
func TestRunAgentSession_PaneSavedLater(t *testing.T) {
	eng, mockTmux, pids := whoFixtureTmux(t)
	bay := sessionBay(t, eng)
	t.Chdir(bay.Path)
	pane := bay.FindSurface("shell").Tmux.PaneID
	mockTmux.SetCurrentPaneID(pane)
	setPane := func(id string) error {
		m, err := eng.LoadManifest()
		if err != nil {
			return err
		}
		m.FindDock("labs").FindBayByID("b1001").FindSurface("shell").Tmux.PaneID = id
		return manifesttest.Save(filepath.Join(bay.Path, "..", "..", "..", "manifest.json"), m)
	}
	if err := setPane("%none"); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		time.Sleep(200 * time.Millisecond)
		done <- setPane(pane)
	}()
	sys := &whoFakeSystem{procs: shellWithClaude(pids["shell"], 500)}
	err := runAgentSession(eng, sys, agentSessionHook{CallerPID: 500, Event: "start", Login: "/l", In: strings.NewReader(`{"session_id":"x"}`), Wait: 10 * time.Second})
	if e := <-done; e != nil || err != nil {
		t.Fatal(e, err)
	}
	if s := sessionBay(t, eng).FindSurface("shell").Session; s == nil || s.ID != "x" {
		t.Errorf("session = %+v, want x", s)
	}
	// Outside a dock's folder there is nothing to wait for.
	t.Chdir(t.TempDir())
	mockTmux.SetCurrentPaneID("%unknown")
	begin := time.Now()
	err = runAgentSession(eng, sys, agentSessionHook{CallerPID: 500, Event: "start", In: strings.NewReader(`{"session_id":"x"}`), Wait: 10 * time.Second})
	if err != nil || time.Since(begin) > 5*time.Second {
		t.Errorf("err = %v after %s", err, time.Since(begin))
	}
}

// The command holds whatever other settings and hooks the user has.
func TestAddClaudeHook(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	if err := os.WriteFile(filepath.Join(dir, "shared.json"), []byte(`{"n":12345678901234567890,"a":"x && y > z","hooks":{"SessionStart":[{"hooks":[{"type":"command","command":"mine"}]}]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("shared.json", path); err != nil {
		t.Fatal(err)
	}
	command := agentSessionCommand("SessionStart")
	if claudeHookHasCommand(path, "SessionStart", command) {
		t.Error("the user's own hook was taken for bay's")
	}
	if err := addClaudeHook(path, "SessionStart", command); err != nil {
		t.Fatal(err)
	}
	if !claudeHookHasCommand(path, "SessionStart", command) || !claudeHookHasCommand(path, "SessionStart", "mine") {
		t.Error("a hook is missing")
	}
	data, _ := os.ReadFile(filepath.Join(dir, "shared.json"))
	for _, want := range []string{"12345678901234567890", "x && y > z"} {
		if !strings.Contains(string(data), want) {
			t.Errorf("%q changed:\n%s", want, data)
		}
	}
	if fi, err := os.Lstat(path); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Error("the link was replaced")
	}
	for content, ok := range map[string]bool{"null": true, "{}": true, `{"hooks":[]}`: false, "": false, `{"hooks":{"SessionStart":"x"}}`: false} {
		p := filepath.Join(t.TempDir(), "settings.json")
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		err := addClaudeHook(p, "SessionStart", command)
		after, _ := os.ReadFile(p)
		if (err == nil) != ok || !ok && string(after) != content {
			t.Errorf("%q: err = %v, then %q", content, err, after)
		}
	}
}

func sessionBay(t *testing.T, eng *engine.Engine) *manifest.Bay {
	t.Helper()
	m, err := eng.LoadManifest()
	if err != nil {
		t.Fatal(err)
	}
	return m.FindDock("labs").FindBayByID("b1001")
}

func TestClaudeLogin(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, tc := range []struct{ name, dir, want string }{
		{"set", filepath.Join(home, ".claude2"), filepath.Join(home, ".claude2")},
		{"not set", "", filepath.Join(home, ".claude")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("CLAUDE_CONFIG_DIR", tc.dir)
			got, err := claudeLogin()
			if err != nil || got != tc.want {
				t.Errorf("claudeLogin() = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}
