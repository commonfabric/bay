package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/config"
	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/occupant"
	"github.com/commonfabric/bay/internal/quota"
	"github.com/commonfabric/bay/internal/running"
	"github.com/commonfabric/bay/internal/tmux"
)

func setRunningClaude(eng *Engine, dock, bayID, surface, login, transcriptPath string) {
	eng.processes = func() ([]occupant.Process, error) {
		return []occupant.Process{{PID: 4242, Comm: "claude"}}, nil
	}
	eng.Running = func() *running.List {
		return &running.List{
			Panes: []running.Pane{{
				Dock:    dock,
				Bay:     bayID,
				Surface: surface,
				Agent: &running.Agent{
					Program:      running.Claude,
					PID:          4242,
					Login:        login,
					Conversation: "sess",
					File:         transcriptPath,
				},
			}},
		}
	}
}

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
	setRunningClaude(eng, "labs", bay.ID, "agent", filepath.Join(home, ".claude"), tr)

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
	if s.Agent == nil || *s.Agent != "codex" {
		t.Errorf("updated surface = agent %v, want codex", s.Agent)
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

// Review F: a pane on a 90%+ login that is mid-turn (not at a limit and not
// marked idle/@bay-waiting) is refused without --force, and allowed once idle.
func TestSurfaceMove_RefusesMidTurnUnlessIdleOrForce(t *testing.T) {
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
		claudeMain: {Program: "claude", Login: claudeMain, UsedPercent: 95, ResetsAt: future},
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

	// Not marked waiting -> refused as mid-turn.
	if _, err := eng.SurfaceMove(SurfaceMoveOptions{
		Dock: "labs", Bay: bay.ID, Surface: "agent", DataDir: t.TempDir(), Now: time.Now(),
	}); err == nil || !strings.Contains(err.Error(), "mid-turn") {
		t.Fatalf("expected mid-turn refusal, got %v", err)
	}

	// Mark pane idle (@bay-waiting=1) -> allowed and falls back to codex.
	s := agentSurface(t, eng, bay.ID)
	if err := eng.Tmux.SetPaneOption(s.Tmux.PaneID, "@bay-waiting", "1"); err != nil {
		t.Fatal(err)
	}
	res, err := eng.SurfaceMove(SurfaceMoveOptions{
		Dock: "labs", Bay: bay.ID, Surface: "agent", DataDir: t.TempDir(), Now: time.Now(),
	})
	if err != nil {
		t.Fatalf("SurfaceMove on idle 95%% pane failed: %v", err)
	}
	if res.ToAgent != "codex" || res.SameProgram {
		t.Errorf("result = %+v, want fallback to codex", res)
	}
}

// Review G: Logins.Choose must run outside the manifest lock so slow quota
// requests never block the monitor or other bay commands.
type lockCheckingLogins struct {
	inner      *readingLogins
	eng        *Engine
	lockFailed error
}

func (l *lockCheckingLogins) Choose(ctx context.Context, cands []quota.Candidate) (quota.Choice, bool) {
	// If SurfaceMove were holding the manifest lock, attempting to acquire it
	// here would deadlock or fail. WithLock is flock-based (non-reentrant across
	// separate open file descriptors), so UpdateDock proves the lock is free.
	if err := l.eng.withDock("labs", func(m *manifest.Manifest) error { return nil }); err != nil {
		l.lockFailed = err
	}
	return l.inner.Choose(ctx, cands)
}

func TestSurfaceMove_ChooseRunsOutsideManifestLock(t *testing.T) {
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
	checker := &lockCheckingLogins{
		eng: eng,
		inner: &readingLogins{byLogin: map[string]quota.Reading{
			claudeMain: {Program: "claude", Login: claudeMain, UsedPercent: 100, ResetsAt: future},
			secondDir:  {Program: "claude", Login: secondDir, UsedPercent: 95, ResetsAt: future},
			codexMain:  {Program: "codex", Login: codexMain, UsedPercent: 10, ResetsAt: future},
		}},
	}
	eng.Logins = checker

	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Agent: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(bay.Path, 0o755); err != nil {
		t.Fatal(err)
	}
	s := agentSurface(t, eng, bay.ID)
	if err := eng.Tmux.SetPaneOption(s.Tmux.PaneID, "@bay-waiting", "1"); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.SurfaceMove(SurfaceMoveOptions{
		Dock: "labs", Bay: bay.ID, Surface: "agent", DataDir: t.TempDir(), Now: time.Now(),
	}); err != nil {
		t.Fatalf("SurfaceMove: %v", err)
	}
	if checker.lockFailed != nil {
		t.Fatalf("manifest lock check inside Choose failed: %v", checker.lockFailed)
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
	s := agentSurface(t, eng, bay.ID)
	if err := eng.Tmux.SetPaneOption(s.Tmux.PaneID, "@bay-waiting", "1"); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	// Idle pane with healthy quota -> refused without --force.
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
