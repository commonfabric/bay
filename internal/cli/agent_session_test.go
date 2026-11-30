package cli

import (
	"strings"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/engine"
	"github.com/commonfabric/bay/internal/manifest"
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
		env: map[int]map[string]string{500: {"CLAUDE_CONFIG_DIR": "/home/u/.claude2"}},
	}
	run := func(caller int, event, id string) {
		t.Helper()
		in := strings.NewReader(`{"session_id":"` + id + `","transcript_path":"/t/` + id + `.jsonl"}`)
		if err := runAgentSession(eng, sys, caller, event, in, started); err != nil {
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

func sessionBay(t *testing.T, eng *engine.Engine) *manifest.Bay {
	t.Helper()
	m, err := eng.LoadManifest()
	if err != nil {
		t.Fatal(err)
	}
	return m.FindDock("labs").FindBayByID("b1001")
}
