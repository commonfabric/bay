package quota

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBuildPlan_PriorityAndSameProgramPreference(t *testing.T) {
	soon := now.Add(6 * time.Hour)
	later := now.Add(48 * time.Hour)
	cands := []Candidate{
		{Program: "claude", Account: "", Login: "/claude"},
		{Program: "claude", Account: "claude2", Login: "/claude2"},
		{Program: "codex", Account: "", Login: "/codex"},
		{Program: "antigravity", Account: "", Login: "/agy"},
	}
	readings := map[string]Reading{
		"/claude":  {Program: "claude", Login: "/claude", UsedPercent: 92, ResetsAt: soon, ReadAt: now},
		"/claude2": {Program: "claude", Login: "/claude2", UsedPercent: 40, ResetsAt: later, ReadAt: now},
		"/codex":   {Program: "codex", Login: "/codex", UsedPercent: 10, ResetsAt: soon, ReadAt: now},
		"/agy":     {Program: "antigravity", Login: "/agy", UsedPercent: 5, ResetsAt: later, ReadAt: now},
	}
	panes := []PaneInfo{
		{Dock: "bay", BayID: "b1", Surface: "agent", Item: "back-item", Area: "tooling", Level: "back", Group: "tooling", GroupShare: 20, Agent: "opus", Program: "claude", Login: "/claude"},
		{Dock: "bay", BayID: "b2", Surface: "agent", Item: "tool-front", Area: "tooling", Level: "front", Group: "tooling", GroupShare: 20, Agent: "opus", Program: "claude", Login: "/claude"},
		{Dock: "loom", BayID: "b3", Surface: "agent", Item: "core-front", Area: "people", Level: "front", Group: "core", GroupShare: 70, Agent: "opus", Program: "claude", Login: "/claude"},
		{Dock: "bay", BayID: "b4", Surface: "agent", Item: "watched", Area: "tooling", Level: "back", Group: "other", GroupShare: 10, OnScreen: true, Agent: "opus", Program: "claude", Login: "/claude"},
		{Dock: "loom", BayID: "b5", Surface: "agent", Item: "healthy", Area: "people", Level: "front", Group: "core", GroupShare: 70, Agent: "opus", Program: "claude", Login: "/claude2"},
	}
	plan := BuildPlan(PlanInput{
		Panes:      panes,
		Candidates: cands,
		Readings:   readings,
		Fallbacks:  []FallbackAgent{{Agent: "codex", Program: "codex"}, {Agent: "antigravity", Program: "antigravity"}},
		Threshold:  90,
		Now:        now,
	})

	if len(plan.Actions) != 4 {
		t.Fatalf("got %d actions, want 4 (healthy pane on /claude2 excluded): %+v", len(plan.Actions), plan.Actions)
	}
	// Expected order: watched (tier 0) -> core-front (tier 1, share 70) -> tool-front (tier 1, share 20) -> back-item (pause).
	wantItems := []string{"watched", "core-front", "tool-front", "back-item"}
	wantActions := []string{"migrate", "migrate", "migrate", "pause"}
	for i := range wantItems {
		if plan.Actions[i].Pane.Item != wantItems[i] || plan.Actions[i].Action != wantActions[i] {
			t.Errorf("action[%d] = (%s, %s), want (%s, %s)", i, plan.Actions[i].Pane.Item, plan.Actions[i].Action, wantItems[i], wantActions[i])
		}
	}
	// All three migrations prefer claude2 (same program) over codex even though codex resets sooner.
	// Claude-to-Claude commands include --fresh, and at 92% (>= FullAt) do not need --force.
	for i := 0; i < 3; i++ {
		a := plan.Actions[i]
		if !a.SameProgram || a.TargetAccount != "claude2" || a.TargetProgram != "claude" {
			t.Errorf("action[%d] target = (%s/%s same=%v), want claude/claude2", i, a.TargetProgram, a.TargetAccount, a.SameProgram)
		}
		if !strings.Contains(a.Command, "--account claude2 --fresh") || strings.Contains(a.Command, "--force") {
			t.Errorf("action[%d] command = %q, want --account claude2 --fresh without --force", i, a.Command)
		}
	}
	// Consolidated into 2 area escalations (people, tooling).
	if len(plan.Escalations) != 2 || plan.Escalations[0].Area != "people" || plan.Escalations[1].Area != "tooling" {
		t.Errorf("escalations = %+v, want [people, tooling]", plan.Escalations)
	}
}

