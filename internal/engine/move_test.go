package engine

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/config"
	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/occupant"
	"github.com/commonfabric/bay/internal/panes"
	"github.com/commonfabric/bay/internal/quota"
	"github.com/commonfabric/bay/internal/running"
	"github.com/commonfabric/bay/internal/tmux"
	"github.com/commonfabric/bay/internal/transcript"
)

func moveTestEngine(t *testing.T) (*Engine, string, string) {
	t.Helper()
	eng, secondDir := accountEngine(t)
	eng.carryWait = startWait{limit: 100 * time.Millisecond, settle: 5 * time.Millisecond, every: time.Millisecond}
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, d := range []string{".claude", ".codex"} {
		if err := os.MkdirAll(filepath.Join(home, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return eng, home, secondDir
}

// mockMoveProcesses reports a shell and an agent process in each live tmux
// pane whose surface passes runsAgent (nil means every agent surface runs).
func mockMoveProcesses(eng *Engine, runsAgent func(s *manifest.Surface) bool) {
	eng.processes = func() ([]occupant.Process, error) {
		m, err := eng.LoadManifest()
		if err != nil {
			return nil, err
		}
		var procs []occupant.Process
		for _, d := range m.Docks {
			for _, b := range d.Bays {
				for i := range b.Surfaces {
					s := &b.Surfaces[i]
					if s.Tmux == nil || s.Tmux.PaneID == "" {
						continue
					}
					shell, err := eng.Panes.ProcessOf(s.Tmux.PaneID)
					if err != nil {
						continue
					}
					procs = append(procs, occupant.Process{PID: shell, PPID: 1, Comm: "zsh"})
					if s.Agent != nil && (runsAgent == nil || runsAgent(s)) {
						comm := eng.agentCommandName(*s.Agent)
						procs = append(procs, occupant.Process{
							PID:   100000 + shell,
							PPID:  shell,
							Comm:  comm,
							Start: claudeStart,
						})
					}
				}
			}
		}
		return procs, nil
	}
}

func setFreshClaude(eng *Engine, dock, bayID, paneID, surface, login, transcriptPath, status string) {
	shell, _ := eng.Panes.ProcessOf(paneID)
	eng.RunningFresh = func() *running.List {
		return &running.List{
			Made: listMadeAt.UTC().Format(time.RFC3339),
			Panes: []running.Pane{{
				Dock:    dock,
				Bay:     bayID,
				Surface: surface,
				PaneID:  paneID,
				Agent: &running.Agent{
					Program:      running.Claude,
					PID:          100000 + shell,
					Login:        login,
					Conversation: "sess",
					File:         transcriptPath,
					Status:       status,
					Found:        running.FoundRecord,
				},
			}},
		}
	}
}

func TestSurfaceMove_CrossProgramWithHandoff(t *testing.T) {
	eng, home, _ := moveTestEngine(t)
	mockMoveProcesses(eng, nil)

	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Agent: "claude", Item: "quota-item"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(bay.Path, 0o755); err != nil {
		t.Fatal(err)
	}
	old := agentSurface(t, eng, bay.ID)
	addCombination(eng)
	setSurface(t, eng, bay.ID, old.Name, func(s *manifest.Surface) { s.State, s.Lead = "building", "neon-astra" })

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
	claudeMain := filepath.Join(home, ".claude")
	setFreshClaude(eng, "labs", bay.ID, old.Tmux.PaneID, "agent", claudeMain, tr, "idle")

	mockTmux := mockOf(eng)
	fromCall := len(mockTmux.Calls)
	dataDir := t.TempDir()
	res, err := eng.SurfaceMove(SurfaceMoveOptions{
		Dock: "labs", Bay: bay.ID, Surface: "agent",
		Agent: "codex", DataDir: dataDir, Now: now,
	})
	if err != nil {
		t.Fatalf("SurfaceMove: %v", err)
	}
	if res.FromAgent != "claude" || res.ToAgent != "codex" || res.SameProgram || res.StartErr != nil {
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

	m, err := eng.LoadManifest()
	if err != nil {
		t.Fatal(err)
	}
	afterBay := m.FindDock("labs").FindBayByID(bay.ID)
	s := afterBay.FindSurface("agent")
	if s == nil || s.Agent == nil || *s.Agent != "codex" || s.State != "building" {
		t.Fatalf("updated surface = %+v, want codex with state building", s)
	}
	if s.Lead != "neon-astra" {
		t.Errorf("the new pane's lead = %q, want neon-astra", s.Lead)
	}
	if s.Tmux.PaneID == old.Tmux.PaneID {
		t.Errorf("expected replacement agent to run in a new pane, got old pane %s", old.Tmux.PaneID)
	}
	if exists, _ := mockTmux.PaneExists(old.Tmux.PaneID); exists {
		t.Errorf("old pane %s was not closed after new agent started", old.Tmux.PaneID)
	}
	if len(afterBay.Left) != 1 || afterBay.Left[0].File != tr || !strings.Contains(afterBay.Left[0].Resume, "--resume sess") {
		t.Errorf("bay.Left = %+v, want entry for %s", afterBay.Left, tr)
	}

	lastRespawnPane, lastRespawnCmd := "", ""
	for _, c := range mockTmux.Calls[fromCall:] {
		if c.Method == "RespawnPane" && len(c.Args) >= 3 {
			lastRespawnPane, lastRespawnCmd = c.Args[0], c.Args[2]
		}
	}
	if lastRespawnPane != s.Tmux.PaneID {
		t.Errorf("RespawnPane targeted %s, want new pane %s (old was %s)", lastRespawnPane, s.Tmux.PaneID, old.Tmux.PaneID)
	}
	if !strings.HasPrefix(lastRespawnCmd, "codex ") || !strings.Contains(lastRespawnCmd, res.HandoffPath) || !strings.Contains(lastRespawnCmd, "astra, else opus") {
		t.Errorf("respawn command = %q, want codex with handoff path and helpers", lastRespawnCmd)
	}
}

// Must-fix 1: refuse moving either pane of an active carry-on (both the
// stopped pane and the new pane), and use limitOf so a copied pre-CarriedAt
// limit notice does not make the new pane look stopped at a limit.
func TestSurfaceMove_RefusesCarryOnPanesAndUsesLimitOf(t *testing.T) {
	eng, bay, file, second := carryOnBay(t, limitLine)
	old := agentSurface(t, eng, bay.ID)
	res, after, err := carry(t, eng, bay.ID, old.Name, nil)
	if err != nil {
		t.Fatalf("carry: %v", err)
	}
	if after.FindSurface(res.Stopped) == nil || after.FindSurface(res.Surface) == nil {
		t.Fatalf("expected both carry-on surfaces, got %+v", after.Surfaces)
	}

	// Moving either pane during an active carry-on must fail, even with --force.
	for _, target := range []string{res.Stopped, res.Surface} {
		for _, force := range []bool{false, true} {
			if _, err := eng.SurfaceMove(SurfaceMoveOptions{
				Dock: "labs", Bay: bay.ID, Surface: target,
				Agent: "codex", Force: force, DataDir: t.TempDir(), Now: carryOnNow,
			}); err == nil || !strings.Contains(err.Error(), "carry-on") {
				t.Errorf("move %q (force=%v): got %v, want carry-on refusal", target, force, err)
			}
		}
	}

	// Finish the carry-on by closing the stopped surface, leaving only the new
	// pane (which has CarriedAt == carryOnNow and still holds the copied
	// transcript whose limit notice is BEFORE carryOnNow).
	closeSurface(t, eng, bay.ID, res.Stopped)
	copiedFile := filepath.Join(second, "projects", "-repo-b1", filepath.Base(file))
	newSurf := agentSurface(t, eng, bay.ID)
	setFreshClaude(eng, "labs", bay.ID, newSurf.Tmux.PaneID, newSurf.Name, second, copiedFile, "idle")
	hasQuota(eng, second, 20, 0)
	if _, err := eng.SurfaceMove(SurfaceMoveOptions{
		Dock: "labs", Bay: bay.ID, Surface: newSurf.Name,
		Agent: "codex", DataDir: t.TempDir(), Now: carryOnNow.Add(time.Minute),
	}); err == nil || !strings.Contains(err.Error(), "--force") {
		t.Errorf("move on copied pre-CarriedAt limit notice: got %v, want refusal (limitOf ignores pre-CarriedAt notice)", err)
	}
}

// blockingLogins pauses inside Choose until released, so tests can run
// concurrent operations while carry-on holds the carry-on lock.
type blockingLogins struct {
	inner   *readingLogins
	entered chan struct{}
	release chan struct{}
	once    bool
}

func (b *blockingLogins) Choose(ctx context.Context, cands []quota.Candidate) (quota.Choice, bool) {
	if !b.once {
		b.once = true
		close(b.entered)
		<-b.release
	}
	return b.inner.Choose(ctx, cands)
}

// Must-fix 2: SurfaceMove takes the carry-on lock so it cannot race with
// carry-on's quota check, and carrying.handOver checks agent and account too.
func TestSurfaceMove_TakesCarryOnLockAndHandOverChecksAgentAccount(t *testing.T) {
	eng, bay, _, second := carryOnBay(t, limitLine)
	old := agentSurface(t, eng, bay.ID)
	blocker := &blockingLogins{
		inner: &readingLogins{byLogin: map[string]quota.Reading{
			second: {Program: "claude", Login: second, UsedPercent: 10, ResetsAt: carryOnNow.Add(24 * time.Hour), ReadAt: carryOnNow},
		}},
		entered: make(chan struct{}),
		release: make(chan struct{}),
	}
	eng.Logins = blocker

	carryDone := make(chan error, 1)
	go func() {
		_, err := eng.SurfaceCarryOn(CarryOnOptions{Dock: "labs", Bay: bay.ID, Surface: old.Name, Now: carryOnNow})
		carryDone <- err
	}()
	<-blocker.entered

	// Start SurfaceMove while SurfaceCarryOn holds the carry-on lock inside Choose.
	moveDone := make(chan error, 1)
	go func() {
		_, err := eng.SurfaceMove(SurfaceMoveOptions{
			Dock: "labs", Bay: bay.ID, Surface: old.Name,
			Agent: "codex", DataDir: t.TempDir(), Now: carryOnNow,
		})
		moveDone <- err
	}()

	// SurfaceMove must stay blocked while carry-on holds the carry-on lock.
	select {
	case err := <-moveDone:
		t.Fatalf("SurfaceMove returned while carry-on held lock: %v", err)
	case <-time.After(40 * time.Millisecond):
	}

	close(blocker.release)
	if err := <-carryDone; err != nil {
		t.Fatalf("SurfaceCarryOn: %v", err)
	}
	// Once carry-on releases the lock, SurfaceMove sees the active carry-on and refuses.
	if err := <-moveDone; err == nil || !strings.Contains(err.Error(), "carry-on") {
		t.Fatalf("SurfaceMove after carry-on = %v, want carry-on refusal", err)
	}
	// Codex must never have been recorded.
	m, err := eng.LoadManifest()
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range m.FindDock("labs").FindBayByID(bay.ID).Surfaces {
		if s.Agent != nil && *s.Agent == "codex" {
			t.Errorf("unexpected codex surface left running: %+v", s)
		}
	}

	// carrying.handOver must also check agent and account on the same pane ID.
	claude := "claude"
	codex := "codex"
	bayRec := &manifest.Bay{
		ID: "b1",
		Surfaces: []manifest.Surface{{
			ID: 1, Name: "agent", Type: manifest.SurfaceTypeAgent,
			Agent: &claude, Account: "main",
			Tmux: &manifest.TmuxAttrs{PaneID: "%1", WindowID: "@1"},
		}},
	}
	c := &carrying{from: 1, pane: "%1", agent: "claude", account: "main", at: carryOnNow}
	bayRec.Surfaces[0].Agent = &codex
	if err := c.handOver(bayRec, &manifest.Surface{}); err == nil {
		t.Errorf("handOver succeeded after agent changed to codex")
	}
	bayRec.Surfaces[0].Agent = &claude
	bayRec.Surfaces[0].Account = "second"
	if err := c.handOver(bayRec, &manifest.Surface{}); err == nil {
		t.Errorf("handOver succeeded after account changed to second")
	}
}

// hookLogins runs fn on the first Choose call.
type hookLogins struct {
	inner *readingLogins
	fn    func()
	ran   bool
}

func (h *hookLogins) Choose(ctx context.Context, cands []quota.Candidate) (quota.Choice, bool) {
	if !h.ran && h.fn != nil {
		h.ran = true
		h.fn()
	}
	return h.inner.Choose(ctx, cands)
}

// Must-fix 3: when a Claude session was at a usage limit before Choose and
// resumes while Choose runs, SurfaceMove must re-read the limit under the
// lock and refuse instead of killing the resumed session.
func TestSurfaceMove_RefusesWhenResumedDuringChoose(t *testing.T) {
	for _, resumedStatus := range []string{"busy", "idle"} {
		t.Run("resumed_"+resumedStatus, func(t *testing.T) {
			eng, home, secondDir := moveTestEngine(t)
			mockMoveProcesses(eng, nil)
			eng.Config.FallbackAgents = []string{"codex"}

			bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Agent: "claude"})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(bay.Path, 0o755); err != nil {
				t.Fatal(err)
			}
			old := agentSurface(t, eng, bay.ID)

			tr := filepath.Join(t.TempDir(), "sess.jsonl")
			now := time.Date(2026, 12, 16, 15, 0, 0, 0, time.UTC)
			initial := `{"type":"assistant","error":"rate_limit","timestamp":"2026-12-16T14:55:00Z","message":{"content":[{"type":"text","text":"You've hit your weekly limit · resets Dec 18 at 2am (UTC)"}]}}` + "\n"
			if err := os.WriteFile(tr, []byte(initial), 0o600); err != nil {
				t.Fatal(err)
			}
			claudeMain := filepath.Join(home, ".claude")
			codexMain := filepath.Join(home, ".codex")
			status := "idle"
			eng.RunningFresh = func() *running.List {
				return &running.List{
					Made: listMadeAt.UTC().Format(time.RFC3339),
					Panes: []running.Pane{{
						Dock: "labs", Bay: bay.ID, Surface: "agent", PaneID: old.Tmux.PaneID,
						Agent: &running.Agent{
							Program: running.Claude, PID: 4242, Login: claudeMain,
							Conversation: "sess", File: tr, Status: status,
						},
					}},
				}
			}
			future := now.Add(24 * time.Hour)
			eng.Logins = &hookLogins{
				inner: &readingLogins{byLogin: map[string]quota.Reading{
					claudeMain: {Program: "claude", Login: claudeMain, UsedPercent: 100, ResetsAt: future},
					secondDir:  {Program: "claude", Login: secondDir, UsedPercent: 95, ResetsAt: future},
					codexMain:  {Program: "codex", Login: codexMain, UsedPercent: 10, ResetsAt: future},
				}},
				fn: func() {
					// Session resumes during quota lookup: new turn written to transcript.
					appendTo(t, tr, `{"type":"assistant","timestamp":"2026-12-16T15:00:05Z","message":{"content":[{"type":"text","text":"continuing"}]}}`)
					status = resumedStatus
				},
			}

			if _, err := eng.SurfaceMove(SurfaceMoveOptions{
				Dock: "labs", Bay: bay.ID, Surface: "agent", DataDir: t.TempDir(), Now: now,
			}); err == nil {
				t.Fatalf("expected refusal when session resumed (%s) during Choose", resumedStatus)
			}
			// Old pane must still exist and remain Claude.
			if exists, _ := eng.Panes.PaneExists(old.Tmux.PaneID); !exists {
				t.Errorf("old pane %s was killed despite session resuming", old.Tmux.PaneID)
			}
			s := agentSurface(t, eng, bay.ID)
			if s.Agent == nil || *s.Agent != "claude" || s.Tmux.PaneID != old.Tmux.PaneID {
				t.Errorf("surface changed after refusal: %+v", s)
			}
		})
	}
}

// Must-fix 4: Claude idleness is judged from the running list's Status, not
// from tmux bells or @bay-waiting marks.
func TestSurfaceMove_ClaudeIdleFromRunningStatus(t *testing.T) {
	eng, home, secondDir := moveTestEngine(t)
	mockMoveProcesses(eng, nil)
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
	s := agentSurface(t, eng, bay.ID)

	// Case A: busy or shell Claude in a window with BOTH @bay-waiting and a
	// bell must STILL be refused.
	if err := eng.Panes.SetMarker(panes.OnPane(s.Tmux.PaneID), "@bay-waiting", "1"); err != nil {
		t.Fatal(err)
	}
	if err := eng.Panes.SetMarker(panes.OnTab(s.Tmux.WindowID), "@bay-bell", "1"); err != nil {
		t.Fatal(err)
	}
	for _, st := range []string{"busy", "shell", ""} {
		setFreshClaude(eng, "labs", bay.ID, s.Tmux.PaneID, "agent", claudeMain, "", st)
		if _, err := eng.SurfaceMove(SurfaceMoveOptions{
			Dock: "labs", Bay: bay.ID, Surface: "agent", DataDir: t.TempDir(), Now: time.Now(),
		}); err == nil {
			t.Fatalf("expected refusal for Claude status %q even with bell/@bay-waiting", st)
		}
	}

	// Case B: idle Claude WITHOUT @bay-waiting and WITHOUT bell (e.g. an
	// on-screen pane whose mark was cleared on focus) must SUCCEED.
	if err := eng.Panes.SetMarker(panes.OnPane(s.Tmux.PaneID), "@bay-waiting", "0"); err != nil {
		t.Fatal(err)
	}
	if err := eng.Panes.SetMarker(panes.OnTab(s.Tmux.WindowID), "@bay-bell", "0"); err != nil {
		t.Fatal(err)
	}
	if waiting, _ := eng.Panes.WaitingPanes("labs"); waiting[s.Tmux.PaneID] {
		t.Fatalf("expected pane to have no @bay-waiting or bell")
	}
	setFreshClaude(eng, "labs", bay.ID, s.Tmux.PaneID, "agent", claudeMain, "", "idle")
	res, err := eng.SurfaceMove(SurfaceMoveOptions{
		Dock: "labs", Bay: bay.ID, Surface: "agent", DataDir: t.TempDir(), Now: time.Now(),
	})
	if err != nil {
		t.Fatalf("SurfaceMove on idle Claude without @bay-waiting failed: %v", err)
	}
	if res.ToAgent != "codex" || res.SameProgram {
		t.Errorf("result = %+v, want fallback to codex", res)
	}
}

// respawnDies simulates a missing binary whose pane closes immediately on
// respawn-pane -k.
type respawnDies struct {
	tmux.Interface
	killedPane *string
}

func (r respawnDies) RespawnPane(paneID, dir, command string, env []string) error {
	if err := r.Interface.RespawnPane(paneID, dir, command, env); err != nil {
		return err
	}
	*r.killedPane = paneID
	return r.Interface.KillPane(paneID)
}

// Must-fix 5: the new program starts in a new pane and is confirmed running
// before the old session ends; if the new program fails to start (or closes
// immediately), the old pane stays alive and unchanged.
func TestSurfaceMove_StartsNewPaneAndKeepsOldOnStartFailure(t *testing.T) {
	eng, home, _ := moveTestEngine(t)
	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Agent: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(bay.Path, 0o755); err != nil {
		t.Fatal(err)
	}
	old := agentSurface(t, eng, bay.ID)
	setSurface(t, eng, bay.ID, old.Name, func(s *manifest.Surface) { s.State = "building" })

	tr := filepath.Join(t.TempDir(), "sess.jsonl")
	now := time.Date(2026, 12, 16, 15, 0, 0, 0, time.UTC)
	if err := os.WriteFile(tr, []byte(limitLine+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	claudeMain := filepath.Join(home, ".claude")
	setFreshClaude(eng, "labs", bay.ID, old.Tmux.PaneID, "agent", claudeMain, tr, "idle")

	// Simulate a missing program: the new pane exits immediately on respawn.
	mock := mockOf(eng)
	var diedPane string
	eng.Panes = panes.Tmux(respawnDies{mock, &diedPane})
	mockMoveProcesses(eng, func(s *manifest.Surface) bool { return s.ID == old.ID })

	_, err = eng.SurfaceMove(SurfaceMoveOptions{
		Dock: "labs", Bay: bay.ID, Surface: "agent",
		Agent: "codex", DataDir: t.TempDir(), Now: now,
	})
	if err == nil || !strings.Contains(err.Error(), "did not start") {
		t.Fatalf("expected start-failure error, got %v", err)
	}
	if diedPane == "" || diedPane == old.Tmux.PaneID {
		t.Fatalf("expected new pane to receive respawn, got %q (old was %q)", diedPane, old.Tmux.PaneID)
	}
	// Old pane must still be alive, with its original name, agent, and state.
	if exists, _ := mock.PaneExists(old.Tmux.PaneID); !exists {
		t.Fatalf("old pane %s was closed even though replacement failed to start", old.Tmux.PaneID)
	}
	m, err := eng.LoadManifest()
	if err != nil {
		t.Fatal(err)
	}
	afterBay := m.FindDock("labs").FindBayByID(bay.ID)
	if len(afterBay.Surfaces) != 1 {
		t.Fatalf("surfaces = %+v, want only the original pane", afterBay.Surfaces)
	}
	kept := afterBay.FindSurface("agent")
	if kept == nil || kept.ID != old.ID || kept.Tmux.PaneID != old.Tmux.PaneID || *kept.Agent != "claude" || kept.State != "building" {
		t.Errorf("old surface after rollback = %+v", kept)
	}
	if len(afterBay.Left) != 0 {
		t.Errorf("bay.Left = %+v, want empty after rollback", afterBay.Left)
	}
}

// Must-fix 6: when saving bay's record fails, no unrecorded agent pane is
// left running, and the original pane and manifest remain untouched.
func TestSurfaceMove_ManifestSaveFailureLeavesNoUnrecordedAgent(t *testing.T) {
	eng, home, _ := moveTestEngine(t)
	mockMoveProcesses(eng, nil)

	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Agent: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(bay.Path, 0o755); err != nil {
		t.Fatal(err)
	}
	old := agentSurface(t, eng, bay.ID)

	tr := filepath.Join(t.TempDir(), "sess.jsonl")
	now := time.Date(2026, 12, 16, 15, 0, 0, 0, time.UTC)
	if err := os.WriteFile(tr, []byte(limitLine+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	setFreshClaude(eng, "labs", bay.ID, old.Tmux.PaneID, "agent", filepath.Join(home, ".claude"), tr, "idle")

	mock := mockOf(eng)
	data := filepath.Dir(eng.manifestPath)
	setMode := func(mode os.FileMode) {
		if err := filepath.WalkDir(data, func(path string, d fs.DirEntry, err error) error {
			if err == nil && d.IsDir() {
				err = os.Chmod(path, mode)
			}
			return err
		}); err != nil {
			t.Error(err)
		}
	}
	t.Cleanup(func() { setMode(0o755) })

	var opened []string
	eng.Panes = panes.Tmux(splitThen{mock, func(pane string) {
		opened = append(opened, pane)
		setMode(0o555)
	}})

	_, err = eng.SurfaceMove(SurfaceMoveOptions{
		Dock: "labs", Bay: bay.ID, Surface: "agent",
		Agent: "codex", DataDir: t.TempDir(), Now: now,
	})
	if !errors.Is(err, errNotSaved) {
		t.Fatalf("expected errNotSaved, got %v", err)
	}
	if len(opened) != 1 {
		t.Fatalf("opened panes = %v, want 1", opened)
	}
	if exists, _ := mock.PaneExists(opened[0]); exists {
		t.Errorf("unrecorded replacement pane %s was left open after save failure", opened[0])
	}
	if exists, _ := mock.PaneExists(old.Tmux.PaneID); !exists {
		t.Errorf("old pane %s was killed despite save failure", old.Tmux.PaneID)
	}
	setMode(0o755)
	s := agentSurface(t, eng, bay.ID)
	if s.Agent == nil || *s.Agent != "claude" || s.Tmux.PaneID != old.Tmux.PaneID {
		t.Errorf("manifest after failed save = %+v, want unchanged claude", s)
	}
}

// Review G: Logins.Choose must run outside the manifest/dock lock so slow
// quota requests never block the monitor or other bay commands.
type lockCheckingLogins struct {
	inner      *readingLogins
	eng        *Engine
	lockFailed error
}

func (l *lockCheckingLogins) Choose(ctx context.Context, cands []quota.Candidate) (quota.Choice, bool) {
	if err := l.eng.withDock("labs", func(m *manifest.Manifest) error { return nil }); err != nil {
		l.lockFailed = err
	}
	return l.inner.Choose(ctx, cands)
}

func TestSurfaceMove_ChooseRunsOutsideManifestLock(t *testing.T) {
	eng, home, secondDir := moveTestEngine(t)
	mockMoveProcesses(eng, nil)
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
	setFreshClaude(eng, "labs", bay.ID, s.Tmux.PaneID, "agent", claudeMain, "", "idle")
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
	eng, home, secondDir := moveTestEngine(t)
	mockMoveProcesses(eng, nil)

	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Agent: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(bay.Path, 0o755); err != nil {
		t.Fatal(err)
	}
	s := agentSurface(t, eng, bay.ID)
	setFreshClaude(eng, "labs", bay.ID, s.Tmux.PaneID, "agent", filepath.Join(home, ".claude"), "", "idle")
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

// movedHandoff moves the agent pane of a new bay, whose running agent is a
// and whose folder has a newer conversation of another pane, and returns
// the handoff that bay wrote.
func movedHandoff(t *testing.T, agent, target string, a running.Agent) string {
	t.Helper()
	eng, home, _ := moveTestEngine(t)
	mockMoveProcesses(eng, nil)
	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Agent: agent})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(bay.Path, 0o755); err != nil {
		t.Fatal(err)
	}
	for path, line := range map[string]string{
		filepath.Join(home, ".claude", "projects", transcript.ClaudeDir(bay.Path), "other.jsonl"): `{"type":"user","origin":{"kind":"human"},"message":{"content":"words of another pane"}}`,
		filepath.Join(home, ".codex", "sessions", "rollout-other.jsonl"): `{"type":"session_meta","payload":{"cwd":"` + bay.Path + `","source":"cli"}}` + "\n" +
			`{"type":"event_msg","payload":{"type":"user_message","message":"words of another pane"}}`,
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(line+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if a.File == "" && a.Found == running.FoundNewest {
		a.File = filepath.Join(home, ".codex", "sessions", "rollout-other.jsonl")
	}
	s := agentSurface(t, eng, bay.ID)
	eng.RunningFresh = func() *running.List {
		return &running.List{
			Made:  listMadeAt.UTC().Format(time.RFC3339),
			Panes: []running.Pane{{Dock: "labs", Bay: bay.ID, Surface: s.Name, PaneID: s.Tmux.PaneID, Agent: &a}},
		}
	}
	res, err := eng.SurfaceMove(SurfaceMoveOptions{
		Dock: "labs", Bay: bay.ID, Surface: s.Name, Agent: target, Force: true, DataDir: t.TempDir(), Now: time.Now(),
	})
	if err != nil {
		t.Fatalf("SurfaceMove: %v", err)
	}
	doc, err := os.ReadFile(res.HandoffPath)
	if err != nil {
		t.Fatal(err)
	}
	return string(doc)
}

// A handoff holds only the conversation that bay knows ran in the pane.
func TestSurfaceMove_HandoffHoldsOnlyThePanesConversation(t *testing.T) {
	empty := filepath.Join(t.TempDir(), "empty.jsonl")
	if err := os.WriteFile(empty, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		from, to string
		agent    running.Agent
		why      string
	}{
		"not known":        {"claude", "codex", running.Agent{Program: running.Claude, Found: running.FoundNone}, "does not know which conversation"},
		"newest in folder": {"codex", "claude", running.Agent{Program: running.Codex, Found: running.FoundNewest}, "does not know which conversation"},
		"no such file":     {"claude", "codex", running.Agent{Program: running.Claude, Found: running.FoundRecord, File: filepath.Join(t.TempDir(), "gone.jsonl")}, "could not read"},
		"no messages":      {"claude", "codex", running.Agent{Program: running.Claude, Found: running.FoundRecord, File: empty}, "found no messages"},
		"agy":              {"antigravity", "claude", running.Agent{Program: running.Antigravity, Found: running.FoundOpenFile, File: empty}, "does not read the conversations of agy"},
	} {
		t.Run(name, func(t *testing.T) {
			doc := movedHandoff(t, tc.from, tc.to, tc.agent)
			if strings.Contains(doc, "another pane") || strings.Contains(doc, "rollout-other") {
				t.Errorf("the handoff has another pane's conversation:\n%s", doc)
			}
			if !strings.Contains(doc, "no extract of the earlier conversation") || !strings.Contains(doc, tc.why) {
				t.Errorf("the handoff does not say %q:\n%s", tc.why, doc)
			}
		})
	}
}

func TestSurfaceMove_HandoffOfCodexReadsItsOwnFile(t *testing.T) {
	own := filepath.Join(t.TempDir(), "rollout-own.jsonl")
	lines := `{"type":"event_msg","payload":{"type":"user_message","message":"words of this pane"}}` + "\n" +
		`{"type":"event_msg","payload":{"type":"task_complete","last_agent_message":"reply in this pane"}}` + "\n"
	if err := os.WriteFile(own, []byte(lines), 0o644); err != nil {
		t.Fatal(err)
	}
	doc := movedHandoff(t, "codex", "claude", running.Agent{Program: running.Codex, Found: running.FoundOpenFile, File: own})
	for _, want := range []string{"words of this pane", "reply in this pane", own} {
		if !strings.Contains(doc, want) {
			t.Errorf("the handoff has no %q:\n%s", want, doc)
		}
	}
	if strings.Contains(doc, "another pane") || strings.Contains(doc, "no extract") {
		t.Errorf("handoff:\n%s", doc)
	}
}

// The work of a pane never moves to the login that the pane runs under.
func TestResolveMoveTarget_LeavesTheCurrentLogin(t *testing.T) {
	eng, home, secondDir := moveTestEngine(t)
	eng.Config.Accounts["second"] = config.AccountConfig{Program: "claude", ConfigDir: secondDir}
	claudeMain := filepath.Join(home, ".claude")
	now := time.Now()
	used := func(main, second float64) {
		eng.Logins = &readingLogins{byLogin: map[string]quota.Reading{
			claudeMain: {UsedPercent: main, ResetsAt: now.Add(time.Hour)},
			secondDir:  {UsedPercent: second, ResetsAt: now.Add(time.Hour)},
		}}
	}
	resolve := func(login, agent, account string) (string, string, error) {
		return eng.resolveMoveTarget("labs", "claude", "claude", login, agent, account, nil, now)
	}

	// The current login is the less used of the two.
	used(90, 50)
	if _, account, err := resolve(claudeMain, "claude", ""); err != nil || account != "second" {
		t.Errorf("--agent claude = %q, %v; want second", account, err)
	}
	used(60, 50)
	if _, account, err := resolve(secondDir+"/", "claude", ""); err != nil || account != "" {
		t.Errorf("--agent claude from second = %q, %v; want the default login", account, err)
	}
	if _, account, err := resolve(secondDir+"/", "", ""); err != nil || account != "" {
		t.Errorf("no flags from second = %q, %v; want the default login", account, err)
	}
	used(95, 92)
	if _, account, err := resolve(claudeMain, "claude", ""); err == nil || !strings.Contains(err.Error(), "no other claude login") {
		t.Errorf("--agent claude with every login full = %q, %v; want a refusal", account, err)
	}
	for _, agent := range []string{"", "claude"} {
		if _, _, err := resolve(secondDir, agent, "second"); err == nil || !strings.Contains(err.Error(), "already runs under") {
			t.Errorf("--agent %q --account second from second: %v; want a refusal", agent, err)
		}
		if _, account, err := resolve(claudeMain, agent, "second"); err != nil || account != "second" {
			t.Errorf("--agent %q --account second = %q, %v", agent, account, err)
		}
	}
}

// --account default moves to the program's own login, and is refused when
// the pane already runs there.
func TestSurfaceMove_AccountDefault(t *testing.T) {
	eng, home, secondDir := moveTestEngine(t)
	mockMoveProcesses(eng, nil)
	now := time.Now()
	claudeMain := filepath.Join(home, ".claude")
	if _, _, err := eng.resolveMoveTarget("labs", "claude", "claude", claudeMain, "", "default", nil, now); err == nil || !strings.Contains(err.Error(), "already runs under") {
		t.Errorf("from the default login: %v; want a refusal", err)
	}
	if agent, account, err := eng.resolveMoveTarget("labs", "claude", "claude", claudeMain, "codex", "default", nil, now); err != nil || agent != "codex" || account != "default" {
		t.Errorf("to codex = %q, %q, %v", agent, account, err)
	}

	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Agent: "claude", Account: "second"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(bay.Path, 0o755); err != nil {
		t.Fatal(err)
	}
	s := agentSurface(t, eng, bay.ID)
	setFreshClaude(eng, "labs", bay.ID, s.Tmux.PaneID, "agent", secondDir, "", "idle")
	if _, err := eng.SurfaceMove(SurfaceMoveOptions{
		Dock: "labs", Bay: bay.ID, Surface: "agent", Account: "default", Fresh: true, Force: true, DataDir: t.TempDir(), Now: now,
	}); err != nil {
		t.Fatal(err)
	}
	m, err := eng.LoadManifest()
	if err != nil {
		t.Fatal(err)
	}
	moved := m.FindDock("labs").FindBayByID(bay.ID).FindSurface("agent")
	if moved.Account != "default" {
		t.Errorf("recorded account = %q, want default", moved.Account)
	}
	started := false
	for _, c := range mockOf(eng).Calls {
		started = started || c.Method == "RespawnPane" && c.Args[0] == moved.Tmux.PaneID && strings.Contains(c.Args[2], "env -u CLAUDE_CONFIG_DIR ")
	}
	if !started {
		t.Error("the new agent was not started with CLAUDE_CONFIG_DIR removed")
	}
}
