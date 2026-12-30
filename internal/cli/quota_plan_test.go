package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/config"
	"github.com/commonfabric/bay/internal/engine"
	"github.com/commonfabric/bay/internal/quota"
	"github.com/commonfabric/bay/internal/running"
)

func TestBuildLiveQuotaPlan_FindsLiveAgentPanes(t *testing.T) {
	eng, _, _, dir := testNavEngine(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	claudeMain := filepath.Join(home, ".claude")
	claudeSecond := filepath.Join(home, ".claude2")
	for _, d := range []string{claudeMain, claudeSecond} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	eng.Config.Accounts = map[string]config.AccountConfig{
		"claude2": {Program: "claude", ConfigDir: "~/.claude2"},
	}

	docketDir := filepath.Join(dir, "docket")
	t.Setenv("DOCKET_STATE", docketDir)
	for name, body := range map[string]string{
		"tooling": `{"name":"tooling","kind":"area","status":"open","level":"front"}`,
		"front-1": `{"name":"front-1","kind":"goal","status":"open","level":"front","parent":"tooling"}`,
		"back-1":  `{"name":"back-1","kind":"goal","status":"open","level":"back","parent":"tooling"}`,
	} {
		itemDir := filepath.Join(docketDir, "items", name)
		if err := os.MkdirAll(itemDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(itemDir, "item.json"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := eng.BayNew(engine.BayNewOptions{Dock: "labs", Agent: "claude", Item: "front-1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.BayNew(engine.BayNewOptions{Dock: "labs", Agent: "claude", Item: "back-1"}); err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	store := quota.Store{Path: filepath.Join(dir, "quota.json")}
	if err := store.Save(quota.Reading{
		Program: "claude", Login: claudeMain, UsedPercent: 95,
		ResetsAt: now.Add(24 * time.Hour), ReadAt: now, Source: "request",
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.Save(quota.Reading{
		Program: "claude", Login: claudeSecond, UsedPercent: 20,
		ResetsAt: now.Add(48 * time.Hour), ReadAt: now, Source: "request",
	}); err != nil {
		t.Fatal(err)
	}

	plan, _, err := buildLiveQuotaPlan(eng, store, filepath.Join(dir, "missing-shares.json"), nil, 90, now)
	if err != nil {
		t.Fatalf("buildLiveQuotaPlan: %v", err)
	}
	if len(plan.Actions) != 2 {
		t.Fatalf("got %d actions, want 2: %+v", len(plan.Actions), plan.Actions)
	}
	if plan.Actions[0].Pane.Item != "front-1" || plan.Actions[0].Action != "migrate" || !strings.Contains(plan.Actions[0].Command, "--account claude2 --fresh") {
		t.Errorf("action[0] = %+v, want migrate front-1 to claude2 with --fresh", plan.Actions[0])
	}
	if plan.Actions[1].Pane.Item != "back-1" || plan.Actions[1].Action != "pause" {
		t.Errorf("action[1] = %+v, want pause back-1", plan.Actions[1])
	}

	// When front-1's Claude transcript ends in an active usage-limit notice,
	// buildLiveQuotaPlan recommends bay sf carry-on before move --fresh.
	tr := filepath.Join(dir, "stopped.jsonl")
	limLine := `{"type":"assistant","error":"rate_limit","timestamp":"2026-12-19T09:50:00Z","message":{"content":[{"type":"text","text":"You've hit your weekly limit · resets Dec 21 at 2am (UTC)"}]}}` + "\n"
	if err := os.WriteFile(tr, []byte(limLine), 0o600); err != nil {
		t.Fatal(err)
	}
	m, err := eng.LoadManifest()
	if err != nil {
		t.Fatal(err)
	}
	frontBay := m.FindDock("labs").Bays[0]
	eng.Running = func() *running.List {
		return &running.List{
			Panes: []running.Pane{{
				Dock: "labs", Bay: frontBay.ID, Surface: "agent",
				Agent: &running.Agent{Program: running.Claude, Login: claudeMain, File: tr},
			}},
		}
	}
	limitPlan, _, err := buildLiveQuotaPlan(eng, store, filepath.Join(dir, "missing-shares.json"), nil, 90, now)
	if err != nil {
		t.Fatalf("buildLiveQuotaPlan (at limit): %v", err)
	}
	if len(limitPlan.Actions) < 1 || !strings.HasPrefix(limitPlan.Actions[0].Command, "bay sf carry-on ") {
		t.Errorf("stopped Claude action[0] = %+v, want bay sf carry-on", limitPlan.Actions)
	}
}

// Each pane falls back by its own dock's settings and its own program, not
// by those of the dock where the command runs.
func TestBuildLiveQuotaPlan_FallbackIsThatOfThePane(t *testing.T) {
	eng, _, _, dir := testNavEngine(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("DOCKET_STATE", filepath.Join(dir, "docket"))
	claudeMain, codexMain := filepath.Join(home, ".claude"), filepath.Join(home, ".codex")
	for _, d := range []string{claudeMain, codexMain} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	bay, err := eng.BayNew(engine.BayNewOptions{Dock: "labs", Agent: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	m, err := eng.LoadManifest()
	if err != nil {
		t.Fatal(err)
	}
	pane := m.FindDock("labs").FindBayByID(bay.ID).Surfaces[0].Tmux.PaneID
	now := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	store := quota.Store{Path: filepath.Join(dir, "quota.json")}
	save := func(program, login string, used float64) {
		t.Helper()
		if err := store.Save(quota.Reading{Program: program, Login: login, UsedPercent: used, ResetsAt: now.Add(24 * time.Hour), ReadAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	save("claude", claudeMain, 20)
	save("codex", codexMain, 95)
	build := func() quota.Plan {
		t.Helper()
		plan, _, err := buildLiveQuotaPlan(eng, store, filepath.Join(dir, "none.json"), map[string]bool{pane: true}, 90, now)
		if err != nil {
			t.Fatal(err)
		}
		return plan
	}

	eng.Config.DefaultAgent = "claude"
	eng.Config.FallbackAgents = []string{"codex"}
	if plan := build(); len(plan.Actions) != 1 || plan.Actions[0].Action != "wait" {
		t.Errorf("fallback_agents names no other program: %+v; want the pane to wait", plan.Actions)
	}
	eng.Config.Docks = map[string]config.DockConfig{"labs": {FallbackAgents: []string{"codex", "claude"}}}
	if plan := build(); len(plan.Actions) != 1 || plan.Actions[0].TargetAgent != "claude" {
		t.Errorf("the dock's fallback_agents names claude: %+v; want a move to claude", plan.Actions)
	}

	// A Codex that its own session file shows stopped at a limit is in the
	// plan, whatever the login's reading says.
	save("codex", codexMain, 30)
	if plan := build(); len(plan.Actions) != 0 {
		t.Errorf("codex below the threshold: %+v; want no action", plan.Actions)
	}
	file := filepath.Join(dir, "rollout.jsonl")
	lines := fmt.Sprintf(`{"type":"event_msg","payload":{"type":"token_count","rate_limits":{"limit_id":"codex","primary":{"used_percent":100,"window_minutes":10080,"resets_at":%d}}}}
{"timestamp":"2026-12-19T09:00:00Z","type":"event_msg","payload":{"type":"task_complete","error":{"codex_error_info":"usage_limit_exceeded"}}}
`, now.Add(time.Hour).Unix())
	if err := os.WriteFile(file, []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
	for found, want := range map[string]int{running.FoundOpenFile: 1, running.FoundNewest: 0} {
		eng.Running = func() *running.List {
			return &running.List{Panes: []running.Pane{{
				Dock: "labs", Bay: bay.ID, Surface: "agent",
				Agent: &running.Agent{Program: running.Codex, Login: codexMain, File: file, Found: found},
			}}}
		}
		if plan := build(); len(plan.Actions) != want {
			t.Errorf("stopped codex, file found by %s: %+v; want %d actions", found, plan.Actions, want)
		}
	}
}

// planBay is a bay of agent on an engine with the logins main, the default
// one, and two, each with the stored use given, and the plan for it.
func planBay(t *testing.T, accounts map[string]config.AccountConfig, mainUsed, twoUsed float64) (eng *engine.Engine, ids []string, home string, build func() quota.Plan) {
	t.Helper()
	eng, _, _, dir := testNavEngine(t)
	home = t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("DOCKET_STATE", filepath.Join(dir, "docket"))
	now := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	store := quota.Store{Path: filepath.Join(dir, "quota.json")}
	for name, used := range map[string]float64{".claude": mainUsed, ".claude2": twoUsed} {
		login := filepath.Join(home, name)
		if err := os.MkdirAll(login, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := store.Save(quota.Reading{Program: "claude", Login: login, UsedPercent: used, ResetsAt: now.Add(24 * time.Hour), ReadAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	eng.Config.Accounts = accounts
	for _, account := range []string{"two", ""} {
		bay, err := eng.BayNew(engine.BayNewOptions{Dock: "labs", Agent: "claude", Account: account})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, bay.ID)
	}
	return eng, ids, home, func() quota.Plan {
		t.Helper()
		m, err := eng.LoadManifest()
		if err != nil {
			t.Fatal(err)
		}
		pane := m.FindDock("labs").FindBayByID(ids[0]).Surfaces[0].Tmux.PaneID
		plan, _, err := buildLiveQuotaPlan(eng, store, filepath.Join(dir, "none.json"), map[string]bool{pane: true}, 90, now)
		if err != nil {
			t.Fatal(err)
		}
		return plan
	}
}

func accountTwo() map[string]config.AccountConfig {
	return map[string]config.AccountConfig{"two": {Program: "claude", ConfigDir: "~/.claude2"}}
}

// The plan names the default login in the command, so that the command does
// not choose again.
func TestBuildLiveQuotaPlan_NamesTheDefaultLogin(t *testing.T) {
	eng, ids, home, build := planBay(t, accountTwo(), 20, 95)
	plan := build()
	if len(plan.Actions) != 1 || plan.Actions[0].TargetLogin != filepath.Join(home, ".claude") ||
		plan.Actions[0].Command != "bay sf move agent --dock labs --bay "+ids[0]+" --account default --fresh" {
		t.Errorf("plan = %+v; want a move to the default login by name", plan.Actions)
	}

	// An account with that name for another login takes it, and then the
	// plan does not choose the login that it cannot name.
	eng.Config.Accounts["default"] = config.AccountConfig{Program: "codex", ConfigDir: home}
	if plan := build(); len(plan.Actions) != 1 || plan.Actions[0].Action != "wait" {
		t.Errorf("plan = %+v; want the pane to wait", plan.Actions)
	}
}

// A login whose own pane is stopped at its limit gets no pane, however low
// its stored reading is.
func TestBuildLiveQuotaPlan_LeavesOutLoginAtItsLimit(t *testing.T) {
	eng, ids, home, build := planBay(t, accountTwo(), 20, 95)
	file := filepath.Join(t.TempDir(), "stopped.jsonl")
	notice := `{"type":"assistant","error":"rate_limit","timestamp":"2026-12-19T09:50:00Z","message":{"content":[{"type":"text","text":"You've hit your weekly limit · resets Dec 21 at 2am (UTC)"}]}}`
	if err := os.WriteFile(file, []byte(notice+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	eng.Running = func() *running.List {
		return &running.List{Panes: []running.Pane{{
			Dock: "labs", Bay: ids[1], Surface: "agent",
			Agent: &running.Agent{Program: running.Claude, Login: filepath.Join(home, ".claude"), File: file},
		}}}
	}
	for _, a := range build().Actions {
		if a.Pane.BayID == ids[0] && a.Action != "wait" {
			t.Errorf("action = %+v; want the pane to wait", a)
		}
	}
}