func TestBuildPlan_FallbackWhenAllSameProgramFull(t *testing.T) {
	later := now.Add(48 * time.Hour)
	cands := []Candidate{
		{Program: "claude", Login: "/claude"},
		{Program: "claude", Account: "claude2", Login: "/claude2"},
		{Program: "codex", Login: "/codex"},
		{Program: "antigravity", Login: "/agy"},
	}
	readings := map[string]Reading{
		"/claude":  {Program: "claude", Login: "/claude", UsedPercent: 100, ResetsAt: later, ReadAt: now},
		"/claude2": {Program: "claude", Login: "/claude2", UsedPercent: 95, ResetsAt: later, ReadAt: now},
		"/codex":   {Program: "codex", Login: "/codex", UsedPercent: 91, ResetsAt: later, ReadAt: now},
		"/agy":     {Program: "antigravity", Login: "/agy", UsedPercent: 15, ResetsAt: later, ReadAt: now},
	}
	plan := BuildPlan(PlanInput{
		Panes: []PaneInfo{
			{Dock: "loom", BayID: "b1", Surface: "agent", Item: "core-front", Area: "people", Level: "front", Group: "core", GroupShare: 70, Agent: "opus", Program: "claude", Login: "/claude"},
		},
		Candidates: cands,
		Readings:   readings,
		Fallbacks:  []FallbackAgent{{Agent: "codex", Program: "codex"}, {Agent: "antigravity", Program: "antigravity"}},
		Threshold:  90,
		Now:        now,
	})
	if len(plan.Actions) != 1 {
		t.Fatalf("actions = %+v", plan.Actions)
	}
	a := plan.Actions[0]
	if a.Action != "migrate" || a.SameProgram || a.TargetAgent != "antigravity" || !strings.Contains(a.Command, "--agent antigravity") || strings.Contains(a.Command, "--fresh") {
		t.Errorf("fallback action = %+v, want migrate to antigravity without --fresh", a)
	}

	// Below-90% threshold (e.g. 85% with a login at 87%) adds --force so the
	// recommended command is accepted by bay sf move.
	readings["/claude"] = Reading{Program: "claude", Login: "/claude", UsedPercent: 87, ResetsAt: later, ReadAt: now}
	readings["/claude2"] = Reading{Program: "claude", Login: "/claude2", UsedPercent: 40, ResetsAt: later, ReadAt: now}
	lowPlan := BuildPlan(PlanInput{
		Panes: []PaneInfo{
			{Dock: "loom", BayID: "b1", Surface: "agent", Item: "core-front", Area: "people", Level: "front", Group: "core", GroupShare: 70, Agent: "opus", Program: "claude", Login: "/claude"},
		},
		Candidates: cands,
		Readings:   readings,
		Threshold:  85,
		Now:        now,
	})
	if len(lowPlan.Actions) != 1 || !strings.Contains(lowPlan.Actions[0].Command, "--fresh --force") {
		t.Errorf("low-threshold plan = %+v, want --fresh --force", lowPlan.Actions)
	}
}

func TestBuildPlan_StoppedClaudeSuggestsCarryOn(t *testing.T) {
	later := now.Add(48 * time.Hour)
	cands := []Candidate{
		{Program: "claude", Login: "/claude"},
		{Program: "claude", Account: "claude2", Login: "/claude2"},
		{Program: "codex", Login: "/codex"},
	}
	readings := map[string]Reading{
		"/claude":  {Program: "claude", Login: "/claude", UsedPercent: 60, ResetsAt: later, ReadAt: now},
		"/claude2": {Program: "claude", Login: "/claude2", UsedPercent: 20, ResetsAt: later, ReadAt: now},
		"/codex":   {Program: "codex", Login: "/codex", UsedPercent: 10, ResetsAt: later, ReadAt: now},
	}
	plan := BuildPlan(PlanInput{
		Panes: []PaneInfo{
			{Dock: "loom", BayID: "b1", Surface: "agent", Item: "stopped-item", Area: "people", Level: "front", Group: "core", GroupShare: 70, Agent: "claude", Program: "claude", Login: "/claude", AtLimit: true},
		},
		Candidates: cands,
		Readings:   readings,
		Fallbacks:  []FallbackAgent{{Agent: "codex", Program: "codex"}},
		Threshold:  90,
		Now:        now,
	})
	if len(plan.Actions) != 1 {
		t.Fatalf("actions = %+v, want 1", plan.Actions)
	}
	wantCmd := "bay sf carry-on agent --dock loom --bay b1 --account claude2"
	if plan.Actions[0].Command != wantCmd {
		t.Errorf("stopped Claude command = %q, want %q", plan.Actions[0].Command, wantCmd)
	}

	// When all other Claude logins are full too, fall back to codex via bay sf move.
	readings["/claude2"] = Reading{Program: "claude", Login: "/claude2", UsedPercent: 95, ResetsAt: later, ReadAt: now}
	fbPlan := BuildPlan(PlanInput{
		Panes: []PaneInfo{
			{Dock: "loom", BayID: "b1", Surface: "agent", Item: "stopped-item", Area: "people", Level: "front", Group: "core", GroupShare: 70, Agent: "claude", Program: "claude", Login: "/claude", AtLimit: true},
		},
		Candidates: cands,
		Readings:   readings,
		Fallbacks:  []FallbackAgent{{Agent: "codex", Program: "codex"}},
		Threshold:  90,
		Now:        now,
	})
	if len(fbPlan.Actions) != 1 || fbPlan.Actions[0].Command != "bay sf move agent --dock loom --bay b1 --agent codex" {
		t.Errorf("fallback stopped Claude = %+v", fbPlan.Actions)
	}
}

func TestLoadSharesAndGroupFor(t *testing.T) {
	path := filepath.Join(t.TempDir(), "shares.json")
	raw := `{"groups":{"core":{"share":70,"items":["people"],"docks":["loom"]},"tooling":{"share":20,"items":["tooling"],"docks":["bay"]},"other":{"share":10,"items":[],"docks":[]}}}`
	if err := os.WriteFile(path, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	groups, err := LoadShares(path)
	if err != nil {
		t.Fatal(err)
	}
	if name, share := GroupFor([]string{"bug", "people"}, "bay", groups); name != "core" || share != 70 {
		t.Errorf("GroupFor(people) = (%s, %v), want (core, 70)", name, share)
	}
	if name, share := GroupFor([]string{"unknown"}, "bay", groups); name != "tooling" || share != 20 {
		t.Errorf("GroupFor(bay dock) = (%s, %v), want (tooling, 20)", name, share)
	}
	if name, share := GroupFor(nil, "", groups); name != "other" || share != 10 {
		t.Errorf("GroupFor(none) = (%s, %v), want (other, 10)", name, share)
	}
}
