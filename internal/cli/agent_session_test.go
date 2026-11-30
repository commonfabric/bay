package cli

import (
	"bufio"
	"errors"
	"io"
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
	mockTmux.SetCurrentPaneID(sessionBay(t, eng).FindSurface("shell").Tmux.PaneID)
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
	now := time.Now()
	sys.procs[0].Start = now
	err := runAgentSession(eng, sys, agentSessionHook{CallerPID: 500, Event: "start", Login: "/l", In: strings.NewReader(`{"session_id":"x"}`), Now: now, Wait: 10 * time.Second})
	if e := <-done; e != nil || err != nil {
		t.Fatal(e, err)
	}
	if s := sessionBay(t, eng).FindSurface("shell").Session; s == nil || s.ID != "x" {
		t.Errorf("session = %+v, want x", s)
	}
}

// A start waits for a pane to be saved only when bay may be about to save it.
func TestRunAgentSession_Waits(t *testing.T) {
	const wait = 400 * time.Millisecond
	type fixture struct {
		sys  *whoFakeSystem
		hook agentSessionHook
		now  time.Time
		move func(pane string, dockPane bool)
		t    *testing.T
	}
	for name, tc := range map[string]struct {
		change func(f *fixture)
		waits  bool
	}{
		"new pane":           {func(f *fixture) {}, true},
		"old pane":           {func(f *fixture) { f.sys.procs[0].Start = f.now.Add(-time.Minute) }, false},
		"end":                {func(f *fixture) { f.hook.Event = "end" }, false},
		"outside the dock":   {func(f *fixture) { f.t.Chdir(f.t.TempDir()) }, false},
		"a pane of the dock": {func(f *fixture) { f.move("%none", true) }, false},
		"under claude": {func(f *fixture) {
			f.sys.procs = append(f.sys.procs, occupant.Process{PID: 600, PPID: 500, Comm: "claude"})
			f.hook.CallerPID = 600
		}, false},
		"under codex": {func(f *fixture) {
			f.sys.procs = append(f.sys.procs, occupant.Process{PID: 700, PPID: f.sys.procs[0].PID, Comm: "codex"}, occupant.Process{PID: 701, PPID: 700, Comm: "claude"})
			f.hook.CallerPID = 701
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			eng, mockTmux, pids := whoFixtureTmux(t)
			bay := sessionBay(t, eng)
			t.Chdir(bay.Path)
			pane := bay.FindSurface("shell").Tmux.PaneID
			mockTmux.SetCurrentPaneID(pane)
			now := time.Now()
			f := &fixture{t: t, now: now, sys: &whoFakeSystem{procs: shellWithClaude(pids["shell"], 500)}}
			f.sys.procs[0].Start = now
			f.hook = agentSessionHook{CallerPID: 500, Event: "start", Login: "/l", In: strings.NewReader(`{"session_id":"x"}`), Now: now, Wait: wait}
			f.move = func(id string, dockPane bool) {
				m, err := eng.LoadManifest()
				if err != nil {
					t.Fatal(err)
				}
				d := m.FindDock("labs")
				d.FindBayByID("b1001").FindSurface("shell").Tmux.PaneID = id
				if dockPane {
					d.Surfaces = append(d.Surfaces, manifest.Surface{ID: 9, Name: "dock-edit", Type: manifest.SurfaceTypeShell, Backend: manifest.SurfaceBackendTmux, Tmux: &manifest.TmuxAttrs{PaneID: pane, LayoutGroup: 1}})
				}
				if err := manifesttest.Save(filepath.Join(bay.Path, "..", "..", "..", "manifest.json"), m); err != nil {
					t.Fatal(err)
				}
			}
			f.move("%none", false)
			tc.change(f)
			begin := time.Now()
			if err := runAgentSession(eng, f.sys, f.hook); err != nil {
				t.Fatal(err)
			}
			if took := time.Since(begin); (took >= wait) != tc.waits {
				t.Errorf("took %s, waits = %v", took, tc.waits)
			}
		})
	}
}

