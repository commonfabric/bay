package cli

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/config"
	"github.com/commonfabric/bay/internal/engine"
	"github.com/commonfabric/bay/internal/occupant"
	"github.com/commonfabric/bay/internal/running"
)

// The agents start in batches. The gate command runs before each batch
// until it lets the batch start, and a pause follows each batch. What
// starts first, such as docket's view, waits for the first gate.
func TestBatchStarter(t *testing.T) {
	var events []string
	held := 2
	var out strings.Builder
	b := batchStarter{
		cfg: config.RecoverConfig{Gate: []string{"load-gate", "--check"}, BatchSize: 2, PauseSeconds: 7},
		w:   &out,
		send: func(s engine.Start) error {
			events = append(events, "start "+s.Bay)
			if s.Bay == "c" {
				return errors.New("no pane")
			}
			return nil
		},
		sleep: func(d time.Duration) { events = append(events, "sleep "+d.String()) },
		gate: func(_ context.Context, cmd []string) error {
			if held > 0 {
				held--
				events = append(events, "held")
				return errHeld
			}
			events = append(events, "gate")
			return nil
		},
	}
	notStarted := map[string]string{}
	sent := b.run(func() { events = append(events, "first") }, []engine.Start{{Dock: "d", Bay: "a"}, {Dock: "d", Bay: "b"}, {Dock: "d", Bay: "c", Surface: "x"}}, notStarted)
	want := "held|sleep 15s|held|sleep 15s|gate|first|start a|start b|sleep 7s|gate|start c"
	if got := strings.Join(events, "|"); got != want {
		t.Errorf("events:\n got %s\nwant %s", got, want)
	}
	if len(sent) != 2 || len(notStarted) != 1 || notStarted["d\x00c\x00x"] != "no pane" {
		t.Errorf("sent %+v, not started %q", sent, notStarted)
	}
	if strings.Count(out.String(), "Waiting until load-gate") != 1 {
		t.Errorf("output = %q", out.String())
	}
}

// A gate command that cannot be run is reported once, and the agents
// start without it.
func TestBatchStarter_GateFails(t *testing.T) {
	runs := 0
	var started int
	var out strings.Builder
	b := batchStarter{
		cfg:   config.RecoverConfig{Gate: []string{"nope"}, BatchSize: 1},
		w:     &out,
		send:  func(engine.Start) error { started++; return nil },
		sleep: func(time.Duration) {},
		gate: func(context.Context, []string) error {
			runs++
			return errors.New("running the gate command nope: not found")
		},
	}
	b.run(nil, []engine.Start{{}, {}, {}}, map[string]string{})
	if runs != 1 || started != 3 || !strings.Contains(out.String(), "starting the agents without it") {
		t.Errorf("runs %d, started %d, output %q", runs, started, out.String())
	}
}

// The report counts the starts by where their conversation came from,
// names the conversations that were working, and the agents of the list
// that were not started again, with why.
func TestReportRecovery(t *testing.T) {
	list := &running.List{Panes: []running.Pane{
		{Dock: "d", Bay: "b1", Surface: "agent", Agent: &running.Agent{Program: "claude", Conversation: "c1", Working: true}},
		{Dock: "d", Bay: "b2", Surface: "agent", Agent: &running.Agent{Program: "claude", Conversation: "c2"}},
		{Dock: "d", Bay: "b3", Surface: "agent", Agent: &running.Agent{Program: "agy"}},
		{Session: "notes", WindowName: "scratch", Agent: &running.Agent{Program: "codex", Conversation: "c4"}},
		{Session: "_docket-desk", WindowName: "desk", Agent: &running.Agent{Program: "claude", Conversation: "c5"}},
		{Dock: "d", Bay: "b6", Surface: "sh"},
	}}
	starts := []engine.Start{
		{Dock: "d", Bay: "b1", Surface: "agent", From: engine.FromList},
		{Dock: "d", Bay: "b7", Surface: "agent", From: engine.FromLatest},
	}
	var out strings.Builder
	list.Made = "2026-12-17T10:00:00Z"
	list.Panes = append(list.Panes,
		running.Pane{Dock: "d", Bay: "b9", Surface: "agent", Agent: &running.Agent{Program: "claude", Conversation: "c9", PID: 900}},
		running.Pane{Dock: "d", Bay: "b10", Surface: "agent", Agent: &running.Agent{Program: "claude", Conversation: "c10", PID: 1000}})
	procs := func() ([]occupant.Process, error) {
		return []occupant.Process{
			{PID: 900, Start: time.Date(2026, 12, 17, 9, 0, 0, 0, time.UTC)},
			{PID: 1000, Start: time.Date(2026, 12, 17, 11, 0, 0, 0, time.UTC)},
		}, nil
	}
	reportRecovery(&out, list, starts, map[string]string{
		"d\x00b8\x00agent": "no pane",
		"d\x00b2\x00agent": "its conversation is resumed in d/b1:agent",
	}, procs)
	got := out.String()
	for _, want := range []string{
		"Started 2 agents: 1 resumed from the list, 0 from bay's record, 1 at their latest conversation.",
		"warning: d/b8:agent was not started: no pane",
		"  d/b1:agent  claude c1\n",
		"  d/b2:agent  claude c2: its conversation is resumed in d/b1:agent",
		"  d/b3:agent  agy -: its conversation is not known",
		"  notes:scratch  codex c4: not a pane of a bay",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("report lacks %q:\n%s", want, got)
		}
	}
	if !strings.Contains(got, "  d/b10:agent  claude c10: its pane was not made again") {
		t.Errorf("an agent whose ID another process took later is not named:\n%s", got)
	}
	if strings.Contains(got, "c9") || strings.Contains(got, "c5") || strings.Contains(got, "d/b1:agent  claude c1:") {
		t.Errorf("report names the desk, or a resumed agent as missed:\n%s", got)
	}
}

// Each pane is started once, and each conversation in the first of its
// panes only; the others are recorded with the pane that has it.
func TestOneEach(t *testing.T) {
	starts := []engine.Start{
		{Dock: "d", Bay: "b1", Surface: "a", Pane: "%1", Program: "claude", Conversation: "c1"},
		{Dock: "d", Bay: "b1", Surface: "a", Pane: "%1", Program: "claude", Conversation: "c1"},
		{Dock: "d", Bay: "b2", Surface: "a", Pane: "%2", Program: "claude", Conversation: "c1"},
		{Dock: "d", Bay: "b3", Surface: "a", Pane: "%3", Program: "codex", Conversation: "c1"},
		{Dock: "d", Bay: "b4", Surface: "a", Pane: "%4", Program: "claude"},
		{Dock: "d", Bay: "b5", Surface: "a", Pane: "%5", Program: "claude"},
	}
	notStarted := map[string]string{}
	got := oneEach(starts, notStarted)
	var panes []string
	for _, s := range got {
		panes = append(panes, s.Pane)
	}
	if strings.Join(panes, " ") != "%1 %3 %4 %5" {
		t.Errorf("kept %v", panes)
	}
	if len(notStarted) != 1 || notStarted["d\x00b2\x00a"] != "its conversation is resumed in d/b1:a" {
		t.Errorf("not started: %q", notStarted)
	}
}
