package cli

import (
	"bufio"
	"errors"
	"fmt"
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
	"github.com/commonfabric/bay/internal/tmux"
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
	run(501, "start", "one") // as compaction reports it
	if s := sessionBay(t, eng).FindSurface("shell").Session; s == nil || *s != want {
		t.Fatalf("after a second start: session = %+v, want %+v", s, want)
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

// A Claude that has the pane's environment but does not run in it.
func TestRunAgentSession_NotThePanesClaude(t *testing.T) {
	for name, inPane := range map[string]bool{"another Claude in the pane": true, "none in the pane": false} {
		eng, mockTmux, pids := whoFixtureTmux(t)
		mockTmux.SetCurrentPaneID(sessionBay(t, eng).FindSurface("shell").Tmux.PaneID)
		sys := &whoFakeSystem{procs: []occupant.Process{
			{PID: pids["shell"], PPID: 1, Comm: "-zsh"},
			{PID: 900, PPID: 1, Comm: "claude"},
			{PID: 901, PPID: 900, Comm: "sh"},
		}}
		if inPane {
			sys.procs = append(sys.procs, occupant.Process{PID: 500, PPID: pids["shell"], Comm: "claude"})
		}
		err := runAgentSession(eng, sys, agentSessionHook{CallerPID: 901, Event: "start", Login: "/l", In: strings.NewReader(`{"session_id":"x"}`)})
		if s := sessionBay(t, eng).FindSurface("shell").Session; err != nil || s != nil {
			t.Errorf("%s: err = %v, session = %+v, want none", name, err, s)
		}
	}
}

// Bay starts an agent before it saves the agent's pane.
func TestRunAgentSession_PaneSavedLater(t *testing.T) {
	eng, mockTmux, pids := whoFixtureTmux(t)
	bay := sessionBay(t, eng)
	t.Chdir(bay.Path)
	pane := bay.FindSurface("shell").Tmux.PaneID
	mockTmux.SetCurrentPaneID(pane)
	if err := mockTmux.SetPaneOption(pane, engine.LaunchedPaneOption, "1"); err != nil {
		t.Fatal(err)
	}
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
		mark func(value string)
		t    *testing.T
		eng  *engine.Engine
	}
	for name, tc := range map[string]struct {
		change func(f *fixture)
		waits  bool
	}{
		"new pane":         {func(f *fixture) {}, true},
		"old pane":         {func(f *fixture) { f.sys.procs[0].Start = f.now.Add(-time.Minute) }, false},
		"a second ahead":   {func(f *fixture) { f.sys.procs[0].Start = f.now.Add(time.Second) }, true},
		"started later":    {func(f *fixture) { f.sys.procs[0].Start = f.now.Add(time.Minute) }, false},
		"end":              {func(f *fixture) { f.hook.Event = "end" }, false},
		"outside the dock": {func(f *fixture) { f.t.Chdir(f.t.TempDir()) }, true},
		"not bay's pane":   {func(f *fixture) { f.mark("") }, false},
		"mark unreadable":  {func(f *fixture) { f.eng.Tmux = noPaneOptions{f.eng.Tmux} }, true},
		"a dock's, marked": {func(f *fixture) { f.move("%none", true) }, true},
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
			f := &fixture{t: t, eng: eng, now: now, sys: &whoFakeSystem{procs: shellWithClaude(pids["shell"], 500)}}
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
			f.mark = func(value string) {
				if err := mockTmux.SetPaneOption(pane, engine.LaunchedPaneOption, value); err != nil {
					t.Fatal(err)
				}
			}
			f.mark("1")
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

// noPaneOptions is a tmux that has no options on panes.
type noPaneOptions struct{ tmux.Interface }

func (noPaneOptions) GetPaneOption(pane, option string) (string, error) {
	return "", errors.New("unknown flag -p")
}

// An entry is the hook only when it runs at every start, or every end.
func TestSettingsHaveHook_Matcher(t *testing.T) {
	for matcher, want := range map[string][2]bool{ // start, end
		``:                                  {true, true},
		`"matcher":null,`:                   {true, true},
		`"matcher":"",`:                     {true, true},
		`"matcher":"*",`:                    {true, true},
		`"matcher":".*",`:                   {true, true},
		`"matcher":"startup",`:              {false, false},
		`"matcher":"startup|resume",`:       {false, false},
		`"matcher":"startup|resume|clear",`: {false, false},
		`"matcher":"clear|resume|compact|startup",`: {true, false},
		`"matcher":"start|resume|clear|compact",`:   {false, false},
		`"matcher":"(",`: {false, false},
		`"matcher":7,`:   {false, false},
	} {
		for i, event := range []string{"start", "end"} {
			name := []string{"SessionStart", "SessionEnd"}[i]
			data := `{"hooks":{"` + name + `":[{` + matcher + `"hooks":[{"type":"command","command":"/x/bay agent-session ` + event + `"}]}]}}`
			if got := settingsHaveHook([]byte(data), name, "bay agent-session "+event); got != want[i] {
				t.Errorf("%s %s: got %v, want %v", name, matcher, got, want[i])
			}
		}
	}
}

// A start in a pane that recovery has not saved is recorded by the pane's
// address, at once and for the pane's own Claude only.
func TestRunAgentSession_ByAddress(t *testing.T) {
	const wait = 400 * time.Millisecond
	for name, tc := range map[string]struct {
		address string
		caller  int
		want    string
		waits   bool
	}{
		"held":             {`{"dock":"labs","bay":"b1001","surface":%d,"session":%q,"pane":"%%none","run":"r"}`, 500, "x", false},
		"of another run":   {`{"dock":"labs","bay":"b1001","surface":%d,"session":%q,"pane":"%%none","run":"q"}`, 500, "", true},
		"of another pane":  {`{"dock":"labs","bay":"b1001","surface":%d,"session":%q,"pane":"%%other","run":"r"}`, 500, "", true},
		"none":             {"", 500, "", true},
		"another's Claude": {`{"dock":"labs","bay":"b1001","surface":%d,"session":%q,"pane":"%%none","run":"r"}`, 901, "", true},
	} {
		t.Run(name, func(t *testing.T) {
			eng, mockTmux, pids := whoFixtureTmux(t)
			bay := sessionBay(t, eng)
			s := bay.FindSurface("shell")
			pane := s.Tmux.PaneID
			mockTmux.SetCurrentPaneID(pane)
			m, err := eng.LoadManifest()
			if err != nil {
				t.Fatal(err)
			}
			d := m.FindDock("labs")
			address := tc.address
			if address != "" {
				address = fmt.Sprintf(address, s.ID, d.SessionID)
			}
			d.FindBayByID("b1001").FindSurface("shell").Tmux.PaneID = "%none"
			if err := manifesttest.Save(filepath.Join(bay.Path, "..", "..", "..", "manifest.json"), m); err != nil {
				t.Fatal(err)
			}
			for option, value := range map[string]string{engine.LaunchedPaneOption: "1", tmux.PaneAddressOption: address} {
				if err := mockTmux.SetPaneOption(pane, option, value); err != nil {
					t.Fatal(err)
				}
			}
			if err := mockTmux.SetSessionOption("labs", tmux.RecoveryOption, "r"); err != nil {
				t.Fatal(err)
			}
			now := time.Now()
			sys := &whoFakeSystem{procs: shellWithClaude(pids["shell"], 500)}
			sys.procs[0].Start = now
			sys.procs = append(sys.procs, occupant.Process{PID: 900, PPID: 1, Comm: "claude"}, occupant.Process{PID: 901, PPID: 900, Comm: "sh"})
			run := func(event string) {
				t.Helper()
				err := runAgentSession(eng, sys, agentSessionHook{CallerPID: tc.caller, Event: event, Login: "/l", In: strings.NewReader(`{"session_id":"x","transcript_path":"/t"}`), Now: now, Wait: wait})
				if err != nil {
					t.Fatal(err)
				}
			}
			begin := time.Now()
			run("start")
			if took := time.Since(begin); (took >= wait) != tc.waits {
				t.Errorf("took %s, waits = %v", took, tc.waits)
			}
			got := sessionBay(t, eng).FindSurface("shell").Session
			if (tc.want == "") != (got == nil) {
				t.Fatalf("session = %+v, want %q", got, tc.want)
			}
			if got == nil {
				return
			}
			want := manifest.AgentSession{Program: "claude", Login: "/l", ID: "x", Transcript: "/t", PID: 500, Start: got.Start, ReportedAt: now.Unix()}
			if *got != want {
				t.Errorf("session = %+v, want %+v", *got, want)
			}
			run("end")
			if s := sessionBay(t, eng).FindSurface("shell").Session; s != nil {
				t.Errorf("after the end: %+v", s)
			}
		})
	}
}

// A report by address that cannot be stored is an error, and is not tried
// another way.
func TestRunAgentSession_ByAddressLocked(t *testing.T) {
	eng, mockTmux, pids := whoFixtureTmux(t)
	bay := sessionBay(t, eng)
	s := bay.FindSurface("shell")
	mockTmux.SetCurrentPaneID(s.Tmux.PaneID)
	path := filepath.Join(bay.Path, "..", "..", "..", "manifest.json")
	m, err := eng.LoadManifest()
	if err != nil {
		t.Fatal(err)
	}
	d := m.FindDock("labs")
	address := fmt.Sprintf(`{"dock":"labs","bay":"b1001","surface":%d,"session":%q,"pane":"%%none","run":"r"}`, s.ID, d.SessionID)
	for _, err := range []error{
		mockTmux.SetPaneOption(s.Tmux.PaneID, tmux.PaneAddressOption, address),
		mockTmux.SetSessionOption("labs", tmux.RecoveryOption, "r"),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	d.FindBayByID("b1001").FindSurface("shell").Tmux.PaneID = "%none"
	if err := manifesttest.Save(path, m); err != nil {
		t.Fatal(err)
	}
	sys := &whoFakeSystem{procs: shellWithClaude(pids["shell"], 500)}
	err = manifest.WithLock(path, func() error {
		return runAgentSession(eng, sys, agentSessionHook{CallerPID: 500, Event: "start", Login: "/l", In: strings.NewReader(`{"session_id":"x"}`), Now: time.Now()})
	})
	if !errors.Is(err, manifest.ErrLocked) {
		t.Errorf("err = %v, want ErrLocked", err)
	}
}

// How many tmux commands a hook costs in a pane that bay does not know.
func TestRunAgentSession_TmuxCallsInAnUnknownPane(t *testing.T) {
	for event, want := range map[string]int{"start": 2, "end": 1} {
		eng, mockTmux, pids := whoFixtureTmux(t)
		windowID, err := mockTmux.NewWindow("labs", "by hand", "")
		if err != nil {
			t.Fatal(err)
		}
		panes, err := mockTmux.ListPanes(windowID)
		if err != nil {
			t.Fatal(err)
		}
		mockTmux.SetCurrentPaneID(panes[0].ID)
		_ = pids
		sys := &whoFakeSystem{procs: shellWithClaude(panes[0].PID, 500)}
		now := time.Now()
		sys.procs[0].Start = now
		mockTmux.Calls = nil
		if err := runAgentSession(eng, sys, agentSessionHook{CallerPID: 500, Event: event, Login: "/l", In: strings.NewReader(`{"session_id":"x"}`), Now: now, Wait: time.Second}); err != nil {
			t.Fatal(err)
		}
		if len(mockTmux.Calls) != want {
			t.Errorf("%s: %d tmux calls, want %d: %v", event, len(mockTmux.Calls), want, mockTmux.Calls)
		}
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
		path := filepath.Join(bay.Path, "..", "..", "..", "manifest.json")
		before, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		err = manifest.WithLock(path, func() error {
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
		if after, err := os.ReadFile(path); err != nil || string(after) != string(before) {
			t.Errorf("%s: the manifest changed: %v\n%s", event, err, after)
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
	for content, ok := range map[string]bool{"null": true, "{}": true, `{"hooks":[]}`: false, "": false, `{"hooks":{"SessionStart":"x"}}`: false, `{"hooks":{"SessionStart":{}}}`: false,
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

// Only the entry is added, laid out like what is around it.
func TestAddClaudeHook_KeepsTheRest(t *testing.T) {
	one := func(indent, unit, nl string) string {
		u := func(n int) string { return nl + indent + strings.Repeat(unit, n) }
		return "{" + u(1) + `"hooks": [` + u(2) + "{" + u(3) + `"type": "command",` + u(3) + `"command": "C",` + u(3) + `"timeout": 5` + u(2) + "}" + u(1) + "]" + u(0) + "}"
	}
	const compact = `{"hooks":[{"type":"command","command":"C","timeout":5}]}`
	// @ is where the entry goes; the text given for it is added there.
	for name, tc := range map[string]struct{ in, add string }{
		"tabs":          {"{\n\t\"a\": [1, 2],\n\t\"b\": 1.50@\n}\n", ",\n\t\"hooks\": {\n\t\t\"E\": [\n\t\t\t" + one("\t\t\t", "\t", "\n") + "\n\t\t]\n\t}"},
		"four spaces":   {"{\n    \"hooks\": {\n        \"E\": [@]\n    }\n}", "\n            " + one("            ", "    ", "\n") + "\n        "},
		"crlf":          {"{\r\n  \"hooks\": {\r\n    \"E\": [\r\n      {}@\r\n    ]\r\n  }\r\n}\r\n", ",\r\n      " + one("      ", "  ", "\r\n")},
		"one line":      {`{"a":1,"hooks":{"E":[@]}}`, compact},
		"one-line list": {"{\n  \"hooks\": {\"E\": [{}@]}\n}\n", "," + compact},
		"spaces":        {`{"hooks": {"a": [], "E": [{}, {}@] } }`, ", " + compact},
		"keys":          {`{"\u0061\ud800\/":"\ud800","<&>":1E+2,"":{"x":1,"x":2},"hooks":{"\u0062":[1.0] @}}`, ""},
		"escaped name":  {`{"ho\u006fks":{"E":[@]}}`, compact},
		"only case":     {`{"Hooks":1,"hooks":{"e":[],"E":[@]}}`, compact},
	} {
		if name == "keys" { // the space stays after what is added
			tc.in, tc.add = strings.Replace(tc.in, " @", "@ ", 1), `,"E":[`+compact+`]`
		}
		p := filepath.Join(t.TempDir(), "settings.json")
		if err := os.WriteFile(p, []byte(strings.Replace(tc.in, "@", "", 1)), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := addClaudeHook(p, "E", "C", 5); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		got, _ := os.ReadFile(p)
		if want := strings.Replace(tc.in, "@", tc.add, 1); string(got) != want {
			t.Errorf("%s:\n got %q\nwant %q", name, got, want)
		}
	}
}

// A null is replaced by what is added, and nothing else is.
func TestAddClaudeHook_Null(t *testing.T) {
	const entry = `[{"hooks":[{"type":"command","command":"C","timeout":5}]}]`
	for in, want := range map[string]string{
		`{"a":1,"hooks":null,"b":null}`:             `{"a":1,"hooks":{"E":` + entry + `},"b":null}`,
		`{"a":1,"hooks":{"D":null,"E":null},"b":2}`: `{"a":1,"hooks":{"D":null,"E":` + entry + `},"b":2}`,
	} {
		p := filepath.Join(t.TempDir(), "settings.json")
		if err := os.WriteFile(p, []byte(in), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := addClaudeHook(p, "E", "C", 5); err != nil {
			t.Errorf("%s: %v", in, err)
		}
		if got, _ := os.ReadFile(p); string(got) != want {
			t.Errorf("%s:\n got %s\nwant %s", in, got, want)
		}
	}
}

// An entry is added once, though two setups have both found it missing.
func TestAddClaudeHook_Once(t *testing.T) {
	const ours = "bay agent-session start 2>/dev/null || true"
	for have, same := range map[string]bool{
		ours:                         true,
		"bay agent-session start":    true,
		"bay  agent-session   start": true,
		"/usr/local/bin/bay agent-session start 2>/dev/null": true,
		`"$HOME/go/bin/bay" agent-session start || true`:     true,
		`[ -n "$TMUX" ] && bay agent-session start`:          true,
		"sh -c 'bay agent-session start'":                    true,
		"x;bay agent-session start>/dev/null":                true,
		"bay agent-session end":                              false,
		"bay agent-session started":                          false,
		"mybay agent-session start":                          false,
		"bay agent-sessions start":                           false,
		"bay who":                                            false,
	} {
		p := filepath.Join(t.TempDir(), "settings.json")
		if err := addClaudeHook(p, "SessionStart", have, 5); err != nil {
			t.Fatal(err)
		}
		before, _ := os.ReadFile(p)
		if got := claudeHookHasCommand(p, "SessionStart", ours); got != same {
			t.Errorf("%q: found = %v, want %v", have, got, same)
		}
		if err := addClaudeHook(p, "SessionStart", ours, 5); err != nil {
			t.Fatal(err)
		}
		if after, _ := os.ReadFile(p); (string(after) == string(before)) != same {
			t.Errorf("%q: then\n%s", have, after)
		}
	}
}

// An entry of another type does not run its command.
func TestClaudeHookHasCommand_Type(t *testing.T) {
	for kind, want := range map[string]bool{"command": true, "prompt": false} {
		data := `{"hooks":{"E":[{"matcher":"m","hooks":[{"type":"` + kind + `","command":"C"}]}]}}`
		if got := settingsHaveHook([]byte(data), "E", "C"); got != want {
			t.Errorf("%s: %v, want %v", kind, got, want)
		}
	}
}

func TestAddClaudeHook_EmptyFile(t *testing.T) {
	for _, content := range []string{"", " \n\t\r\n"} {
		p := filepath.Join(t.TempDir(), "settings.json")
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		err := addClaudeHook(p, "E", "C", 5)
		if after, _ := os.ReadFile(p); err == nil || !strings.Contains(err.Error(), "is empty") || string(after) != content {
			t.Errorf("%q: err = %v, then %q", content, err, after)
		}
	}
}

// A file that a rename would not treat like a write is refused.
func TestAddClaudeHook_Refuses(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root can write a read-only file")
	}
	for name, prepare := range map[string]func(dir, path string) error{
		"read-only file":      func(_, path string) error { return os.Chmod(path, 0o400) },
		"read-only directory": func(dir, _ string) error { return os.Chmod(dir, 0o500) },
		"hard link":           func(dir, path string) error { return os.Link(path, filepath.Join(dir, "other")) },
	} {
		dir := t.TempDir()
		path := filepath.Join(dir, "settings.json")
		if err := os.WriteFile(path, []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := prepare(dir, path); err != nil {
			t.Fatal(err)
		}
		err := addClaudeHook(path, "E", "C", 5)
		_ = os.Chmod(dir, 0o700)
		if data, _ := os.ReadFile(path); err == nil || string(data) != "{}" {
			t.Errorf("%s: err = %v, then %q", name, err, data)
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