// A hook gives up when another process holds the manifest.
func TestRunAgentSession_Locked(t *testing.T) {
	eng, mockTmux, pids := whoFixtureTmux(t)
	bay := sessionBay(t, eng)
	mockTmux.SetCurrentPaneID(bay.FindSurface("shell").Tmux.PaneID)
	sys := &whoFakeSystem{procs: shellWithClaude(pids["shell"], 500)}
	for _, event := range []string{"start", "end"} {
		if event == "end" {
			if err := eng.RecordSession("labs", "b1001", "shell", manifest.AgentSession{ID: "x"}); err != nil {
				t.Fatal(err)
			}
		}
		err := manifest.WithLock(filepath.Join(bay.Path, "..", "..", "..", "manifest.json"), func() error {
			done := make(chan error, 1)
			go func() {
				done <- runAgentSession(eng, sys, agentSessionHook{CallerPID: 500, Event: event, Login: "/l", In: strings.NewReader(`{"session_id":"x"}`)})
			}()
			select {
			case err := <-done:
				return err
			case <-time.After(5 * time.Second):
				t.Error("the hook still waits")
				return nil
			}
		})
		if !errors.Is(err, manifest.ErrLocked) {
			t.Errorf("%s: err = %v, want ErrLocked", event, err)
		}
	}
}

func TestAgentSessionCommand(t *testing.T) {
	for event, want := range map[string]string{
		"SessionStart": "bay agent-session start 2>/dev/null || true",
		"SessionEnd":   "bay agent-session end 2>/dev/null || true",
	} {
		if got := agentSessionCommand(event); got != want {
			t.Errorf("%s: %q, want %q", event, got, want)
		}
	}
}

// Setup changes the two lists and nothing else, and not the order of keys.
func TestInstallSessionHooks(t *testing.T) {
	home, bin := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	run := func(answer string) { installSessionHooks(bufio.NewReader(strings.NewReader(answer))) }
	shared := filepath.Join(home, "shared.json")
	before := `{
  "zfirst": 1.50,
  "env": {
    "A": "<b>&'\"$(x)\u00e9"
  },
  "hooks": {
    "Stop": [],
    "SessionStart": [
      {
        "matcher": "startup",
        "hooks": [
          {
            "timeout": 5,
            "type": "command",
            "command": "mine"
          }
        ]
      }
    ]
  },
  "alast": true
}
`
	group := func(event string) string {
		return `      {
        "hooks": [
          {
            "type": "command",
            "command": "bay agent-session ` + event + ` 2>/dev/null || true",
            "timeout": 5
          }
        ]
      }
`
	}
	want := strings.Replace(before, "      }\n    ]\n  },\n", "      },\n"+group("start")+"    ],\n    \"SessionEnd\": [\n"+group("end")+"    ]\n  },\n", 1)
	if err := os.WriteFile(shared, []byte(before), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(home, ".claude", "settings.json")
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(shared, link); err != nil {
		t.Fatal(err)
	}
	check := func(want string) {
		t.Helper()
		data, err := os.ReadFile(shared)
		if err != nil || string(data) != want {
			t.Fatalf("err = %v, settings:\n%s\nwant:\n%s", err, data, want)
		}
		if fi, err := os.Stat(shared); err != nil || fi.Mode().Perm() != 0o600 {
			t.Errorf("mode = %v, %v", fi.Mode(), err)
		}
		if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
			t.Error("the link was replaced")
		}
		if files, _ := os.ReadDir(home); len(files) != 2 {
			t.Errorf("files left beside the settings: %v", files)
		}
	}
	run("n\n")
	check(before)
	old, err := os.Open(shared)
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	run("\n")
	check(want)
	if data, _ := io.ReadAll(old); string(data) != before {
		t.Error("the file was written in place")
	}
	run("\n")
	check(want)

	// A link to nothing is refused, and nothing is made.
	if err := os.Remove(shared); err != nil {
		t.Fatal(err)
	}
	run("\n")
	if _, err := os.Stat(shared); !os.IsNotExist(err) {
		t.Errorf("stat = %v", err)
	}
	if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Error("the link was replaced")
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
	if err := addClaudeHook(path, "SessionStart", command, 5); err != nil {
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
	for content, ok := range map[string]bool{"null": true, "{}": true, `{"hooks":[]}`: false, "": false, `{"hooks":{"SessionStart":"x"}}`: false,
		`{"a":1} trailing`: false, "{\"a\":1}\n{\"b\":2}": false, `{"a":1,"a":2}`: false, `[]`: false} {
		p := filepath.Join(t.TempDir(), "settings.json")
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		err := addClaudeHook(p, "SessionStart", command, 5)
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
	t.Chdir(t.TempDir())
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, dir, want string }{
		{"set", filepath.Join(home, ".claude2"), filepath.Join(home, ".claude2")},
		{"not set", "", filepath.Join(home, ".claude")},
		{"relative", "x/../.claude2/", filepath.Join(cwd, ".claude2")},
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
