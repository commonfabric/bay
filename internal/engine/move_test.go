package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/config"
	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/quota"
	"github.com/commonfabric/bay/internal/tmux"
)

func TestSurfaceMove_CrossProgramWithHandoff(t *testing.T) {
	eng, _ := accountEngine(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, d := range []string{".claude", ".codex"} {
		if err := os.MkdirAll(filepath.Join(home, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Agent: "claude", Item: "quota-item"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(bay.Path, 0o755); err != nil {
		t.Fatal(err)
	}

	// Write a Claude transcript ending in a rate_limit notice.
	tr := filepath.Join(t.TempDir(), "sess.jsonl")
	now := time.Date(2026, 12, 16, 15, 0, 0, 0, time.UTC)
	lines := strings.Join([]string{
		`{"type":"user","origin":{"kind":"human"},"message":{"content":"implement the planner"}}`,
		`{"type":"assistant","message":{"id":"m1","content":[{"type":"text","text":"working on it"}]}}`,
		`{"type":"assistant","error":"rate_limit","timestamp":"2026-12-16T14:55:00Z","message":{"content":[{"type":"text","text":"You've hit your weekly limit · resets Dec 18 at 2am (America/Los_Angeles)"}]}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(tr, []byte(lines), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := eng.RecordSession("labs", bay.ID, "agent", manifest.AgentSession{
		Program: "claude", Login: filepath.Join(home, ".claude"), ID: "sess", Transcript: tr,
	}); err != nil {
		t.Fatal(err)
	}

	dataDir := t.TempDir()
	res, err := eng.SurfaceMove(SurfaceMoveOptions{
		Dock: "labs", Bay: bay.ID, Surface: "agent",
		Agent: "codex", DataDir: dataDir, Now: now,
	})
	if err != nil {
		t.Fatalf("SurfaceMove: %v", err)
	}
	if res.FromAgent != "claude" || res.ToAgent != "codex" || res.SameProgram {
		t.Errorf("result = %+v", res)
	}
	data, err := os.ReadFile(res.HandoffPath)
	if err != nil {
		t.Fatalf("handoff file missing: %v", err)
	}
	doc := string(data)
	for _, want := range []string{"docket show quota-item", "implement the planner", "working on it", tr} {
		if !strings.Contains(doc, want) {
			t.Errorf("handoff doc missing %q:\n%s", want, doc)
		}
	}

	s := agentSurface(t, eng, bay.ID)
	if s.Agent == nil || *s.Agent != "codex" || s.Session != nil {
		t.Errorf("updated surface = agent %v session %v, want codex / nil", s.Agent, s.Session)
	}

	mockTmux := eng.Tmux.(*tmux.Mock)
	lastRespawn := ""
	for _, c := range mockTmux.Calls {
		if c.Method == "RespawnPane" && len(c.Args) >= 3 {
			lastRespawn = c.Args[2]
		}
	}
	if !strings.HasPrefix(lastRespawn, "codex ") || !strings.Contains(lastRespawn, res.HandoffPath) {
		t.Errorf("respawn command = %q, want codex with handoff path", lastRespawn)
	}
}

func TestSurfaceMove_RefusesHealthyWithoutForceAndGuardsSameProgramClaude(t *testing.T) {
	eng, secondDir := accountEngine(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := os.MkdirAll(filepath.Join(home, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Agent: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(bay.Path, 0o755); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	// Without a limit notice or high quota, move refuses unless --force.
	if _, err := eng.SurfaceMove(SurfaceMoveOptions{
		Dock: "labs", Bay: bay.ID, Surface: "agent", Agent: "codex", DataDir: t.TempDir(), Now: now,
	}); err == nil || !strings.Contains(err.Error(), "--force") {
		t.Errorf("expected refusal without --force, got %v", err)
	}

	// Same-program Claude move without --fresh is refused with guidance.
	eng.Config.Accounts["second"] = config.AccountConfig{Program: "claude", ConfigDir: secondDir}
	if _, err := eng.SurfaceMove(SurfaceMoveOptions{
		Dock: "labs", Bay: bay.ID, Surface: "agent", Account: "second", Force: true, DataDir: t.TempDir(), Now: now,
	}); err == nil || !strings.Contains(err.Error(), "--fresh") {
		t.Errorf("expected same-program Claude guard without --fresh, got %v", err)
	}

	// Same-program Claude move with --fresh succeeds and records account "second".
	res, err := eng.SurfaceMove(SurfaceMoveOptions{
		Dock: "labs", Bay: bay.ID, Surface: "agent", Account: "second", Fresh: true, Force: true, DataDir: t.TempDir(), Now: now,
	})
	if err != nil {
		t.Fatalf("same-program --fresh move failed: %v", err)
	}
	if !res.SameProgram || res.ToAccount != "second" {
		t.Errorf("result = %+v", res)
	}
}

func TestSurfaceMove_AutoSelectsFallbackWhenSameProgramFull(t *testing.T) {
	eng, secondDir := accountEngine(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, d := range []string{".claude", ".codex"} {
		if err := os.MkdirAll(filepath.Join(home, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	eng.Config.FallbackAgents = []string{"codex"}
	claudeMain := filepath.Join(home, ".claude")
	codexMain := filepath.Join(home, ".codex")
	future := time.Now().Add(24 * time.Hour)
	eng.Logins = &readingLogins{byLogin: map[string]quota.Reading{
		claudeMain: {Program: "claude", Login: claudeMain, UsedPercent: 100, ResetsAt: future},
		secondDir:  {Program: "claude", Login: secondDir, UsedPercent: 95, ResetsAt: future},
		codexMain:  {Program: "codex", Login: codexMain, UsedPercent: 10, ResetsAt: future},
	}}

	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Agent: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(bay.Path, 0o755); err != nil {
		t.Fatal(err)
	}

	// With both Claude logins >= 90%, auto move falls back to codex.
	res, err := eng.SurfaceMove(SurfaceMoveOptions{
		Dock: "labs", Bay: bay.ID, Surface: "agent", DataDir: t.TempDir(), Now: time.Now(),
	})
	if err != nil {
		t.Fatalf("SurfaceMove auto fallback: %v", err)
	}
	if res.ToAgent != "codex" || res.SameProgram {
		t.Errorf("result = %+v, want fallback to codex", res)
	}
}
