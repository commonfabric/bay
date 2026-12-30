package engine

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/commonfabric/bay/internal/config"
	"github.com/commonfabric/bay/internal/git"
	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/manifest/manifesttest"
	"github.com/commonfabric/bay/internal/panes"
	"github.com/commonfabric/bay/internal/tmux"
)

func testEngine(t *testing.T) (*Engine, string) {
	t.Helper()
	dir := t.TempDir()

	cfg := &config.Config{
		Agents: map[string]config.AgentConfig{
			"claude": {Command: "claude"},
			"codex":  {Command: "codex"},
		},
		Docks: map[string]config.DockConfig{},
	}

	// Create checkout directory
	repoDir := filepath.Join(dir, "repos", "labs")
	makeCheckout(t, repoDir)

	configPath := filepath.Join(dir, "config.toml")
	manifestPath := filepath.Join(dir, "manifest.json")
	archivePath := filepath.Join(dir, "archive.json")

	mockTmux := tmux.NewMock()
	mockGit := git.NewMock()
	mockGit.SetGlobalIgnored(true) // default: config files are gitignored

	eng := New(cfg, configPath, manifestPath, archivePath, panes.Tmux(mockTmux), mockGit)
	// The test runs in none of the stand-in's panes.
	eng.ancestors = func() (map[int]bool, error) { return map[int]bool{}, nil }

	// Set up docks in the manifest (they now own their checkout path).
	manifesttest.Save(manifestPath, &manifest.Manifest{
		Version: manifest.CurrentVersion,
		Docks: []manifest.Dock{
			{Name: "labs", Path: repoDir, Agent: "claude", Bays: []manifest.Bay{}},
		},
	})

	return eng, dir
}

func makeCheckout(t *testing.T, path string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(path, ".git"), 0o755); err != nil {
		t.Fatalf("creating checkout %s: %v", path, err)
	}
	return path
}

func TestValidateName(t *testing.T) {
	tests := []struct {
		name    string
		wantErr bool
	}{
		{"labs", false},
		{"my-dock", false},
		{"my_dock", false},
		{"a1", false},
		{"has spaces", true},
		{"has:colon", true},
		{"has/slash", true},
		{"", true},
	}
	for _, tt := range tests {
		err := ValidateName(tt.name)
		if (err != nil) != tt.wantErr {
			t.Errorf("ValidateName(%q) error=%v, wantErr=%v", tt.name, err, tt.wantErr)
		}
	}
}

// TestValidateBayName verifies the additional reservation: names
// matching current or legacy generated bay ID patterns are rejected
// so user-set Names can't shadow IDs at the CLI.
func TestValidateBayName(t *testing.T) {
	tests := []struct {
		name    string
		wantErr bool
	}{
		// Reserved — rejected.
		{"b1001", true},
		{"b42", true},
		{"w1", true},
		{"w42", true},
		{"w999", true},
		{"home", true},

		// Looks ID-shaped but isn't canonical — accepted (also accepted
		// by ValidateName).
		{"b0", false},     // n must be >= 1 to be a valid ID
		{"b01", false},    // leading zeros aren't canonical IDs
		{"w0", false},     // n must be >= 1 to be a valid ID
		{"w01", false},    // leading zeros aren't canonical IDs
		{"W1", false},     // case-sensitive: capital W is not a bay ID
		{"bay1", false},   // different prefix
		{"my-w1", false},  // not a pure w<N>
		{"w1-bug", false}, // trailing chars

		// Names that fail the base ValidateName too.
		{"has space", true},
		{"", true},

		// Friendly names — accepted.
		{"auth-fix", false},
		{"cache_ttl", false},
	}
	for _, tt := range tests {
		err := ValidateBayName(tt.name)
		if (err != nil) != tt.wantErr {
			t.Errorf("ValidateBayName(%q) error=%v, wantErr=%v", tt.name, err, tt.wantErr)
		}
	}
}

// TestAbbreviateBranch_AvoidsReservedPattern guards the case where a
// branch like fix/b1001 would otherwise produce a Name matching the
// reserved ID pattern; abbreviateBranch must prefix it so the result
// stays a legal Name.
func TestAbbreviateBranch_AvoidsReservedPattern(t *testing.T) {
	tests := []struct {
		branch string
		want   string
	}{
		{"fix/b1001", branchAbbrevReservedPrefix + "b1001"},
		{"feature/b42", branchAbbrevReservedPrefix + "b42"},
		{"b1003", branchAbbrevReservedPrefix + "b1003"},
		{"fix/w1", branchAbbrevReservedPrefix + "w1"},
		{"feature/w42", branchAbbrevReservedPrefix + "w42"},
		{"w3", branchAbbrevReservedPrefix + "w3"},
		{"home", branchAbbrevReservedPrefix + "home"},
		{"feature/home", branchAbbrevReservedPrefix + "home"},
		{"fix/auth", "auth"}, // unaffected
	}
	for _, tt := range tests {
		if got := abbreviateBranch(tt.branch); got != tt.want {
			t.Errorf("abbreviateBranch(%q) = %q, want %q", tt.branch, got, tt.want)
		}
	}
}

func TestAbbreviateBranch(t *testing.T) {
	tests := []struct {
		branch string
		want   string
	}{
		{"feature/mem-refactor", "mem-refactor"},
		{"fix/crash-on-start", "crash-on-start"},
		{"chore/update-deps", "update-deps"},
		{"plain-branch", "plain-branch"},
		{"main", "main"},
	}
	for _, tt := range tests {
		got := abbreviateBranch(tt.branch)
		if got != tt.want {
			t.Errorf("abbreviateBranch(%q) = %q, want %q", tt.branch, got, tt.want)
		}
	}
}

func TestDockNew(t *testing.T) {
	eng, dir := testEngine(t)
	researchDir := makeCheckout(t, filepath.Join(dir, "repos", "research"))

	err := eng.DockNew("research", researchDir, "", "claude", "")
	if err != nil {
		t.Fatalf("DockNew failed: %v", err)
	}

	// Verify manifest updated (docks are now in manifest, not config).

	// Verify tmux session created
	mockTmux := mockOf(eng)
	if !mockTmux.HasSessionCalled("research") {
		t.Error("tmux session not created")
	}

	// Verify manifest updated
	m, _ := eng.LoadManifest()
	if m.FindDock("research") == nil {
		t.Error("dock not in manifest")
	}
}

func TestDockNew_DuplicateName(t *testing.T) {
	eng, dir := testEngine(t)

	// labs already exists in config
	err := eng.DockNew("labs", filepath.Join(dir, "repos", "labs"), "", "claude", "")
	if err == nil {
		t.Error("expected error for duplicate dock name")
	}
}

func TestDockNew_InvalidName(t *testing.T) {
	eng, _ := testEngine(t)

	err := eng.DockNew("bad name", "", "", "", "")
	if err == nil {
		t.Error("expected error for invalid name")
	}
}

func TestDockNew_DuplicateCheckoutHasNoSideEffects(t *testing.T) {
	eng, dir := testEngine(t)
	eng.configPath = filepath.Join(dir, "config.toml")
	if err := config.Save(eng.configPath, eng.Config); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}

	oldLaunchTerminal := launchTerminal
	launchTerminal = func(terminal string, attach []string) (int, error) {
		t.Fatalf("launchTerminal should not run for invalid dock checkout")
		return 0, nil
	}
	defer func() { launchTerminal = oldLaunchTerminal }()

	err := eng.DockNew("research", filepath.Join(dir, "repos", "labs"), "", "claude", "ghostty")
	if err == nil {
		t.Fatal("expected error for duplicate checkout path")
	}
	if !strings.Contains(err.Error(), "already owned by dock") {
		t.Fatalf("error = %q, want duplicate checkout message", err)
	}

	mockTmux := mockOf(eng)
	if mockTmux.HasSessionCalled("research") {
		t.Error("invalid dock checkout should not create a tmux session")
	}
	if _, ok := eng.Config.Docks["research"]; ok {
		t.Error("invalid dock checkout should not mutate in-memory dock config")
	}
	saved, err := config.Load(eng.configPath)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if _, ok := saved.Docks["research"]; ok {
		t.Error("invalid dock checkout should not persist dock config")
	}
}

func TestDockNew_RollbackRestoresExistingConfig(t *testing.T) {
	eng, dir := testEngine(t)
	eng.configPath = filepath.Join(dir, "config.toml")
	original := config.DockConfig{Agent: "codex", Terminal: "iterm2"}
	eng.Config.Docks["research"] = original
	if err := config.Save(eng.configPath, eng.Config); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	researchDir := makeCheckout(t, filepath.Join(dir, "repos", "research"))

	oldLaunchTerminal := launchTerminal
	launchTerminal = func(terminal string, attach []string) (int, error) {
		m, err := eng.LoadManifest()
		if err != nil {
			t.Fatalf("LoadManifest: %v", err)
		}
		m.Docks = append(m.Docks, manifest.Dock{Name: "other", Path: researchDir})
		if err := manifesttest.Save(eng.manifestPath, m); err != nil {
			t.Fatalf("SaveManifest: %v", err)
		}
		return 0, nil
	}
	defer func() { launchTerminal = oldLaunchTerminal }()

	err := eng.DockNew("research", researchDir, "", "claude", "ghostty")
	if err == nil {
		t.Fatal("expected error for duplicate checkout introduced before manifest save")
	}
	if !strings.Contains(err.Error(), "already owned by dock") {
		t.Fatalf("error = %q, want duplicate checkout message", err)
	}

	got, ok := eng.Config.Docks["research"]
	if !ok || got.Agent != original.Agent || got.Terminal != original.Terminal {
		t.Fatalf("in-memory dock config = %#v, want %#v", got, original)
	}
	saved, err := config.Load(eng.configPath)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	got, ok = saved.Docks["research"]
	if !ok || got.Agent != original.Agent || got.Terminal != original.Terminal {
		t.Fatalf("persisted dock config = %#v, want %#v", got, original)
	}
	mockTmux := mockOf(eng)
	if exists, _ := mockTmux.HasSession("research"); exists {
		t.Error("failed dock creation should roll back tmux session")
	}
}

func TestDockNew_DefaultConfigSavesTerminal(t *testing.T) {
	dir := t.TempDir()
	checkout := makeCheckout(t, filepath.Join(dir, "repos", "research"))
	cfg := config.DefaultConfig()
	eng := New(
		cfg,
		filepath.Join(dir, "config.toml"),
		filepath.Join(dir, "manifest.json"),
		filepath.Join(dir, "archive.json"),
		panes.Tmux(tmux.NewMock()),
		git.NewMock(),
	)

	oldLaunchTerminal := launchTerminal
	launchTerminal = func(terminal string, attach []string) (int, error) {
		session := attach[len(attach)-1]
		if terminal != "ghostty" || session != "research" {
			t.Fatalf("launchTerminal(%q, %q)", terminal, session)
		}
		return 4242, nil
	}
	defer func() { launchTerminal = oldLaunchTerminal }()

	if err := eng.DockNew("research", checkout, "", "", "ghostty"); err != nil {
		t.Fatalf("DockNew: %v", err)
	}
	if got := eng.Config.Docks["research"].Terminal; got != "ghostty" {
		t.Errorf("in-memory terminal = %q, want ghostty", got)
	}
	saved, err := config.Load(eng.configPath)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if got := saved.Docks["research"].Terminal; got != "ghostty" {
		t.Errorf("persisted terminal = %q, want ghostty", got)
	}
}

func TestDockNew_LaunchesHostTerminal(t *testing.T) {
	eng, dir := testEngine(t)
	eng.configPath = filepath.Join(dir, "config.toml")
	config.Save(eng.configPath, eng.Config)
	researchDir := makeCheckout(t, filepath.Join(dir, "repos", "research"))

	oldLaunchTerminal := launchTerminal
	launchTerminal = func(terminal string, attach []string) (int, error) {
		session := attach[len(attach)-1]
		if terminal != "ghostty" || session != "research" {
			t.Fatalf("launchTerminal(%q, %q)", terminal, session)
		}
		return 4242, nil
	}
	defer func() { launchTerminal = oldLaunchTerminal }()

	// Pass terminal name directly to DockNew.
	err := eng.DockNew("research", researchDir, "", "claude", "ghostty")
	if err != nil {
		t.Fatalf("DockNew: %v", err)
	}

	m, _ := eng.LoadManifest()
	dock := m.FindDock("research")
	if dock == nil {
		t.Fatal("dock not in manifest")
	}
	if dock.Host == nil {
		t.Fatal("dock.Host should be set when terminal is configured")
	}
	if dock.Host.AppCommand != "ghostty" {
		t.Errorf("host app_command = %q, want ghostty", dock.Host.AppCommand)
	}
	if dock.Host.PID != 4242 {
		t.Errorf("host pid = %d, want 4242", dock.Host.PID)
	}
	// Config should have Terminal override persisted.
	if dc, ok := eng.Config.Docks["research"]; !ok || dc.Terminal != "ghostty" {
		t.Errorf("config terminal override not persisted")
	}
}

func TestRecover_RelaunchesHostTerminal(t *testing.T) {
	eng, _ := testEngine(t)

	oldLaunchTerminal := launchTerminal
	launchTerminal = func(terminal string, attach []string) (int, error) {
		session := attach[len(attach)-1]
		if terminal != "ghostty" || session != "labs" {
			t.Fatalf("launchTerminal(%q, %q)", terminal, session)
		}
		return 4242, nil
	}
	defer func() { launchTerminal = oldLaunchTerminal }()

	// Set host terminal on the existing labs dock in the manifest.
	m, _ := eng.LoadManifest()
	dock := m.FindDock("labs")
	dock.Host = &manifest.GUIAttrs{AppCommand: "ghostty", PID: 0}
	manifesttest.Save(eng.manifestPath, m)

	eng.Config.Docks["labs"] = config.DockConfig{
		Terminal: "ghostty",
	}

	mockTmux := mockOf(eng)
	mockTmux.Reset()

	_, err := eng.Recover()
	if err != nil {
		t.Fatalf("Recover: %v", err)
	}

	// After recovery, the host PID should be updated (non-zero).
	m, _ = eng.LoadManifest()
	dock = m.FindDock("labs")
	if dock == nil {
		t.Fatal("dock not found after recovery")
	}
	if dock.Host == nil {
		t.Fatal("dock.Host should persist through recovery")
	}
	if dock.Host.PID != 4242 {
		t.Fatalf("dock.Host.PID = %d, want 4242", dock.Host.PID)
	}
}

func TestRecover_HostTerminalFailureIsWarning(t *testing.T) {
	eng, _ := testEngine(t)

	oldLaunchTerminal := launchTerminal
	launchTerminal = func(terminal string, attach []string) (int, error) {
		return 0, fmt.Errorf("missing terminal binary")
	}
	defer func() { launchTerminal = oldLaunchTerminal }()

	m, _ := eng.LoadManifest()
	dock := m.FindDock("labs")
	dock.Host = &manifest.GUIAttrs{AppCommand: "ghostty", PID: 0}
	manifesttest.Save(eng.manifestPath, m)

	eng.Config.Docks["labs"] = config.DockConfig{
		Terminal: "ghostty",
	}

	mockTmux := mockOf(eng)
	mockTmux.Reset()

	results, err := eng.Recover()
	if err != nil {
		t.Fatalf("Recover returned hard error for terminal warning: %v", err)
	}
	if len(results) != 1 {
		t.Fatalf("results = %d, want 1", len(results))
	}
	if len(results[0].Warnings) != 1 || !strings.Contains(results[0].Warnings[0], "missing terminal binary") {
		t.Fatalf("warnings = %v, want launch-terminal warning", results[0].Warnings)
	}

	m, _ = eng.LoadManifest()
	dock = m.FindDock("labs")
	if dock == nil || dock.Host == nil {
		t.Fatal("dock host missing after recovery")
	}
	if dock.Host.PID != 0 {
		t.Fatalf("dock.Host.PID = %d, want unchanged 0 on warning", dock.Host.PID)
	}
}

func TestBayNew_Worktree(t *testing.T) {
	eng, _ := testEngine(t)

	bay, err := eng.BayNew(BayNewOptions{Dock: "labs"})
	if err != nil {
		t.Fatalf("BayNew failed: %v", err)
	}

	if bay.Type != manifest.BayTypeWorktree {
		t.Errorf("type = %q, want worktree", bay.Type)
	}
	if bay.ID != "b1001" {
		t.Errorf("id = %q, want b1001", bay.ID)
	}
	if len(bay.Surfaces) != 1 {
		t.Fatalf("surfaces = %d, want 1", len(bay.Surfaces))
	}
	if bay.Surfaces[0].Type != manifest.SurfaceTypeAgent {
		t.Errorf("surface type = %q, want agent", bay.Surfaces[0].Type)
	}
	if bay.Surfaces[0].Tmux == nil || bay.Surfaces[0].Tmux.PaneID == "" {
		t.Error("expected first surface to record tmux pane ID")
	}

	// Verify worktree was created
	mockGit := eng.Git.(*git.Mock)
	if len(mockGit.CreatedWorktrees()) != 1 {
		t.Errorf("expected 1 worktree created, got %d", len(mockGit.CreatedWorktrees()))
	}

	// Verify manifest persisted
	m, _ := eng.LoadManifest()
	dock := m.FindDock("labs")
	if dock == nil || dock.FindBayByID("b1001") == nil {
		t.Error("bay not in manifest")
	}

	// Second bay gets b1002.
	bay2, err := eng.BayNew(BayNewOptions{Dock: "labs"})
	if err != nil {
		t.Fatalf("second BayNew failed: %v", err)
	}
	if bay2.ID != "b1002" {
		t.Errorf("second bay id = %q, want b1002", bay2.ID)
	}
}

func TestBayNew_DispatchesPrepareWorkerWhenConfigured(t *testing.T) {
	eng, _ := testEngine(t)
	eng.Config.Docks["labs"] = config.DockConfig{
		BayPrepare: []config.BayPrepareConfig{{
			Name:    "vendors",
			Command: []string{"true"},
		}},
	}
	var calls [][]string
	eng.startWorker = func(exe string, args []string) error {
		calls = append(calls, append([]string{exe}, args...))
		return nil
	}

	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Shell: true})
	if err != nil {
		t.Fatalf("BayNew: %v", err)
	}
	if len(calls) != 1 {
		t.Fatalf("prepare worker starts = %d, want 1", len(calls))
	}
	got := strings.Join(calls[0], " ")
	for _, want := range []string{"prepare-worker", "--dock labs", "--bay " + bay.ID} {
		if !strings.Contains(got, want) {
			t.Fatalf("prepare worker args %q missing %q", got, want)
		}
	}
}

func TestBayNew_DoesNotDispatchPrepareWorkerWithoutConfig(t *testing.T) {
	eng, _ := testEngine(t)
	var calls int
	eng.startWorker = func(exe string, args []string) error {
		calls++
		return nil
	}

	if _, err := eng.BayNew(BayNewOptions{Dock: "labs", Shell: true}); err != nil {
		t.Fatalf("BayNew: %v", err)
	}
	if calls != 0 {
		t.Fatalf("prepare worker starts = %d, want 0", calls)
	}
}

func TestBayNew_InvalidNameDoesNotCreateWorktree(t *testing.T) {
	eng, _ := testEngine(t)

	if _, err := eng.BayNew(BayNewOptions{Dock: "labs", Name: "bad name"}); err == nil {
		t.Fatal("expected invalid bay name to fail")
	}

	mockGit := eng.Git.(*git.Mock)
	if got := len(mockGit.CreatedWorktrees()); got != 0 {
		t.Fatalf("created worktrees = %d, want 0", got)
	}
}

func TestBayNew_BranchNameCollisionGetsUniqueName(t *testing.T) {
	eng, _ := testEngine(t)

	if _, err := eng.BayNew(BayNewOptions{Dock: "labs", Name: "new-branch", Shell: true}); err != nil {
		t.Fatalf("seed bay: %v", err)
	}

	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Branch: "feature/new-branch"})
	if err != nil {
		t.Fatalf("BayNew with colliding branch name: %v", err)
	}
	if bay.Name != "new-branch-2" {
		t.Fatalf("bay name = %q, want new-branch-2", bay.Name)
	}
}

func TestBayNew_RequireAgentUsesProbeWhenNoDockDefault(t *testing.T) {
	eng, _ := testEngine(t)

	m, _ := eng.LoadManifest()
	m.FindDock("labs").Agent = ""
	if err := manifesttest.Save(eng.manifestPath, m); err != nil {
		t.Fatalf("saveManifest: %v", err)
	}
	eng.Config.DefaultAgent = ""

	// With no dock default and no config default, falls through to
	// PATH probe. If an agent is on PATH, it succeeds; if not, it
	// fails. Both outcomes are valid — just verify it doesn't panic.
	_, _ = eng.BayNew(BayNewOptions{Dock: "labs", RequireAgent: true})
}

func TestBayNew_UnknownExplicitAgentFails(t *testing.T) {
	eng, _ := testEngine(t)

	if _, err := eng.BayNew(BayNewOptions{Dock: "labs", Agent: "ghostwriter", RequireAgent: true}); err == nil || !strings.Contains(err.Error(), `unknown agent "ghostwriter"`) {
		t.Fatalf("BayNew error = %v, want unknown agent", err)
	}
}

func TestBayNew_ShellIgnoresInvalidDefaultAgent(t *testing.T) {
	eng, _ := testEngine(t)
	eng.Config.Docks["labs"] = config.DockConfig{Agent: "ghostwriter"}

	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Shell: true})
	if err != nil {
		t.Fatalf("BayNew failed: %v", err)
	}
	if bay.ID != "b1001" {
		t.Fatalf("id = %q, want b1001", bay.ID)
	}
	if len(bay.Surfaces) != 1 || bay.Surfaces[0].Type != manifest.SurfaceTypeShell {
		t.Fatalf("surfaces = %#v, want single shell surface", bay.Surfaces)
	}
}

func TestBayNew_CopiesWorktreeincludeFiles(t *testing.T) {
	eng, dir := testEngine(t)

	repoDir := filepath.Join(dir, "repos", "labs")

	// .worktreeinclude uses gitignore syntax — a glob here exercises that.
	os.WriteFile(filepath.Join(repoDir, ".worktreeinclude"), []byte("*.env\n"), 0o644)

	// Source file the pattern should match, and mock the expansion.
	os.WriteFile(filepath.Join(repoDir, "local.env"), []byte("SECRET=abc\n"), 0o644)
	mockGit := eng.Git.(*git.Mock)
	mockGit.SetExcludeMatches(repoDir, ".worktreeinclude", nil, []string{"local.env"})

	bay, err := eng.BayNew(BayNewOptions{Dock: "labs"})
	if err != nil {
		t.Fatalf("BayNew: %v", err)
	}

	data, err := os.ReadFile(filepath.Join(bay.Path, "local.env"))
	if err != nil {
		t.Fatalf("local.env not copied to worktree: %v", err)
	}
	if string(data) != "SECRET=abc\n" {
		t.Errorf("local.env content = %q, want SECRET=abc", data)
	}
}

func TestBayNew_SkipsWorktreeincludeIfMissing(t *testing.T) {
	eng, _ := testEngine(t)

	// No .worktreeinclude file — should not error.
	bay, err := eng.BayNew(BayNewOptions{Dock: "labs"})
	if err != nil {
		t.Fatalf("BayNew: %v", err)
	}
	_ = bay
}

func TestBayNew_RefusesWorktreeincludeTrackedFile(t *testing.T) {
	eng, dir := testEngine(t)

	repoDir := filepath.Join(dir, "repos", "labs")
	os.WriteFile(filepath.Join(repoDir, ".worktreeinclude"), []byte("config.toml\n*.env\n"), 0o644)
	os.WriteFile(filepath.Join(repoDir, "local.env"), []byte("OK=1\n"), 0o644)

	// config.toml is tracked → refuse; local.env is untracked + ignored → copy.
	mockGit := eng.Git.(*git.Mock)
	mockGit.SetExcludeMatches(repoDir, ".worktreeinclude",
		[]string{"config.toml"}, []string{"local.env"})

	bay, err := eng.BayNew(BayNewOptions{Dock: "labs"})
	if err != nil {
		t.Fatalf("BayNew should not error on refusal; got: %v", err)
	}
	if _, err := os.Stat(filepath.Join(bay.Path, "config.toml")); !os.IsNotExist(err) {
		t.Errorf("tracked config.toml should NOT have been copied into worktree")
	}
	if _, err := os.Stat(filepath.Join(bay.Path, "local.env")); err != nil {
		t.Errorf("valid local.env should still have been copied: %v", err)
	}
}

func TestBayNew_RefusesWorktreeincludeNonIgnoredFile(t *testing.T) {
	eng, dir := testEngine(t)

	repoDir := filepath.Join(dir, "repos", "labs")
	os.WriteFile(filepath.Join(repoDir, ".worktreeinclude"), []byte("notes.txt\n"), 0o644)
	os.WriteFile(filepath.Join(repoDir, "notes.txt"), []byte("x\n"), 0o644)

	mockGit := eng.Git.(*git.Mock)
	mockGit.SetGlobalIgnored(false) // notes.txt is NOT covered by .gitignore
	mockGit.SetExcludeMatches(repoDir, ".worktreeinclude", nil, []string{"notes.txt"})

	bay, err := eng.BayNew(BayNewOptions{Dock: "labs"})
	if err != nil {
		t.Fatalf("BayNew should not error on refusal; got: %v", err)
	}
	if _, err := os.Stat(filepath.Join(bay.Path, "notes.txt")); !os.IsNotExist(err) {
		t.Errorf("non-gitignored notes.txt should NOT have been copied into worktree")
	}
}

func TestBayNew_SequentialDefaultNames(t *testing.T) {
	eng, _ := testEngine(t)

	bay1, err := eng.BayNew(BayNewOptions{Dock: "labs"})
	if err != nil {
		t.Fatalf("first BayNew: %v", err)
	}
	if bay1.ID != "b1001" {
		t.Errorf("first bay id = %q, want b1001", bay1.ID)
	}

	bay2, err := eng.BayNew(BayNewOptions{Dock: "labs"})
	if err != nil {
		t.Fatalf("second BayNew: %v", err)
	}
	if bay2.ID != "b1002" {
		t.Errorf("second bay id = %q, want b1002", bay2.ID)
	}

	// Close both, create another: a closed bay's ID is not given out again.
	eng.BayClose("labs", "b1002", true)
	eng.BayClose("labs", "b1001", true)
	bay3, err := eng.BayNew(BayNewOptions{Dock: "labs"})
	if err != nil {
		t.Fatalf("third BayNew: %v", err)
	}
	if bay3.ID != "b1003" {
		t.Errorf("third bay id = %q, want b1003 (no reuse after close)", bay3.ID)
	}
}

func TestSurfaceAdd_PersistsTmuxPaneID(t *testing.T) {
	eng, _ := testEngine(t)

	_, err := eng.BayNew(BayNewOptions{Dock: "labs", Shell: true})
	if err != nil {
		t.Fatalf("BayNew failed: %v", err)
	}

	if err := eng.SurfaceAdd(SurfaceAddOptions{DockName: "labs", BayName: "b1001", Type: manifest.SurfaceTypeAgent, Name: "agent", Agent: "codex", SplitDir: "v"}); err != nil {
		t.Fatalf("SurfaceAdd failed: %v", err)
	}

	bay, err := eng.BayShow("labs", "b1001")
	if err != nil {
		t.Fatalf("BayShow failed: %v", err)
	}
	if len(bay.Surfaces) != 2 {
		t.Fatalf("surfaces = %d, want 2", len(bay.Surfaces))
	}
	if bay.Surfaces[1].Tmux == nil || bay.Surfaces[1].Tmux.PaneID == "" {
		t.Fatal("expected added surface to record tmux pane ID")
	}
}

func TestSurfaceAdd_UnknownAgentFailsWithoutPersistingSurface(t *testing.T) {
	eng, _ := testEngine(t)

	if _, err := eng.BayNew(BayNewOptions{Dock: "labs", Shell: true}); err != nil {
		t.Fatalf("BayNew failed: %v", err)
	}

	err := eng.SurfaceAdd(SurfaceAddOptions{DockName: "labs", BayName: "b1001", Type: manifest.SurfaceTypeAgent, Name: "agent", Agent: "ghostwriter", SplitDir: "v"})
	if err == nil || !strings.Contains(err.Error(), `unknown agent "ghostwriter"`) {
		t.Fatalf("SurfaceAdd error = %v, want unknown agent", err)
	}

	bay, err := eng.BayShow("labs", "b1001")
	if err != nil {
		t.Fatalf("BayShow failed: %v", err)
	}
	if got := len(bay.Surfaces); got != 1 {
		t.Fatalf("surfaces = %d, want 1", got)
	}
}

// A program that tmux refuses to start leaves no surface, window or pane. A
// session with no other window than an unused placeholder keeps a placeholder.
func TestSurfaceAdd_RefusedStartIsRolledBack(t *testing.T) {
	for _, split := range []string{"", "v"} {
		eng, _ := testEngine(t)
		if _, err := eng.BayNew(BayNewOptions{Dock: "labs", Shell: true}); err != nil {
			t.Fatal(err)
		}
		mock := mockOf(eng)
		windows, err := mock.ListWindows("labs")
		if err != nil || len(windows) != 1 {
			t.Fatalf("windows = %v, %v", windows, err)
		}
		only := windows[0].ID
		if split == "" {
			if err := mock.SetWindowOption(only, panes.PlaceholderMarker, "1"); err != nil {
				t.Fatal(err)
			}
		}
		mock.RespawnPaneErr = errors.New("command too long")
		err = eng.SurfaceAdd(SurfaceAddOptions{DockName: "labs", BayName: "b1001",
			Type: manifest.SurfaceTypeCmd, Name: "run", Command: "make", SplitDir: split})
		if err == nil || !strings.Contains(err.Error(), "command too long") {
			t.Fatalf("split %q: err = %v", split, err)
		}
		windows, err = mock.ListWindows("labs")
		if err != nil || len(windows) != 1 || (split == "") == (windows[0].ID == only) {
			t.Fatalf("split %q: windows = %v, %v; the first was %s", split, windows, err, only)
		}
		if split == "" {
			if v, _ := mock.GetWindowOption(windows[0].ID, panes.PlaceholderMarker); v != "1" {
				t.Errorf("the window left is no placeholder")
			}
		}
		if panes, _ := mock.ListPanes(windows[0].ID); len(panes) != 1 {
			t.Errorf("split %q: panes = %v", split, panes)
		}
		if bay, err := eng.BayShow("labs", "b1001"); err != nil || len(bay.Surfaces) != 1 {
			t.Errorf("split %q: bay = %+v, %v", split, bay, err)
		}
	}
}

func TestSurfaceAdd_EveryRefusedProgramIsAnError(t *testing.T) {
	for _, opts := range []SurfaceAddOptions{
		{Type: manifest.SurfaceTypeAgent, Agent: "codex"},
		{Type: manifest.SurfaceTypeCmd, Command: "make"},
		{Type: manifest.SurfaceTypeEditor, Command: "vi"},
	} {
		eng, _ := testEngine(t)
		if _, err := eng.BayNew(BayNewOptions{Dock: "labs", Shell: true}); err != nil {
			t.Fatal(err)
		}
		mockOf(eng).RespawnPaneErr = errors.New("command too long")
		opts.DockName, opts.BayName, opts.Name = "labs", "b1001", "added"
		if err := eng.SurfaceAdd(opts); err == nil || !strings.Contains(err.Error(), "command too long") {
			t.Errorf("%s: err = %v", opts.Type, err)
		}
		if bay, err := eng.BayShow("labs", "b1001"); err != nil || len(bay.Surfaces) != 1 {
			t.Errorf("%s: bay = %+v, %v", opts.Type, bay, err)
		}
	}
}

// A new window whose pane cannot be told starts nothing in any pane, and is
// removed.
func TestANewWindowWithoutAPaneIsRolledBack(t *testing.T) {
	for _, noAnswer := range []bool{true, false} {
		for _, surface := range []bool{false, true} {
			eng, _ := testEngine(t)
			if _, err := eng.BayNew(BayNewOptions{Dock: "labs", Shell: true}); err != nil {
				t.Fatal(err)
			}
			mock := mockOf(eng)
			before, _ := mock.ListWindows("labs")
			calls := len(mock.Calls)
			removed := len(eng.Git.(*git.Mock).RemovedWorktrees())
			if noAnswer {
				mock.ListPanesErr = errors.New("no answer")
			}
			mock.NoPanes = !noAnswer
			var err error
			if surface {
				err = eng.SurfaceAdd(SurfaceAddOptions{DockName: "labs", BayName: "b1001",
					Type: manifest.SurfaceTypeCmd, Name: "run", Command: "make"})
			} else {
				_, err = eng.BayNew(BayNewOptions{Dock: "labs", Agent: "codex"})
				removed++
			}
			if err == nil {
				t.Errorf("surface %v: no error", surface)
			}
			for _, c := range mock.Calls[calls:] {
				if c.Method == "RespawnPane" {
					t.Errorf("surface %v: %v", surface, c)
				}
			}
			after, _ := mock.ListWindows("labs")
			if len(after) != len(before) || after[0].ID != before[0].ID {
				t.Errorf("surface %v: windows %v, then %v", surface, before, after)
			}
			if got := len(eng.Git.(*git.Mock).RemovedWorktrees()); got != removed {
				t.Errorf("surface %v: %d worktrees removed, want %d", surface, got, removed)
			}
			m, err := eng.LoadManifest()
			if err != nil {
				t.Fatal(err)
			}
			if bays := m.FindDock("labs").Bays; len(bays) != 1 || len(bays[0].Surfaces) != 1 {
				t.Errorf("surface %v: bays = %+v", surface, bays)
			}
		}
	}
}

// A placeholder that someone has used stays the session's only window after a
// refused start.
func TestARefusedStartAddsNoPlaceholderBesideAUsedOne(t *testing.T) {
	eng, _ := testEngine(t)
	mock := mockOf(eng)
	if err := mock.NewSession("labs"); err != nil {
		t.Fatal(err)
	}
	before, _ := mock.ListWindows("labs")
	if err := mock.SetWindowOption(before[0].ID, panes.PlaceholderMarker, "1"); err != nil {
		t.Fatal(err)
	}
	panes, _ := mock.ListPanes(before[0].ID)
	mock.SetPaneCursorY(panes[0].ID, 5)
	mock.RespawnPaneErr = errors.New("command too long")
	if _, err := eng.BayNew(BayNewOptions{Dock: "labs", Agent: "codex"}); err == nil {
		t.Fatal("no error")
	}
	after, _ := mock.ListWindows("labs")
	if len(after) != 1 || after[0].ID != before[0].ID {
		t.Errorf("windows %v, then %v", before, after)
	}
}

func TestSurfaceAdd_PrefersCurrentPaneAsSplitParent(t *testing.T) {
	eng, _ := testEngine(t)

	if _, err := eng.BayNew(BayNewOptions{Dock: "labs", Shell: true}); err != nil {
		t.Fatalf("BayNew failed: %v", err)
	}
	if err := eng.SurfaceAdd(SurfaceAddOptions{DockName: "labs", BayName: "b1001", Type: manifest.SurfaceTypeShell, Name: "shell-2", SplitDir: "v"}); err != nil {
		t.Fatalf("SurfaceAdd shell-2 failed: %v", err)
	}

	bay, err := eng.BayShow("labs", "b1001")
	if err != nil {
		t.Fatalf("BayShow failed: %v", err)
	}
	mockTmux := mockOf(eng)
	mockTmux.SetCurrentPaneID(bay.Surfaces[0].Tmux.PaneID)

	if err := eng.SurfaceAdd(SurfaceAddOptions{DockName: "labs", BayName: "b1001", Type: manifest.SurfaceTypeShell, Name: "shell-3", SplitDir: "v"}); err != nil {
		t.Fatalf("SurfaceAdd shell-3 failed: %v", err)
	}

	bay, err = eng.BayShow("labs", "b1001")
	if err != nil {
		t.Fatalf("BayShow failed: %v", err)
	}
	s := bay.FindSurface("shell-3")
	if s == nil {
		t.Fatal("surface shell-3 not found")
	}
	if s.Tmux.SplitFrom != bay.Surfaces[0].ID {
		t.Fatalf("split_from = %d, want %d", s.Tmux.SplitFrom, bay.Surfaces[0].ID)
	}
}

func TestSurfaceAdd_FallsBackToLastFocusedSurface(t *testing.T) {
	eng, _ := testEngine(t)

	if _, err := eng.BayNew(BayNewOptions{Dock: "labs", Shell: true}); err != nil {
		t.Fatalf("BayNew failed: %v", err)
	}
	if err := eng.SurfaceAdd(SurfaceAddOptions{DockName: "labs", BayName: "b1001", Type: manifest.SurfaceTypeShell, Name: "shell-2", SplitDir: "v"}); err != nil {
		t.Fatalf("SurfaceAdd shell-2 failed: %v", err)
	}

	bay, err := eng.BayShow("labs", "b1001")
	if err != nil {
		t.Fatalf("BayShow failed: %v", err)
	}
	if err := eng.SetLastFocused("labs", "b1001", bay.Surfaces[1].ID); err != nil {
		t.Fatalf("SetLastFocused failed: %v", err)
	}

	if err := eng.SurfaceAdd(SurfaceAddOptions{DockName: "labs", BayName: "b1001", Type: manifest.SurfaceTypeShell, Name: "shell-3", SplitDir: "v"}); err != nil {
		t.Fatalf("SurfaceAdd shell-3 failed: %v", err)
	}

	bay, err = eng.BayShow("labs", "b1001")
	if err != nil {
		t.Fatalf("BayShow failed: %v", err)
	}
	s := bay.FindSurface("shell-3")
	if s == nil {
		t.Fatal("surface shell-3 not found")
	}
	if s.Tmux.SplitFrom != bay.Surfaces[1].ID {
		t.Fatalf("split_from = %d, want %d", s.Tmux.SplitFrom, bay.Surfaces[1].ID)
	}
}

func TestBayNew_External(t *testing.T) {
	eng, dir := testEngine(t)

	extDir := filepath.Join(dir, "external-project")
	os.MkdirAll(extDir, 0o755)

	bay, err := eng.BayNew(BayNewOptions{
		Dock: "labs",
		Dir:  extDir,
		Name: "ext1",
	})
	if err != nil {
		t.Fatalf("BayNew external failed: %v", err)
	}

	if bay.Type != manifest.BayTypeExternal {
		t.Errorf("type = %q, want external", bay.Type)
	}
	if bay.Path != extDir {
		t.Errorf("path = %q, want %q", bay.Path, extDir)
	}

	// No worktree should have been created
	mockGit := eng.Git.(*git.Mock)
	if len(mockGit.CreatedWorktrees()) != 0 {
		t.Error("worktree should not be created for external bay")
	}
}

func TestBayNew_Shell(t *testing.T) {
	eng, _ := testEngine(t)

	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Shell: true})
	if err != nil {
		t.Fatalf("BayNew shell failed: %v", err)
	}

	if bay.Surfaces[0].Type != manifest.SurfaceTypeShell {
		t.Errorf("surface type = %q, want shell", bay.Surfaces[0].Type)
	}
}

func TestBayNew_UnknownDock(t *testing.T) {
	eng, _ := testEngine(t)

	_, err := eng.BayNew(BayNewOptions{Dock: "nonexistent"})
	if err == nil {
		t.Error("expected error for unknown dock")
	}
}

func TestBayClose_Worktree(t *testing.T) {
	eng, _ := testEngine(t)

	// Create bay
	_, err := eng.BayNew(BayNewOptions{Dock: "labs"})
	if err != nil {
		t.Fatalf("BayNew failed: %v", err)
	}

	// Close it
	err = eng.BayClose("labs", "b1001", false)
	if err != nil {
		t.Fatalf("BayClose failed: %v", err)
	}

	// Verify removed from manifest
	m, _ := eng.LoadManifest()
	dock := m.FindDock("labs")
	if dock != nil && dock.FindBayByID("b1001") != nil {
		t.Error("bay should be removed from manifest")
	}

	// Verify worktree removed
	mockGit := eng.Git.(*git.Mock)
	if len(mockGit.RemovedWorktrees()) != 1 {
		t.Errorf("expected 1 worktree removed, got %d", len(mockGit.RemovedWorktrees()))
	}

	// Verify archived
	archive, err := manifest.LoadArchive(eng.archivePath)
	if err != nil {
		t.Fatalf("loading archive: %v", err)
	}
	archiveDock := archive.FindDock("labs")
	if archiveDock == nil || archiveDock.FindBayByID("b1001") == nil {
		t.Error("bay should be in archive")
	}
}

func TestBayClose_LeavesAnUnreadableArchiveAlone(t *testing.T) {
	eng, _ := testEngine(t)
	if _, err := eng.BayNew(BayNewOptions{Dock: "labs"}); err != nil {
		t.Fatalf("BayNew failed: %v", err)
	}
	damaged := []byte("{not json")
	if err := os.WriteFile(eng.archivePath, damaged, 0o644); err != nil {
		t.Fatal(err)
	}

	if err := eng.BayClose("labs", "b1001", false); err != nil {
		t.Fatalf("BayClose failed: %v", err)
	}

	got, err := os.ReadFile(eng.archivePath)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(damaged) {
		t.Errorf("archive was replaced: %q", got)
	}
}

func TestBayClose_DeletesPushedBranch(t *testing.T) {
	eng, _ := testEngine(t)

	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Branch: "fix/cleanup"})
	if err != nil {
		t.Fatalf("BayNew: %v", err)
	}
	// The worktree path must exist for safety checks to run.
	os.MkdirAll(bay.Path, 0o755)

	// Branch is pushed (HasUnpushedCommits returns false — the default).
	if err := eng.BayClose("labs", bay.ID, false); err != nil {
		t.Fatalf("BayClose: %v", err)
	}

	mockGit := eng.Git.(*git.Mock)
	deleted := mockGit.DeletedBranches()
	if len(deleted) != 1 {
		t.Fatalf("expected 1 branch deleted, got %d: %v", len(deleted), deleted)
	}
	if deleted[0].Args[1] != "fix/cleanup" {
		t.Errorf("deleted branch = %q, want fix/cleanup", deleted[0].Args[1])
	}
}

func TestBayClose_KeepsBranchWhenUnpushed(t *testing.T) {
	eng, _ := testEngine(t)

	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Branch: "fix/wip"})
	if err != nil {
		t.Fatalf("BayNew: %v", err)
	}
	os.MkdirAll(bay.Path, 0o755)

	// Mark the bay as having unpushed commits.
	mockGit := eng.Git.(*git.Mock)
	mockGit.SetUnpushed(bay.Path, true)

	// Force close (non-force would refuse due to unpushed commits).
	if err := eng.BayClose("labs", bay.ID, true); err != nil {
		t.Fatalf("BayClose --force: %v", err)
	}

	// Branch should NOT be deleted — unpushed commits exist.
	if len(mockGit.DeletedBranches()) != 0 {
		t.Errorf("branch should not be deleted when unpushed commits exist; got %v", mockGit.DeletedBranches())
	}
}

func TestBayClose_AllowsMergedPRHeadWhenPatchCheckSaysUnlanded(t *testing.T) {
	eng, _ := testEngine(t)

	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Branch: "fix/squash"})
	if err != nil {
		t.Fatalf("BayNew: %v", err)
	}
	os.MkdirAll(bay.Path, 0o755)

	if err := eng.withManifest(func(m *manifest.Manifest) error {
		got := m.FindDock("labs").FindBayByID(bay.ID)
		got.Worktree.PR = "123"
		return nil
	}); err != nil {
		t.Fatalf("set PR: %v", err)
	}

	mockGit := eng.Git.(*git.Mock)
	mockGit.SetUnpushed(bay.Path, true)
	mockGit.SetLocalHeadInMergedPR(bay.Path, "123", true)

	if err := eng.BayClose("labs", bay.ID, false); err != nil {
		t.Fatalf("BayClose: %v", err)
	}
	if deleted := mockGit.DeletedBranches(); len(deleted) != 1 {
		t.Fatalf("expected branch delete after merged PR close, got %v", deleted)
	}
}

func TestBayClose_RefusesCommitsAfterMergedPR(t *testing.T) {
	eng, _ := testEngine(t)

	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Branch: "fix/continued"})
	if err != nil {
		t.Fatalf("BayNew: %v", err)
	}
	os.MkdirAll(bay.Path, 0o755)

	if err := eng.withManifest(func(m *manifest.Manifest) error {
		got := m.FindDock("labs").FindBayByID(bay.ID)
		got.Worktree.PR = "123"
		return nil
	}); err != nil {
		t.Fatalf("set PR: %v", err)
	}

	mockGit := eng.Git.(*git.Mock)
	mockGit.SetUnpushed(bay.Path, true)
	mockGit.SetLocalHeadInMergedPR(bay.Path, "123", false)

	err = eng.BayClose("labs", bay.ID, false)
	if err == nil || !strings.Contains(err.Error(), "1 commit that only the local branch fix/continued has") {
		t.Fatalf("expected unlanded refusal, got %v", err)
	}
	if deleted := mockGit.DeletedBranches(); len(deleted) != 0 {
		t.Fatalf("branch should not be deleted after refusal, got %v", deleted)
	}
}

// bay tidy and bay close --done count a merged PR only when it was merged
// into the default branch.
func TestTidyAndDoneAskWhatThePRWasMergedInto(t *testing.T) {
	for _, other := range []bool{false, true} {
		eng, _ := testEngine(t)
		bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Branch: "work"})
		if err != nil {
			t.Fatal(err)
		}
		os.MkdirAll(bay.Path, 0o755)
		if err := eng.withManifest(func(m *manifest.Manifest) error {
			m.FindDock("labs").FindBayByID(bay.ID).Worktree.PR = "7"
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		bay.Worktree.PR = "7"
		mock := eng.Git.(*git.Mock)
		mock.SetUnpushed(bay.Path, true)
		mock.SetLocalHeadInMergedPR(bay.Path, "7", true)
		if other {
			mock.SetPRBaseOther(bay.Path)
		}
		if unlanded, err := eng.HasUnlandedCommits(bay); err != nil || unlanded != other {
			t.Errorf("merged into another branch %v: unlanded %v, %v", other, unlanded, err)
		}
		_, skipped, err := eng.BayCloseDone("labs", false, true)
		if err != nil {
			t.Fatal(err)
		}
		if pending := slices.ContainsFunc(skipped, func(s string) bool { return strings.Contains(s, bay.ID+" (pending)") }); pending != other {
			t.Errorf("merged into another branch %v: skipped %q", other, skipped)
		}
	}
}

// squashedGit is a repository whose commits are on the default branch as one
// squash: no branch of the remote has them, and they are held.
type squashedGit struct{ *git.Mock }

func (squashedGit) HasUnpushedCommits(string) (bool, error) { return true, nil }

// What decides is whether the commits are held, not whether they are pushed.
func TestBayClose_AcceptsASquash(t *testing.T) {
	eng, _ := testEngine(t)
	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Branch: "fix/squashed"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(bay.Path, 0o755); err != nil {
		t.Fatal(err)
	}
	eng.Git = squashedGit{eng.Git.(*git.Mock)}
	if err := eng.BayClose("labs", bay.ID, false); err != nil {
		t.Error(err)
	}
}

func TestBayClose_SavesTheFilesBeforeItRemovesThem(t *testing.T) {
	for name, c := range map[string]struct {
		fails, force, closes bool
	}{
		"saved":                        {closes: true},
		"not saved":                    {fails: true},
		"not saved, but forced":        {fails: true, force: true, closes: true},
		"saved, although it is forced": {force: true, closes: true},
	} {
		t.Run(name, func(t *testing.T) {
			eng, _ := testEngine(t)
			bay, err := eng.BayNew(BayNewOptions{Dock: "labs"})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(bay.Path, 0o755); err != nil {
				t.Fatal(err)
			}
			g := eng.Git.(*git.Mock)
			if c.fails {
				g.SetSaveError(errors.New("disk full"))
			}
			err = eng.BayClose("labs", bay.ID, c.force)
			if (err == nil) != c.closes {
				t.Fatalf("BayClose: %v", err)
			}
			if !c.closes {
				if !strings.Contains(err.Error(), "disk full") || !strings.Contains(err.Error(), "bay close "+bay.ID+" --force") {
					t.Errorf("the refusal is %q", err)
				}
				if n := len(g.RemovedWorktrees()); n != 0 {
					t.Errorf("%d worktrees removed", n)
				}
				m, _ := eng.LoadManifest()
				if m.FindDock("labs").FindBayByID(bay.ID) == nil {
					t.Error("the bay is gone from the record")
				}
				return
			}
			if n := len(g.Calls("SaveWorktree")); n != 1 {
				t.Errorf("saved %d times", n)
			}
			archive, err := manifest.LoadArchive(eng.archivePath)
			if err != nil {
				t.Fatal(err)
			}
			want := git.SavedRefs + bay.ID + "-1"
			if c.fails {
				want = ""
			}
			if got := archive.FindDock("labs").FindBayByID(bay.ID).Saved; got != want {
				t.Errorf("the archive has saved %q, want %q", got, want)
			}
		})
	}
}

func TestBayClose_DeletesPushedBranchOnForce(t *testing.T) {
	eng, _ := testEngine(t)

	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Branch: "fix/done"})
	if err != nil {
		t.Fatalf("BayNew: %v", err)
	}
	os.MkdirAll(bay.Path, 0o755)

	// Branch is pushed (default mock behavior).
	if err := eng.BayClose("labs", bay.ID, true); err != nil {
		t.Fatalf("BayClose --force: %v", err)
	}

	mockGit := eng.Git.(*git.Mock)
	if len(mockGit.DeletedBranches()) != 1 {
		t.Errorf("expected pushed branch to be deleted on force close; got %d deletions", len(mockGit.DeletedBranches()))
	}
}

func TestBayClose_NoBranchNoDelete(t *testing.T) {
	eng, _ := testEngine(t)

	// Bay with no branch (scratch/detached).
	_, err := eng.BayNew(BayNewOptions{Dock: "labs"})
	if err != nil {
		t.Fatalf("BayNew: %v", err)
	}

	if err := eng.BayClose("labs", "b1001", false); err != nil {
		t.Fatalf("BayClose: %v", err)
	}

	mockGit := eng.Git.(*git.Mock)
	if len(mockGit.DeletedBranches()) != 0 {
		t.Errorf("no branch to delete for scratch bay; got %v", mockGit.DeletedBranches())
	}
}

func TestBayClose_Dirty(t *testing.T) {
	eng, _ := testEngine(t)

	bay, err := eng.BayNew(BayNewOptions{Dock: "labs"})
	if err != nil {
		t.Fatalf("BayNew failed: %v", err)
	}

	// Create the bay directory so safety checks run
	os.MkdirAll(bay.Path, 0o755)

	// Make it dirty
	mockGit := eng.Git.(*git.Mock)
	mockGit.SetGlobalDirty(true)

	// Should refuse
	err = eng.BayClose("labs", "b1001", false)
	if err == nil {
		t.Error("expected error for dirty bay")
	}

	// Force should work
	err = eng.BayClose("labs", "b1001", true)
	if err != nil {
		t.Errorf("force close failed: %v", err)
	}
}

func TestBayClose_AllowsDirtyTreeMatchingRecoverableRef(t *testing.T) {
	eng, _ := testEngine(t)

	bay, err := eng.BayNew(BayNewOptions{Dock: "labs"})
	if err != nil {
		t.Fatalf("BayNew failed: %v", err)
	}
	os.MkdirAll(bay.Path, 0o755)

	mockGit := eng.Git.(*git.Mock)
	mockGit.SetDirty(bay.Path, true)
	mockGit.SetWorktreeMatchesRecoverableRef(bay.Path, "refs/bay/review-heads/github/123")

	if err := eng.BayClose("labs", "b1001", false); err != nil {
		t.Fatalf("BayClose should allow dirty tree matching recoverable ref: %v", err)
	}
	if removed := mockGit.RemovedWorktrees(); len(removed) != 1 {
		t.Fatalf("expected worktree removal, got %v", removed)
	} else if got := removed[0].Args[2]; got != "true" {
		t.Fatalf("RemoveWorktree force = %s, want true for verified dirty review tree", got)
	}
}

func TestBayClose_RefusesDirtyTreeWithoutRecoverableRef(t *testing.T) {
	eng, _ := testEngine(t)

	bay, err := eng.BayNew(BayNewOptions{Dock: "labs"})
	if err != nil {
		t.Fatalf("BayNew failed: %v", err)
	}
	os.MkdirAll(bay.Path, 0o755)

	mockGit := eng.Git.(*git.Mock)
	mockGit.SetDirty(bay.Path, true)

	err = eng.BayClose("labs", "b1001", false)
	if err == nil {
		t.Fatal("expected dirty tree without recoverable ref to be refused")
	}
	if removed := mockGit.RemovedWorktrees(); len(removed) != 0 {
		t.Fatalf("worktree should not be removed without recoverable ref: %v", removed)
	}
}

func TestBayCleanReview_DiscardsDirtyTreeMatchingRecoverableRef(t *testing.T) {
	eng, _ := testEngine(t)

	bay, err := eng.BayNew(BayNewOptions{Dock: "labs"})
	if err != nil {
		t.Fatalf("BayNew failed: %v", err)
	}
	os.MkdirAll(bay.Path, 0o755)

	mockGit := eng.Git.(*git.Mock)
	mockGit.SetDirty(bay.Path, true)
	mockGit.SetWorktreeMatchesRecoverableRef(bay.Path, "refs/bay/review-heads/github/123")

	ref, err := eng.BayCleanReview("labs", "b1001")
	if err != nil {
		t.Fatalf("BayCleanReview: %v", err)
	}
	if ref != "refs/bay/review-heads/github/123" {
		t.Fatalf("ref = %q, want review ref", ref)
	}
	if calls := mockGit.Calls("DiscardWorktreeChanges"); len(calls) != 1 {
		t.Fatalf("expected DiscardWorktreeChanges call, got %v", calls)
	}
}

func TestBayCleanReview_RefusesDirtyTreeWithoutRecoverableRef(t *testing.T) {
	eng, _ := testEngine(t)

	bay, err := eng.BayNew(BayNewOptions{Dock: "labs"})
	if err != nil {
		t.Fatalf("BayNew failed: %v", err)
	}
	os.MkdirAll(bay.Path, 0o755)

	mockGit := eng.Git.(*git.Mock)
	mockGit.SetDirty(bay.Path, true)

	_, err = eng.BayCleanReview("labs", "b1001")
	if err == nil {
		t.Fatal("expected BayCleanReview to refuse unverified dirty changes")
	}
	if calls := mockGit.Calls("DiscardWorktreeChanges"); len(calls) != 0 {
		t.Fatalf("should not discard unverified changes, got %v", calls)
	}
}

func TestBayTidy_DetachesAndDeletesLandedBranch(t *testing.T) {
	eng, _ := testEngine(t)

	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Branch: "fix/landed"})
	if err != nil {
		t.Fatalf("BayNew: %v", err)
	}
	// The worktree path must exist for the safety checks to run.
	os.MkdirAll(bay.Path, 0o755)

	mockGit := eng.Git.(*git.Mock)
	// Simulate the worktree sitting on the branch (pushed/landed: unpushed
	// defaults to false, so HasUnlandedCommits passes).
	mockGit.SetBranch(bay.Path, "fix/landed")

	res, err := eng.BayTidy("labs", bay.ID)
	if err != nil {
		t.Fatalf("BayTidy: %v", err)
	}
	if res.AlreadyDetached {
		t.Fatal("expected a real tidy, got AlreadyDetached")
	}
	if res.DefaultBranch != "main" {
		t.Errorf("DefaultBranch = %q, want main", res.DefaultBranch)
	}
	if res.DeletedBranch != "fix/landed" {
		t.Errorf("DeletedBranch = %q, want fix/landed", res.DeletedBranch)
	}

	// Detached at origin/<default>, not the local default branch.
	detaches := mockGit.Calls("CheckoutDetach")
	if len(detaches) != 1 {
		t.Fatalf("expected 1 CheckoutDetach, got %v", detaches)
	}
	if detaches[0].Args[0] != bay.Path || detaches[0].Args[1] != "origin/main" {
		t.Errorf("CheckoutDetach args = %v, want [%s origin/main]", detaches[0].Args, bay.Path)
	}

	// Local branch deleted.
	deleted := mockGit.DeletedBranches()
	if len(deleted) != 1 || deleted[0].Args[1] != "fix/landed" {
		t.Fatalf("expected branch fix/landed deleted, got %v", deleted)
	}

	// Branch metadata cleared so display and the next sync converge.
	m, _ := eng.LoadManifest()
	got := m.FindDock("labs").FindBayByID(bay.ID)
	if got.Worktree == nil || got.Worktree.Branch != "" {
		t.Errorf("Worktree.Branch = %q, want empty after tidy", got.Worktree.Branch)
	}
}

func TestBayTidy_ClearsAutoDescription(t *testing.T) {
	eng, dir := testEngine(t)
	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Branch: "fix/landed"})
	if err != nil {
		t.Fatalf("BayNew: %v", err)
	}
	os.MkdirAll(bay.Path, 0o755)
	eng.Git.(*git.Mock).SetBranch(bay.Path, "fix/landed")

	// Seed an auto-generated description, as the backstop would.
	mp := filepath.Join(dir, "manifest.json")
	m, _ := manifest.Load(mp)
	b := m.FindDock("labs").FindBayByID(bay.ID)
	b.Description = "Old merged task"
	b.DescriptionSource = manifest.DescriptionSourceAuto
	b.DescriptionSummarizedAt = 123
	b.DescriptionInputHash = "sha256:x"
	if err := manifesttest.Save(mp, m); err != nil {
		t.Fatal(err)
	}

	if _, err := eng.BayTidy("labs", bay.ID); err != nil {
		t.Fatalf("BayTidy: %v", err)
	}

	m2, _ := manifest.Load(mp)
	got := m2.FindDock("labs").FindBayByID(bay.ID)
	if got.Description != "" || got.DescriptionSource != "" || got.DescriptionSummarizedAt != 0 || got.DescriptionInputHash != "" {
		t.Errorf("auto description not cleared after tidy: desc=%q source=%q at=%d hash=%q",
			got.Description, got.DescriptionSource, got.DescriptionSummarizedAt, got.DescriptionInputHash)
	}
}

func TestBayTidy_PreservesUserDescription(t *testing.T) {
	eng, dir := testEngine(t)
	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Branch: "fix/landed"})
	if err != nil {
		t.Fatalf("BayNew: %v", err)
	}
	os.MkdirAll(bay.Path, 0o755)
	eng.Git.(*git.Mock).SetBranch(bay.Path, "fix/landed")

	mp := filepath.Join(dir, "manifest.json")
	m, _ := manifest.Load(mp)
	b := m.FindDock("labs").FindBayByID(bay.ID)
	b.Description = "My deliberate brief"
	b.DescriptionSource = manifest.DescriptionSourceUser
	if err := manifesttest.Save(mp, m); err != nil {
		t.Fatal(err)
	}

	if _, err := eng.BayTidy("labs", bay.ID); err != nil {
		t.Fatalf("BayTidy: %v", err)
	}

	m2, _ := manifest.Load(mp)
	got := m2.FindDock("labs").FindBayByID(bay.ID)
	if got.Description != "My deliberate brief" || got.DescriptionSource != manifest.DescriptionSourceUser {
		t.Errorf("user description should survive tidy: desc=%q source=%q", got.Description, got.DescriptionSource)
	}
}

func TestBayTidy_ClearsAutoDescriptionWhenAlreadyDetached(t *testing.T) {
	eng, dir := testEngine(t)
	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Branch: "fix/landed"})
	if err != nil {
		t.Fatalf("BayNew: %v", err)
	}
	os.MkdirAll(bay.Path, 0o755)
	// Detached HEAD (no branch) → tidy takes the AlreadyDetached path.
	eng.Git.(*git.Mock).SetBranch(bay.Path, "")

	mp := filepath.Join(dir, "manifest.json")
	m, _ := manifest.Load(mp)
	b := m.FindDock("labs").FindBayByID(bay.ID)
	b.Description = "Old merged task"
	b.DescriptionSource = manifest.DescriptionSourceAuto
	if err := manifesttest.Save(mp, m); err != nil {
		t.Fatal(err)
	}

	res, err := eng.BayTidy("labs", bay.ID)
	if err != nil {
		t.Fatalf("BayTidy: %v", err)
	}
	if !res.AlreadyDetached {
		t.Fatalf("expected AlreadyDetached path, got %+v", res)
	}

	m2, _ := manifest.Load(mp)
	got := m2.FindDock("labs").FindBayByID(bay.ID)
	if got.Description != "" || got.DescriptionSource != "" {
		t.Errorf("stale auto description not cleared on already-detached tidy: desc=%q source=%q",
			got.Description, got.DescriptionSource)
	}
}

func TestBayTidy_RefusesDirtyWorktree(t *testing.T) {
	eng, _ := testEngine(t)

	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Branch: "fix/dirty"})
	if err != nil {
		t.Fatalf("BayNew: %v", err)
	}
	os.MkdirAll(bay.Path, 0o755)

	mockGit := eng.Git.(*git.Mock)
	mockGit.SetBranch(bay.Path, "fix/dirty")
	mockGit.SetDirty(bay.Path, true)

	if _, err := eng.BayTidy("labs", bay.ID); err == nil {
		t.Fatal("expected BayTidy to refuse a dirty worktree")
	}
	if calls := mockGit.Calls("CheckoutDetach"); len(calls) != 0 {
		t.Errorf("should not detach a dirty worktree, got %v", calls)
	}
	if calls := mockGit.DeletedBranches(); len(calls) != 0 {
		t.Errorf("should not delete a branch when refusing, got %v", calls)
	}
}

func TestBayTidy_RefusesUnlandedCommits(t *testing.T) {
	eng, _ := testEngine(t)

	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Branch: "fix/unlanded"})
	if err != nil {
		t.Fatalf("BayNew: %v", err)
	}
	os.MkdirAll(bay.Path, 0o755)

	mockGit := eng.Git.(*git.Mock)
	mockGit.SetBranch(bay.Path, "fix/unlanded")
	mockGit.SetUnpushed(bay.Path, true) // no PR set → not landed

	if _, err := eng.BayTidy("labs", bay.ID); err == nil {
		t.Fatal("expected BayTidy to refuse unlanded commits")
	}
	if calls := mockGit.Calls("CheckoutDetach"); len(calls) != 0 {
		t.Errorf("should not detach with unlanded commits, got %v", calls)
	}
}

func TestBayTidy_PreservesBranchMetadataWhenDeleteFails(t *testing.T) {
	eng, _ := testEngine(t)

	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Branch: "fix/stuck"})
	if err != nil {
		t.Fatalf("BayNew: %v", err)
	}
	os.MkdirAll(bay.Path, 0o755)

	mockGit := eng.Git.(*git.Mock)
	mockGit.SetBranch(bay.Path, "fix/stuck")
	// The detach succeeds but the local-branch delete fails.
	m, _ := eng.LoadManifest()
	repoPath := config.ExpandPath(m.FindDock("labs").Path)
	mockGit.SetDeleteBranchErr(repoPath, true)

	res, err := eng.BayTidy("labs", bay.ID)
	if err != nil {
		t.Fatalf("BayTidy: detach should still succeed when only the delete fails: %v", err)
	}
	// The worktree detached...
	if len(mockGit.Calls("CheckoutDetach")) != 1 {
		t.Fatalf("expected the detach to proceed, got %v", mockGit.Calls("CheckoutDetach"))
	}
	// ...but we must not claim a deletion that failed.
	if res.DeletedBranch != "" {
		t.Errorf("DeletedBranch = %q, want empty when the delete failed", res.DeletedBranch)
	}
	// Branch metadata stays so SyncAll's detached-branch path can retry the
	// delete rather than orphaning a branch whose name we'd have forgotten.
	m2, _ := eng.LoadManifest()
	got := m2.FindDock("labs").FindBayByID(bay.ID)
	if got.Worktree == nil || got.Worktree.Branch != "fix/stuck" {
		t.Errorf("Worktree.Branch = %q, want fix/stuck preserved for sync retry", got.Worktree.Branch)
	}
}

func TestBayTidy_AlreadyDetachedIsNoop(t *testing.T) {
	eng, _ := testEngine(t)

	// Plain bay: created detached, live branch stays empty.
	bay, err := eng.BayNew(BayNewOptions{Dock: "labs"})
	if err != nil {
		t.Fatalf("BayNew: %v", err)
	}
	os.MkdirAll(bay.Path, 0o755)

	mockGit := eng.Git.(*git.Mock)
	res, err := eng.BayTidy("labs", bay.ID)
	if err != nil {
		t.Fatalf("BayTidy: %v", err)
	}
	if !res.AlreadyDetached {
		t.Error("expected AlreadyDetached for a detached worktree")
	}
	if calls := mockGit.Calls("CheckoutDetach"); len(calls) != 0 {
		t.Errorf("no-op tidy should not detach, got %v", calls)
	}
	if calls := mockGit.DeletedBranches(); len(calls) != 0 {
		t.Errorf("no-op tidy should not delete a branch, got %v", calls)
	}
}

func TestBayRename(t *testing.T) {
	eng, _ := testEngine(t)

	_, err := eng.BayNew(BayNewOptions{Dock: "labs"})
	if err != nil {
		t.Fatalf("BayNew failed: %v", err)
	}

	err = eng.BayRename("labs", "b1001", "my-bay")
	if err != nil {
		t.Fatalf("BayRename failed: %v", err)
	}

	// BayShow looks up by ID; the bay's ID is unchanged by rename.
	bay, _ := eng.BayShow("labs", "b1001")
	if bay.Name != "my-bay" {
		t.Errorf("name = %q, want my-bay", bay.Name)
	}
}

func TestBayDescribe(t *testing.T) {
	eng, _ := testEngine(t)

	_, err := eng.BayNew(BayNewOptions{Dock: "labs", Description: "initial description"})
	if err != nil {
		t.Fatalf("BayNew failed: %v", err)
	}
	bay, _ := eng.BayShow("labs", "b1001")
	if bay.Description != "initial description" {
		t.Errorf("initial description = %q, want %q", bay.Description, "initial description")
	}

	if err := eng.BayDescribe("labs", "b1001", "  login flow fixes  "); err != nil {
		t.Fatalf("BayDescribe failed: %v", err)
	}
	bay, _ = eng.BayShow("labs", "b1001")
	if bay.Description != "login flow fixes" {
		t.Errorf("description = %q, want trimmed %q", bay.Description, "login flow fixes")
	}

	if err := eng.BayDescribe("labs", "b1001", ""); err != nil {
		t.Fatalf("BayDescribe clear failed: %v", err)
	}
	bay, _ = eng.BayShow("labs", "b1001")
	if bay.Description != "" {
		t.Errorf("cleared description = %q, want empty", bay.Description)
	}

	// Accept a multi-line description (label + body).
	multi := "label line\n\nbody line one\nbody line two"
	if err := eng.BayDescribe("labs", "b1001", multi); err != nil {
		t.Fatalf("BayDescribe multi-line failed: %v", err)
	}
	bay, _ = eng.BayShow("labs", "b1001")
	if bay.Description != multi {
		t.Errorf("multi-line description = %q, want %q", bay.Description, multi)
	}

	// Reject tabs and carriage returns.
	if err := eng.BayDescribe("labs", "b1001", "has\ttab"); err == nil {
		t.Errorf("expected error for tab in description")
	}
	if err := eng.BayDescribe("labs", "b1001", "has\rcr"); err == nil {
		t.Errorf("expected error for carriage return in description")
	}

	// Reject first line over the first-line cap.
	longFirst := strings.Repeat("x", MaxDescriptionFirstLineLen+1)
	if err := eng.BayDescribe("labs", "b1001", longFirst); err == nil {
		t.Errorf("expected error for over-length first line")
	}

	// First line at cap is fine even if body pushes total size higher.
	okFirst := strings.Repeat("x", MaxDescriptionFirstLineLen)
	if err := eng.BayDescribe("labs", "b1001", okFirst+"\nbody"); err != nil {
		t.Errorf("first line at cap should be accepted: %v", err)
	}

	// Reject over-length total.
	tooLong := strings.Repeat("x", MaxDescriptionLen+1)
	if err := eng.BayDescribe("labs", "b1001", tooLong); err == nil {
		t.Errorf("expected error for over-length description")
	}
}

func TestDescriptionFirstLine(t *testing.T) {
	cases := []struct{ in, want string }{
		{"", ""},
		{"single line", "single line"},
		{"first\nbody", "first"},
		{"first\n\nbody line 1\nbody line 2", "first"},
		{"\nstarts with newline", ""},
	}
	for _, c := range cases {
		if got := DescriptionFirstLine(c.in); got != c.want {
			t.Errorf("DescriptionFirstLine(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestSurfaceAdd_NewLayoutGroup(t *testing.T) {
	eng, _ := testEngine(t)

	_, err := eng.BayNew(BayNewOptions{Dock: "labs"})
	if err != nil {
		t.Fatalf("BayNew failed: %v", err)
	}

	// Add a new surface with empty splitDir = new tmux window / layout group
	err = eng.SurfaceAdd(SurfaceAddOptions{DockName: "labs", BayName: "b1001", Type: manifest.SurfaceTypeShell, Name: "shell"})
	if err != nil {
		t.Fatalf("SurfaceAdd failed: %v", err)
	}

	bay, _ := eng.BayShow("labs", "b1001")
	if len(bay.Surfaces) != 2 {
		t.Fatalf("expected 2 surfaces, got %d", len(bay.Surfaces))
	}
	if bay.Surfaces[1].Type != manifest.SurfaceTypeShell {
		t.Errorf("surface type = %q, want shell", bay.Surfaces[1].Type)
	}
	// New layout group should be different from the first
	if bay.Surfaces[1].Tmux.LayoutGroup == bay.Surfaces[0].Tmux.LayoutGroup {
		t.Error("new surface should be in a different layout group")
	}
}

func TestSurfaceClose(t *testing.T) {
	eng, _ := testEngine(t)

	_, err := eng.BayNew(BayNewOptions{Dock: "labs"})
	if err != nil {
		t.Fatalf("BayNew failed: %v", err)
	}

	// Open second surface in new layout group
	eng.SurfaceAdd(SurfaceAddOptions{DockName: "labs", BayName: "b1001", Type: manifest.SurfaceTypeShell, Name: "shell"})

	// Close the second surface
	err = eng.SurfaceClose("labs", "b1001", "shell", false)
	if err != nil {
		t.Fatalf("SurfaceClose failed: %v", err)
	}

	bay, _ := eng.BayShow("labs", "b1001")
	if len(bay.Surfaces) != 1 {
		t.Errorf("expected 1 surface after close, got %d", len(bay.Surfaces))
	}
}

func TestSurfaceClose_LastSurfaceClosesBay(t *testing.T) {
	// Closing the last surface via sf close (non-force) schedules the
	// bay for auto-close after the grace window. Set the grace
	// to 0 so the very next sync finalizes.
	defer withZeroGrace()()
	eng, _ := testEngine(t)

	_, err := eng.BayNew(BayNewOptions{Dock: "labs"})
	if err != nil {
		t.Fatalf("BayNew: %v", err)
	}

	bay, _ := eng.BayShow("labs", "b1001")
	if len(bay.Surfaces) != 1 {
		t.Fatalf("expected 1 surface, got %d", len(bay.Surfaces))
	}
	surfaceName := bay.Surfaces[0].Name

	if err := eng.SurfaceClose("labs", "b1001", surfaceName, false); err != nil {
		t.Fatalf("SurfaceClose: %v", err)
	}

	// Grace is 0 → next sync finalizes the pending close.
	eng.SyncAll()

	_, err = eng.BayShow("labs", "b1001")
	if err == nil {
		t.Error("bay b1001 still exists after closing its last surface + sync")
	}
}

// withZeroGrace sets orphanGraceSeconds to 0 for the duration of a
// test and returns a cleanup func. Use with `defer withZeroGrace()()`.
func withZeroGrace() func() {
	prev := orphanGraceSeconds
	orphanGraceSeconds = 0
	return func() { orphanGraceSeconds = prev }
}

// Regression: SurfaceClose, BayClose, and DockClose must
// persist their manifest mutations BEFORE issuing any tmux kill, so that
// bay invoked from inside a pane being killed doesn't leave the manifest
// half-updated when tmux SIGHUPs the process. The hook on the mock fires
// at the start of every kill call; the assertion is that the manifest on
// disk already reflects the removal at that moment.

// runIn makes the engine run in the pane, as a close started from a shell in
// it does.
func runIn(t *testing.T, eng *Engine, paneID string) {
	t.Helper()
	pid, err := eng.Panes.ProcessOf(paneID)
	if err != nil {
		t.Fatal(err)
	}
	eng.ancestors = func() (map[int]bool, error) { return map[int]bool{pid: true}, nil }
}

// A surface close kills the pane before the surface leaves the record, so
// that a kill that tmux refuses changes nothing. A close that runs in the
// pane changes the record first, because the kill ends it.
func TestSurfaceClose_KillsBeforeTheRecordUnlessItRunsInThePane(t *testing.T) {
	for name, inside := range map[string]bool{"outside the pane": false, "inside the pane": true} {
		t.Run(name, func(t *testing.T) {
			eng, _ := testEngine(t)
			if _, err := eng.BayNew(BayNewOptions{Dock: "labs"}); err != nil {
				t.Fatalf("BayNew: %v", err)
			}
			if err := eng.SurfaceAdd(SurfaceAddOptions{DockName: "labs", BayName: "b1001", Type: manifest.SurfaceTypeShell, Name: "shell-2", SplitDir: "v"}); err != nil {
				t.Fatalf("SurfaceAdd: %v", err)
			}
			if inside {
				m, _ := eng.LoadManifest()
				runIn(t, eng, m.FindDock("labs").FindBayByID("b1001").FindSurface("shell-2").Tmux.PaneID)
			}
			mockTmux := mockOf(eng)
			kills := 0
			mockTmux.OnKill = func(method, target string) {
				kills++
				m, err := manifest.Load(eng.manifestPath)
				if err != nil {
					t.Errorf("loading manifest in kill hook: %v", err)
					return
				}
				recorded := m.FindDock("labs").FindBayByID("b1001").FindSurface("shell-2") != nil
				if recorded == inside {
					t.Errorf("at %s(%s) the surface is recorded: %v", method, target, recorded)
				}
			}
			if err := eng.SurfaceClose("labs", "b1001", "shell-2", false); err != nil {
				t.Fatalf("SurfaceClose: %v", err)
			}
			if kills != 1 {
				t.Errorf("%d kills, want 1", kills)
			}
		})
	}
}

// A bay close kills its windows after its worktree is removed and before the
// bay leaves the record. A close that runs in one of them changes the record
// first.
func TestBayClose_KillsBeforeTheRecordUnlessItRunsInAWindow(t *testing.T) {
	for name, inside := range map[string]bool{"outside the windows": false, "inside a window": true} {
		t.Run(name, func(t *testing.T) {
			eng, _ := testEngine(t)
			if _, err := eng.BayNew(BayNewOptions{Dock: "labs"}); err != nil {
				t.Fatalf("BayNew: %v", err)
			}
			if inside {
				m, _ := eng.LoadManifest()
				runIn(t, eng, m.FindDock("labs").FindBayByID("b1001").Surfaces[0].Tmux.PaneID)
			}
			mockTmux := mockOf(eng)
			mockGit := eng.Git.(*git.Mock)
			kills := 0
			mockTmux.OnKill = func(method, target string) {
				kills++
				m, err := manifest.Load(eng.manifestPath)
				if err != nil {
					t.Errorf("loading manifest in kill hook: %v", err)
					return
				}
				recorded := m.FindDock("labs").FindBayByID("b1001") != nil
				if recorded == inside {
					t.Errorf("at %s(%s) the bay is recorded: %v", method, target, recorded)
				}
				if len(mockGit.Calls("RemoveWorktree")) == 0 {
					t.Errorf("at %s(%s) the worktree is not removed", method, target)
				}
			}
			if err := eng.BayClose("labs", "b1001", true); err != nil {
				t.Fatalf("BayClose: %v", err)
			}
			if kills == 0 {
				t.Errorf("no kill")
			}
		})
	}
}

func TestDockClose_PersistsManifestBeforeKill(t *testing.T) {
	eng, _ := testEngine(t)
	if _, err := eng.BayNew(BayNewOptions{Dock: "labs"}); err != nil {
		t.Fatalf("BayNew: %v", err)
	}
	if _, err := eng.BayNew(BayNewOptions{Dock: "labs"}); err != nil {
		t.Fatalf("BayNew: %v", err)
	}

	mockTmux := mockOf(eng)
	mockTmux.OnKill = func(method, target string) {
		m, err := manifest.Load(eng.manifestPath)
		if err != nil {
			t.Errorf("loading manifest in kill hook: %v", err)
			return
		}
		// By the time any kill fires, the dock and both bays must
		// already be gone from the manifest.
		if m.FindDock("labs") != nil {
			t.Errorf("manifest still references dock 'labs' at the moment of %s(%s) — kill happened before manifest update", method, target)
		}
	}

	if err := eng.DockClose("labs", true); err != nil {
		t.Fatalf("DockClose: %v", err)
	}
}

// A dock close without force checks every bay before it closes any. One
// bay that would lose something refuses the close, and the other bays are
// left as they were.
func TestDockClose_NonForceRefusalClosesNothing(t *testing.T) {
	eng, _ := testEngine(t)
	if _, err := eng.BayNew(BayNewOptions{Dock: "labs"}); err != nil {
		t.Fatalf("BayNew b1001: %v", err)
	}
	if _, err := eng.BayNew(BayNewOptions{Dock: "labs"}); err != nil {
		t.Fatalf("BayNew b1002: %v", err)
	}
	pre, _ := eng.LoadManifest()
	b2 := pre.FindDock("labs").FindBayByID("b1002")
	if err := os.MkdirAll(b2.Path, 0o755); err != nil {
		t.Fatalf("mkdir b1002.Path: %v", err)
	}
	mockGit := eng.Git.(*git.Mock)
	mockGit.SetDirty(b2.Path, true)
	mockTmux := mockOf(eng)
	before := tmuxState(t, mockTmux, "labs")
	record := recordOf(t, eng)

	err := eng.DockClose("labs", false)
	var loss *LossRefusal
	if !errors.As(err, &loss) {
		t.Fatalf("DockClose: %v", err)
	}
	if now := recordOf(t, eng); now != record {
		t.Errorf("the record was %s, and after the close %s", record, now)
	}
	if after := tmuxState(t, mockTmux, "labs"); !slices.Equal(before, after) {
		t.Errorf("tmux had %v, and after the close %v", before, after)
	}
	if removed := mockGit.RemovedWorktrees(); len(removed) != 0 {
		t.Errorf("worktrees removed: %v", removed)
	}
}

// A close of several bays kills each bay's windows while that bay is still
// recorded, except the bay whose window this process runs in, which leaves
// the record first.
func TestBayCloseClean_KillsEachBayBeforeItLeavesTheRecord(t *testing.T) {
	eng, _ := testEngine(t)
	for range 2 {
		if _, err := eng.BayNew(BayNewOptions{Dock: "labs"}); err != nil {
			t.Fatalf("BayNew: %v", err)
		}
	}
	m, _ := eng.LoadManifest()
	windowOf := map[string]string{}
	for _, bay := range m.FindDock("labs").Bays {
		if len(bay.Surfaces) > 0 {
			windowOf[bay.Surfaces[0].Tmux.WindowID] = bay.ID
		}
	}
	runIn(t, eng, m.FindDock("labs").FindBayByID("b1002").Surfaces[0].Tmux.PaneID)

	mockTmux := mockOf(eng)
	killed := map[string]bool{}
	mockTmux.OnKill = func(method, target string) {
		bayID := windowOf[target]
		if bayID == "" {
			return
		}
		killed[bayID] = true
		m, err := manifest.Load(eng.manifestPath)
		if err != nil {
			t.Errorf("loading manifest in kill hook: %v", err)
			return
		}
		recorded := m.FindDock("labs").FindBayByID(bayID) != nil
		if want := bayID == "b1001"; recorded != want {
			t.Errorf("at %s(%s) %s is recorded: %v, want %v", method, target, bayID, recorded, want)
		}
	}

	closed, _, err := eng.BayCloseClean("labs", true, false)
	if err != nil {
		t.Fatalf("BayCloseClean: %v", err)
	}
	if len(closed) != 2 || !killed["b1001"] || !killed["b1002"] {
		t.Errorf("closed = %v, killed = %v, want both", closed, killed)
	}
}

func TestSurfaceAdd_Split(t *testing.T) {
	eng, _ := testEngine(t)

	_, err := eng.BayNew(BayNewOptions{Dock: "labs"})
	if err != nil {
		t.Fatalf("BayNew failed: %v", err)
	}

	err = eng.SurfaceAdd(SurfaceAddOptions{DockName: "labs", BayName: "b1001", Type: manifest.SurfaceTypeShell, Name: "shell", SplitDir: "h"})
	if err != nil {
		t.Fatalf("SurfaceAdd failed: %v", err)
	}

	bay, _ := eng.BayShow("labs", "b1001")
	if len(bay.Surfaces) != 2 {
		t.Fatalf("expected 2 surfaces, got %d", len(bay.Surfaces))
	}
	s := bay.Surfaces[1]
	if s.Type != manifest.SurfaceTypeShell {
		t.Errorf("surface type = %q, want shell", s.Type)
	}
	if s.Tmux.SplitDir != "h" {
		t.Errorf("split_dir = %q, want h", s.Tmux.SplitDir)
	}
	if s.Tmux.SplitFrom != bay.Surfaces[0].ID {
		t.Errorf("split_from = %d, want %d (first surface ID)", s.Tmux.SplitFrom, bay.Surfaces[0].ID)
	}
}

// --- GUI surface tests ---

func TestDockClose(t *testing.T) {
	eng, _ := testEngine(t)

	// Create two bays
	eng.BayNew(BayNewOptions{Dock: "labs"})
	eng.BayNew(BayNewOptions{Dock: "labs"})

	err := eng.DockClose("labs", false)
	if err != nil {
		t.Fatalf("DockClose failed: %v", err)
	}

	m, _ := eng.LoadManifest()
	dock := m.FindDock("labs")
	if dock != nil && len(dock.Bays) != 0 {
		t.Errorf("expected 0 bays, got %d", len(dock.Bays))
	}
}

func TestDockClose_RemovesPrepareLogs(t *testing.T) {
	eng, dir := testEngine(t)
	logDir := filepath.Join(dir, "logs", "labs", "2026-05-07")
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		t.Fatalf("mkdir log dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(logDir, "prepare.log"), []byte("log"), 0o644); err != nil {
		t.Fatalf("write log: %v", err)
	}

	if err := eng.DockClose("labs", true); err != nil {
		t.Fatalf("DockClose: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "logs", "labs")); !os.IsNotExist(err) {
		t.Fatalf("logs stat error = %v, want not exist", err)
	}
}

// TestDockClose_PropagatesManifestWriteError pins the fix from bucket B
// item 8: DockClose used to swallow errors from withManifest and
// config.Save. Now it propagates them. This test makes the manifest
// directory read-only so the lock file creation fails, then verifies
// the error surfaces.
func TestDockClose_PropagatesManifestWriteError(t *testing.T) {
	eng, _ := testEngine(t)
	// Dock "labs" starts with no bays, so closeBayState
	// loop is empty. The error comes from the RemoveDock withManifest.

	// Make the manifest directory non-writable so the lock file can't
	// be created.
	dir := filepath.Dir(eng.manifestPath)
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatalf("chmod: %v", err)
	}
	defer os.Chmod(dir, 0o755)

	err := eng.DockClose("labs", false)
	if err == nil {
		t.Fatal("expected error when manifest write fails, got nil")
	}
	if !strings.Contains(err.Error(), "removing dock from manifest") {
		t.Errorf("expected 'removing dock from manifest' in error, got: %v", err)
	}
}

func TestRecover(t *testing.T) {
	eng, _ := testEngine(t)

	// Create a bay
	bay, err := eng.BayNew(BayNewOptions{Dock: "labs"})
	if err != nil {
		t.Fatalf("BayNew failed: %v", err)
	}

	// Verify bay path exists (created by mock)
	os.MkdirAll(bay.Path, 0o755)

	// Simulate reboot by clearing tmux state
	mockTmux := mockOf(eng)
	mockTmux.Reset()

	// Recover
	results, err := eng.Recover()
	if err != nil {
		t.Fatalf("Recover failed: %v", err)
	}

	if len(results) == 0 {
		t.Error("expected recovery results")
	}

	// Verify session was recreated
	if !mockTmux.HasSessionCalled("labs") {
		t.Error("tmux session not recreated")
	}
}

// --- Regression tests for code review fixes ---

func TestSyncBayGitState_RenamesTmuxWindow(t *testing.T) {
	// Regression: when sync detects a branch change, the bay gets a
	// new abbreviated name and the tmux window should be renamed to match.
	// Use no explicit Name so NameOverridden=false and the auto-rename
	// fires (an explicit name pins NameOverridden=true and SyncAll skips
	// the rename, by design — see TestBayNew_ExplicitNameWithBranchKeepsExplicitName).
	eng, _ := testEngine(t)
	eng.BayNew(BayNewOptions{Dock: "labs"})

	// Simulate a branch change on disk (the worktree's actual current branch).
	mockGit := eng.Git.(*git.Mock)
	m, _ := eng.LoadManifest()
	bayPath := m.FindDock("labs").FindBayByID("b1001").Path
	os.MkdirAll(bayPath, 0o755)
	mockGit.SetBranch(bayPath, "feature/new-thing")

	mockTmux := mockOf(eng)
	mockTmux.Calls = nil
	eng.SyncAll()

	found := false
	for _, call := range mockTmux.Calls {
		if call.Method == "RenameWindow" {
			found = true
			break
		}
	}
	if !found {
		t.Error("expected RenameWindow call when sync picks up a branch change")
	}
}

func TestBayRename_TmuxWindowRenamed(t *testing.T) {
	// Regression: BayRename should rename tmux windows
	eng, _ := testEngine(t)

	eng.BayNew(BayNewOptions{Dock: "labs"})

	eng.BayRename("labs", "b1001", "renamed")

	mockTmux := mockOf(eng)
	found := false
	for _, call := range mockTmux.Calls {
		if call.Method == "RenameWindow" && len(call.Args) >= 2 && call.Args[1] == "b1001.renamed" {
			found = true
			break
		}
	}
	if !found {
		t.Error("expected RenameWindow call with compact new name")
	}
}

func TestAbbreviateBranch_Sanitizes(t *testing.T) {
	// Regression: abbreviateBranch could return names with invalid characters
	tests := []struct {
		input string
		valid bool // must match [a-zA-Z0-9_-]+
	}{
		{"feature/my.thing", true},
		{"feature/nested/path", true},
		{"fix/JIRA-123", true},
	}
	for _, tt := range tests {
		got := abbreviateBranch(tt.input)
		if err := ValidateName(got); err != nil {
			t.Errorf("abbreviateBranch(%q) = %q, invalid name: %v", tt.input, got, err)
		}
	}
}

func TestBayClose_DeletedWorktree(t *testing.T) {
	// Regression: safety checks failed on non-existent worktree paths
	eng, _ := testEngine(t)

	eng.BayNew(BayNewOptions{Dock: "labs"})
	// Don't create the directory — simulates externally deleted worktree

	// Should succeed without force since path doesn't exist
	err := eng.BayClose("labs", "b1001", false)
	if err != nil {
		t.Errorf("close of deleted worktree should succeed: %v", err)
	}
}

func TestDockNew_SavesConfig(t *testing.T) {
	// Regression: DockNew modified config in memory but didn't save to disk
	eng, dir := testEngine(t)
	eng.configPath = filepath.Join(dir, "config.toml")
	researchDir := makeCheckout(t, filepath.Join(dir, "repos", "research"))

	// Save initial config so there's a file to overwrite
	config.Save(eng.configPath, eng.Config)

	eng.DockNew("research", researchDir, "", "claude", "")

	// Verify dock in manifest
	m, _ := eng.LoadManifest()
	if m.FindDock("research") == nil {
		t.Error("new dock not persisted to manifest")
	}
}

func TestBayClose_UnpushedCheckError_Refuses(t *testing.T) {
	// Regression: BayClose silently ignored errors from HasUnpushedCommits,
	// allowing worktree removal without verifying push status.
	eng, _ := testEngine(t)

	bay, err := eng.BayNew(BayNewOptions{Dock: "labs"})
	if err != nil {
		t.Fatalf("BayNew failed: %v", err)
	}
	os.MkdirAll(bay.Path, 0o755)

	// When unpushed is true, it refuses.
	mockGit := eng.Git.(*git.Mock)
	mockGit.SetUnpushed(bay.Path, true)

	err = eng.BayClose("labs", "b1001", false)
	if err == nil {
		t.Error("expected error for unpushed commits")
	}
}

// windowHook calls made after it makes a window.
type windowHook struct {
	*tmux.Mock
	made func()
}

func (h windowHook) NewWindow(session, name, dir string) (string, error) {
	id, err := h.Mock.NewWindow(session, name, dir)
	h.made()
	return id, err
}

func TestBayNew_RollbackOnManifestFailure(t *testing.T) {
	// Regression: BayNew leaked worktrees/windows when manifest save failed.
	eng, dir := testEngine(t)

	// Create first bay successfully so manifest has dock state
	_, err := eng.BayNew(BayNewOptions{Dock: "labs"})
	if err != nil {
		t.Fatalf("first BayNew failed: %v", err)
	}

	badDir := filepath.Join(dir, "readonly")
	os.MkdirAll(badDir, 0o755)
	// Write the current manifest content there (so load succeeds)
	curData, _ := os.ReadFile(eng.manifestPath)
	badManifest := filepath.Join(badDir, "manifest.json")
	os.WriteFile(badManifest, curData, 0o444)
	defer os.Chmod(badDir, 0o755)

	eng.manifestPath = badManifest

	mockTmux := mockOf(eng)
	// The bay's number is written first. Make the dir read-only once the
	// window is made, so that the write that adds the bay fails.
	eng.Panes = panes.Tmux(windowHook{mockTmux, func() { os.Chmod(badDir, 0o555) }})
	callsBefore := len(mockTmux.Calls)

	_, err = eng.BayNew(BayNewOptions{Dock: "labs"})
	if err == nil {
		t.Fatal("expected error from BayNew with unwritable manifest dir")
	}

	// Verify KillWindow was called as part of rollback
	found := false
	for _, call := range mockTmux.Calls[callsBefore:] {
		if call.Method == "KillWindow" {
			found = true
			break
		}
	}
	if !found {
		t.Error("expected KillWindow call for rollback, but none found")
	}
}

func TestRecoverUsesPerSurfaceAgent(t *testing.T) {
	// Regression: recovery used dock default agent for all surfaces, ignoring
	// the surface's recorded Agent field.
	eng, _ := testEngine(t)

	// Create bay with codex agent override
	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Agent: "codex"})
	if err != nil {
		t.Fatalf("BayNew failed: %v", err)
	}
	os.MkdirAll(bay.Path, 0o755)

	// Verify the surface recorded "codex"
	m, _ := eng.LoadManifest()
	dock := m.FindDock("labs")
	storedBay := dock.FindBayByID("b1001")
	if storedBay.Surfaces[0].Agent == nil || *storedBay.Surfaces[0].Agent != "codex" {
		t.Fatalf("surface agent = %v, want codex", storedBay.Surfaces[0].Agent)
	}

	// Simulate reboot
	mockTmux := mockOf(eng)
	mockTmux.Reset()

	// Recover
	_, err = eng.Recover()
	if err != nil {
		t.Fatalf("Recover failed: %v", err)
	}

	// Verify the recovered surface was launched with "codex" not "claude"
	for _, call := range mockTmux.Calls {
		if call.Method == "SendKeys" && len(call.Args) >= 2 {
			if call.Args[1] == "codex" {
				return // correct agent launched
			}
			if call.Args[1] == "claude" {
				t.Error("recovery launched dock default agent 'claude' instead of surface's 'codex'")
				return
			}
		}
	}
}

func TestCmdSurfacePersistsCommand(t *testing.T) {
	// Regression: command surfaces had no Command field, recovery couldn't restore them.
	eng, _ := testEngine(t)

	eng.BayNew(BayNewOptions{Dock: "labs"})

	// Add a cmd surface in a new layout group
	eng.SurfaceAdd(SurfaceAddOptions{DockName: "labs", BayName: "b1001", Type: manifest.SurfaceTypeCmd, Name: "tail", Command: "tail -f /var/log/syslog"})

	bay, _ := eng.BayShow("labs", "b1001")
	if len(bay.Surfaces) < 2 {
		t.Fatal("expected 2 surfaces")
	}
	s := bay.Surfaces[1]
	if s.Type != manifest.SurfaceTypeCmd {
		t.Errorf("surface type = %q, want cmd", s.Type)
	}
	if s.Command == nil || *s.Command != "tail -f /var/log/syslog" {
		t.Errorf("surface command = %v, want 'tail -f /var/log/syslog'", s.Command)
	}
}

func TestSurfaceAddPersistsCommand(t *testing.T) {
	eng, _ := testEngine(t)
	eng.BayNew(BayNewOptions{Dock: "labs"})

	eng.SurfaceAdd(SurfaceAddOptions{DockName: "labs", BayName: "b1001", Type: manifest.SurfaceTypeCmd, Name: "watch", Command: "watch df -h", SplitDir: "h"})

	bay, _ := eng.BayShow("labs", "b1001")
	s := bay.Surfaces[1]
	if s.Command == nil || *s.Command != "watch df -h" {
		t.Errorf("surface command = %v, want 'watch df -h'", s.Command)
	}
}

func TestRecoverCmdSurface(t *testing.T) {
	// Regression: recovery fell back to plain shell for cmd surfaces.
	eng, _ := testEngine(t)

	eng.BayNew(BayNewOptions{Dock: "labs"})
	eng.SurfaceAdd(SurfaceAddOptions{DockName: "labs", BayName: "b1001", Type: manifest.SurfaceTypeCmd, Name: "htop", Command: "htop"})

	bay, _ := eng.BayShow("labs", "b1001")
	os.MkdirAll(bay.Path, 0o755)

	mockTmux := mockOf(eng)
	mockTmux.Reset()

	eng.Recover()

	// Verify "htop" was sent via SendKeys
	for _, call := range mockTmux.Calls {
		if call.Method == "SendKeys" && len(call.Args) >= 2 && call.Args[1] == "htop" {
			return // pass
		}
	}
	t.Error("expected SendKeys with 'htop' for cmd surface recovery")
}

func TestRecover_ReportsSurfaceLaunchErrors(t *testing.T) {
	eng, _ := testEngine(t)

	// Create a bay with a custom agent, then break it.
	eng.Config.Agents["broken"] = config.AgentConfig{Command: "broken-cmd"}
	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Agent: "broken"})
	if err != nil {
		t.Fatalf("BayNew failed: %v", err)
	}
	if err := os.MkdirAll(bay.Path, 0o755); err != nil {
		t.Fatalf("MkdirAll failed: %v", err)
	}

	// Clear the command so recovery fails.
	eng.Config.Agents["broken"] = config.AgentConfig{}

	mockTmux := mockOf(eng)
	mockTmux.Reset()

	if _, err := eng.Recover(); err == nil || !strings.Contains(err.Error(), `unknown agent "broken"`) {
		t.Fatalf("Recover error = %v, want unknown agent error", err)
	}
}

func TestRecoverReconcilesSurfacesInExistingWindow(t *testing.T) {
	// Regression: recovery skipped surface repair for existing windows.
	eng, _ := testEngine(t)

	eng.BayNew(BayNewOptions{Dock: "labs"})
	eng.SurfaceAdd(SurfaceAddOptions{DockName: "labs", BayName: "b1001", Type: manifest.SurfaceTypeShell, Name: "shell", SplitDir: "h"})

	bay, _ := eng.BayShow("labs", "b1001")
	os.MkdirAll(bay.Path, 0o755)

	// Manifest says 2 surfaces. Kill one pane in tmux so only 1 remains.
	mockTmux := mockOf(eng)
	// The window has 2 tmux panes (created by BayNew + SurfaceAdd split).
	winID := bay.Surfaces[0].Tmux.WindowID
	panes, _ := mockTmux.ListPanes(winID)
	if len(panes) < 2 {
		t.Fatalf("expected 2 tmux panes, got %d", len(panes))
	}
	mockTmux.KillPane(panes[1].ID)

	// Verify we now have 1 tmux pane
	panes, _ = mockTmux.ListPanes(winID)
	if len(panes) != 1 {
		t.Fatalf("expected 1 tmux pane after kill, got %d", len(panes))
	}

	// Recover — should recreate the missing pane
	eng.Recover()

	panes, _ = mockTmux.ListPanes(winID)
	if len(panes) != 2 {
		t.Errorf("expected 2 panes after recovery, got %d", len(panes))
	}
}

func TestRecover_UsesRecordedSplitParentAsSplitTarget(t *testing.T) {
	eng, _ := testEngine(t)

	if _, err := eng.BayNew(BayNewOptions{Dock: "labs", Shell: true}); err != nil {
		t.Fatalf("BayNew failed: %v", err)
	}
	if err := eng.SurfaceAdd(SurfaceAddOptions{DockName: "labs", BayName: "b1001", Type: manifest.SurfaceTypeShell, Name: "shell-2", SplitDir: "v"}); err != nil {
		t.Fatalf("SurfaceAdd shell-2 failed: %v", err)
	}

	bay, err := eng.BayShow("labs", "b1001")
	if err != nil {
		t.Fatalf("BayShow failed: %v", err)
	}
	mockTmux := mockOf(eng)
	mockTmux.SetCurrentPaneID(bay.Surfaces[1].Tmux.PaneID)
	if err := eng.SetLastFocused("labs", "b1001", bay.Surfaces[1].ID); err != nil {
		t.Fatalf("SetLastFocused failed: %v", err)
	}
	if err := eng.SurfaceAdd(SurfaceAddOptions{DockName: "labs", BayName: "b1001", Type: manifest.SurfaceTypeShell, Name: "shell-3", SplitDir: "h"}); err != nil {
		t.Fatalf("SurfaceAdd shell-3 failed: %v", err)
	}

	bay, err = eng.BayShow("labs", "b1001")
	if err != nil {
		t.Fatalf("BayShow failed: %v", err)
	}
	if err := os.MkdirAll(bay.Path, 0o755); err != nil {
		t.Fatalf("MkdirAll failed: %v", err)
	}

	mockTmux.Reset()

	if _, err := eng.Recover(); err != nil {
		t.Fatalf("Recover failed: %v", err)
	}

	bay, err = eng.BayShow("labs", "b1001")
	if err != nil {
		t.Fatalf("BayShow after recover failed: %v", err)
	}
	root := bay.FindSurface("shell")
	middle := bay.FindSurface("shell-2")
	if root == nil || root.Tmux == nil || middle == nil || middle.Tmux == nil {
		t.Fatalf("recovered surfaces missing tmux metadata: %#v", bay.Surfaces)
	}

	var splitTargets []string
	for _, call := range mockTmux.Calls {
		if call.Method == "SplitWindow" && len(call.Args) > 0 {
			splitTargets = append(splitTargets, call.Args[0])
		}
	}
	if len(splitTargets) < 2 {
		t.Fatalf("expected at least 2 SplitWindow calls during recovery, got %v", splitTargets)
	}
	if splitTargets[0] != root.Tmux.PaneID {
		t.Fatalf("first split target = %q, want %q", splitTargets[0], root.Tmux.PaneID)
	}
	if splitTargets[1] != middle.Tmux.PaneID {
		t.Fatalf("second split target = %q, want %q", splitTargets[1], middle.Tmux.PaneID)
	}
}

func TestBayNew_DuplicateDisplayName(t *testing.T) {
	eng, _ := testEngine(t)

	eng.BayNew(BayNewOptions{Dock: "labs", Name: "my-bay"})

	// Second bay with same name should fail
	_, err := eng.BayNew(BayNewOptions{Dock: "labs", Name: "my-bay"})
	if err == nil {
		t.Error("expected error for duplicate display name")
	}
}

// --- DockInit tests ---

func TestDockInit_AppendsAwarenessLine(t *testing.T) {
	eng, dir := testEngine(t)

	repoDir := filepath.Join(dir, "repos", "labs")
	eng.Config.Agents["claude"] = config.AgentConfig{
		Command:     "claude",
		ProjectFile: "CLAUDE.md",
	}

	// Create project file without bay awareness.
	projectFile := filepath.Join(repoDir, "CLAUDE.md")
	os.WriteFile(projectFile, []byte("# My Project\n"), 0o644)

	_, err := eng.DockInit("labs")
	if err != nil {
		t.Fatalf("DockInit: %v", err)
	}

	data, _ := os.ReadFile(projectFile)
	if !strings.Contains(string(data), "bay agent-guide") {
		t.Errorf("project file should mention bay agent-guide, got:\n%s", data)
	}
	// The awareness pointer must not ask agents to populate the
	// description — that's auto-populated now.
	if strings.Contains(string(data), "check the workspace description") {
		t.Errorf("awareness block should not ask agents to maintain the description, got:\n%s", data)
	}
}

func TestDockInit_IdempotentIfAlreadyPresent(t *testing.T) {
	eng, dir := testEngine(t)

	repoDir := filepath.Join(dir, "repos", "labs")
	eng.Config.Agents["claude"] = config.AgentConfig{
		Command:     "claude",
		ProjectFile: "CLAUDE.md",
	}

	projectFile := filepath.Join(repoDir, "CLAUDE.md")
	os.WriteFile(projectFile, []byte("# My Project\nRun bay agent-guide for commands.\n"), 0o644)

	_, err := eng.DockInit("labs")
	if err != nil {
		t.Fatalf("DockInit: %v", err)
	}

	// Should not double-append.
	data, _ := os.ReadFile(projectFile)
	if strings.Count(string(data), "bay agent-guide") != 1 {
		t.Errorf("bay awareness should appear exactly once, got:\n%s", data)
	}
}

func TestDockInit_WritesWorktreeDirAwareness(t *testing.T) {
	eng, dir := testEngine(t)

	if _, err := eng.DockInit("labs"); err != nil {
		t.Fatalf("DockInit: %v", err)
	}

	// Claude Code reads CLAUDE.md from ancestor directories, so this
	// one file covers every bay under the worktree dir.
	awareness := filepath.Join(dir, "repos", "labs-worktrees", "CLAUDE.md")
	data, err := os.ReadFile(awareness)
	if err != nil {
		t.Fatalf("worktree-dir CLAUDE.md should be created: %v", err)
	}
	if !strings.Contains(string(data), "bay agent-guide") {
		t.Errorf("worktree-dir CLAUDE.md should mention bay agent-guide, got:\n%s", data)
	}

	if _, err := eng.DockInit("labs"); err != nil {
		t.Fatalf("DockInit re-run: %v", err)
	}
	data, _ = os.ReadFile(awareness)
	if strings.Count(string(data), "bay agent-guide") != 1 {
		t.Errorf("bay awareness should appear exactly once after re-run, got:\n%s", data)
	}
}

func TestDockInit_SkipsNonGitCheckout(t *testing.T) {
	eng, dir := testEngine(t)

	repoDir := filepath.Join(dir, "repos", "labs")
	eng.Git.(*git.Mock).SetIsGitRepo(repoDir, false)

	// No repo → no worktree bays and no gitignore to gate on. DockInit
	// must succeed as a no-op, not fail on git commands.
	initialized, err := eng.DockInit("labs")
	if err != nil {
		t.Fatalf("DockInit on a non-git checkout should be a no-op, got: %v", err)
	}
	if initialized {
		t.Error("DockInit should report initialized=false for a non-git checkout")
	}

	if _, err := os.Stat(filepath.Join(dir, "repos", "labs-worktrees", "CLAUDE.md")); !os.IsNotExist(err) {
		t.Error("worktree-dir CLAUDE.md should not be created for a non-git checkout")
	}
	if _, err := os.Stat(filepath.Join(repoDir, "CLAUDE.local.md")); !os.IsNotExist(err) {
		t.Error("project file should not be created in a non-git checkout")
	}
}

func TestDockInit_ErrorsWithoutCheckoutPath(t *testing.T) {
	eng, dir := testEngine(t)

	// Hand-edited manifests can lack a checkout path; report it rather
	// than claiming success.
	manifesttest.Save(filepath.Join(dir, "manifest.json"), &manifest.Manifest{
		Version: manifest.CurrentVersion,
		Docks:   []manifest.Dock{{Name: "pathless", Bays: []manifest.Bay{}}},
	})

	if _, err := eng.DockInit("pathless"); err == nil {
		t.Fatal("DockInit should error for a dock with no checkout path")
	}
}

func TestDockInit_CreatesIgnoredProjectFileWithoutTouchingGitignore(t *testing.T) {
	eng, dir := testEngine(t)

	repoDir := filepath.Join(dir, "repos", "labs")
	eng.Config.Agents["claude"] = config.AgentConfig{
		Command:     "claude",
		ProjectFile: "CLAUDE.local.md",
	}

	if _, err := eng.DockInit("labs"); err != nil {
		t.Fatalf("DockInit: %v", err)
	}

	// The repo gitignores the file (mock default), so it's created…
	data, err := os.ReadFile(filepath.Join(repoDir, "CLAUDE.local.md"))
	if err != nil {
		t.Fatalf("gitignored project file should be created: %v", err)
	}
	if !strings.Contains(string(data), "bay agent-guide") {
		t.Errorf("project file should mention bay agent-guide, got:\n%s", data)
	}
	// …but .gitignore is never edited.
	if _, err := os.Stat(filepath.Join(repoDir, ".gitignore")); !os.IsNotExist(err) {
		t.Error(".gitignore should never be created or edited")
	}
}

func TestDockInit_SkipsUnignoredProjectFile(t *testing.T) {
	eng, dir := testEngine(t)
	eng.Git.(*git.Mock).SetGlobalIgnored(false)

	repoDir := filepath.Join(dir, "repos", "labs")
	eng.Config.Agents["claude"] = config.AgentConfig{
		Command:     "claude",
		ProjectFile: "CLAUDE.local.md",
	}

	if _, err := eng.DockInit("labs"); err != nil {
		t.Fatalf("DockInit: %v", err)
	}

	// Creating the file would leave untracked dirt in the checkout.
	if _, err := os.Stat(filepath.Join(repoDir, "CLAUDE.local.md")); !os.IsNotExist(err) {
		t.Error("unignored project file should not be created")
	}
	if _, err := os.Stat(filepath.Join(repoDir, ".gitignore")); !os.IsNotExist(err) {
		t.Error(".gitignore should never be created or edited")
	}
	// Bays still get awareness via the worktree dir.
	data, _ := os.ReadFile(filepath.Join(dir, "repos", "labs-worktrees", "CLAUDE.md"))
	if !strings.Contains(string(data), "bay agent-guide") {
		t.Error("worktree-dir awareness should be written regardless of gitignore state")
	}
}

func TestDockInit_LeavesUnignoredExistingFileAlone(t *testing.T) {
	eng, dir := testEngine(t)
	eng.Git.(*git.Mock).SetGlobalIgnored(false)

	repoDir := filepath.Join(dir, "repos", "labs")
	eng.Config.Agents["claude"] = config.AgentConfig{
		Command:     "claude",
		ProjectFile: "CLAUDE.local.md",
	}

	projectFile := filepath.Join(repoDir, "CLAUDE.local.md")
	os.WriteFile(projectFile, []byte("# My Project\n"), 0o644)

	if _, err := eng.DockInit("labs"); err != nil {
		t.Fatalf("DockInit: %v", err)
	}

	// Appending would show as a modification if the file is tracked.
	data, _ := os.ReadFile(projectFile)
	if string(data) != "# My Project\n" {
		t.Errorf("unignored pre-existing file should be untouched, got:\n%s", data)
	}
}

func TestDockInit_DoesNotCreateWorktreeinclude(t *testing.T) {
	eng, dir := testEngine(t)

	if _, err := eng.DockInit("labs"); err != nil {
		t.Fatalf("DockInit: %v", err)
	}

	// .worktreeinclude is user opt-in; dock init must not scaffold it.
	if _, err := os.Stat(filepath.Join(dir, "repos", "labs", ".worktreeinclude")); !os.IsNotExist(err) {
		t.Error(".worktreeinclude should not be auto-created")
	}
}

func TestDockInit_SkipsWorktreeincludeIfExists(t *testing.T) {
	eng, dir := testEngine(t)

	repoDir := filepath.Join(dir, "repos", "labs")
	wtInclude := filepath.Join(repoDir, ".worktreeinclude")
	os.WriteFile(wtInclude, []byte(".env\n"), 0o644)

	_, err := eng.DockInit("labs")
	if err != nil {
		t.Fatalf("DockInit: %v", err)
	}

	// Existing content should be preserved.
	data, _ := os.ReadFile(wtInclude)
	if !strings.Contains(string(data), ".env") {
		t.Error("existing .worktreeinclude content should be preserved")
	}
}

func TestDockInit_UnknownDock(t *testing.T) {
	eng, _ := testEngine(t)

	_, err := eng.DockInit("nonexistent")
	if err == nil {
		t.Error("expected error for unknown dock")
	}
}

func TestDockSync_CopiesToAllWorktrees(t *testing.T) {
	eng, _ := testEngine(t)

	m, _ := eng.LoadManifest()
	dock := m.FindDock("labs")
	repoPath := dock.Path
	wtDir := dock.EffectiveWorktreeDir()

	// Two worktree-shaped dirs under the worktree parent — DockSync scans
	// the parent and syncs every subdir reporting as a git repo.
	os.MkdirAll(filepath.Join(wtDir, "b1001"), 0o755)
	os.MkdirAll(filepath.Join(wtDir, "b1002"), 0o755)

	// Source file + matching pattern.
	os.WriteFile(filepath.Join(repoPath, ".worktreeinclude"), []byte("*.env\n"), 0o644)
	os.WriteFile(filepath.Join(repoPath, "local.env"), []byte("SECRET=1\n"), 0o644)

	mockGit := eng.Git.(*git.Mock)
	mockGit.SetExcludeMatches(repoPath, ".worktreeinclude", nil, []string{"local.env"})

	count, err := eng.DockSync("labs")
	if err != nil {
		t.Fatalf("DockSync: %v", err)
	}
	if count != 2 {
		t.Errorf("count = %d, want 2", count)
	}

	for _, bay := range []string{"b1001", "b1002"} {
		data, err := os.ReadFile(filepath.Join(wtDir, bay, "local.env"))
		if err != nil {
			t.Errorf("%s/local.env not copied: %v", bay, err)
			continue
		}
		if string(data) != "SECRET=1\n" {
			t.Errorf("%s/local.env content = %q", bay, data)
		}
	}

	// Validation/expansion must happen once across the whole sync, not
	// once per worktree — this is the contract DockSync relies on to
	// avoid an N-fold git-subprocess fan-out.
	if calls := mockGit.Calls("ExpandExcludes"); len(calls) != 1 {
		t.Errorf("ExpandExcludes called %d times, want 1 (validate-once)", len(calls))
	}
}

func TestBayClose_CleansEmptyWorktreeDir(t *testing.T) {
	eng, dir := testEngine(t)

	// Create a real worktree parent directory to simulate the filesystem
	m, _ := eng.LoadManifest()
	dock := m.FindDock("labs")
	wtDir := dock.EffectiveWorktreeDir()
	bayDir := filepath.Join(wtDir, "b1001")
	os.MkdirAll(bayDir, 0o755)

	eng.BayNew(BayNewOptions{Dock: "labs"})
	eng.BayClose("labs", "b1001", true)

	// The worktree parent dir should be removed if empty
	if _, err := os.Stat(wtDir); err == nil {
		// Check if it's empty — os.Remove would have succeeded
		entries, _ := os.ReadDir(wtDir)
		if len(entries) == 0 {
			t.Error("empty worktree parent dir should have been removed")
		}
		// If non-empty, that's fine — other worktrees may exist
	}
	// If stat fails (not found), cleanup worked
	_ = dir
}

func TestList_UsesDockDefaultAgentForShellBay(t *testing.T) {
	eng, _ := testEngine(t)

	_, err := eng.BayNew(BayNewOptions{Dock: "labs", Shell: true})
	if err != nil {
		t.Fatalf("BayNew failed: %v", err)
	}

	docks, err := eng.List()
	if err != nil {
		t.Fatalf("List failed: %v", err)
	}

	if len(docks) != 1 || len(docks[0].Bays) != 1 {
		t.Fatalf("unexpected dock/bay count: %#v", docks)
	}
	if docks[0].Bays[0].DefaultAgent != "claude" {
		t.Errorf("default_agent = %q, want dock default claude", docks[0].Bays[0].DefaultAgent)
	}
}

func TestList_MarksBellWindobayWaiting(t *testing.T) {
	eng, _ := testEngine(t)

	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Agent: "codex"})
	if err != nil {
		t.Fatalf("BayNew failed: %v", err)
	}
	mockTmux := mockOf(eng)
	if err := mockTmux.SetWindowOption(bay.Surfaces[0].Tmux.WindowID, "@bay-bell", "1"); err != nil {
		t.Fatalf("SetWindowOption: %v", err)
	}

	docks, err := eng.List()
	if err != nil {
		t.Fatalf("List failed: %v", err)
	}

	if len(docks) != 1 || len(docks[0].Bays) != 1 {
		t.Fatalf("unexpected dock/bay count: %#v", docks)
	}
	if !docks[0].Bays[0].Waiting {
		t.Fatalf("bay should be waiting from bell flag: %#v", docks[0].Bays[0])
	}
}

func TestList_PreservesBayAgentOverride(t *testing.T) {
	// Verify that creating a bay with a non-default agent
	// shows that agent in the List output.
	eng, _ := testEngine(t)

	_, err := eng.BayNew(BayNewOptions{Dock: "labs", Agent: "codex"})
	if err != nil {
		t.Fatalf("BayNew failed: %v", err)
	}

	docks, err := eng.List()
	if err != nil {
		t.Fatalf("List failed: %v", err)
	}

	if len(docks) != 1 || len(docks[0].Bays) != 1 {
		t.Fatalf("unexpected dock/bay count: %#v", docks)
	}
	bay := docks[0].Bays[0]
	// The surface should record the codex agent
	foundCodex := false
	for _, s := range bay.Surfaces {
		if s.Agent == "codex" {
			foundCodex = true
		}
	}
	if !foundCodex {
		t.Errorf("expected to find codex agent in surfaces, got: %#v", bay.Surfaces)
	}
}

func TestBayClose_KeepsNonEmptyWorktreeDir(t *testing.T) {
	eng, _ := testEngine(t)

	// Create two bays
	eng.BayNew(BayNewOptions{Dock: "labs"})
	eng.BayNew(BayNewOptions{Dock: "labs"})

	// Create the worktree parent dir with a subdirectory to simulate b1002 still there.
	m, _ := eng.LoadManifest()
	dock := m.FindDock("labs")
	wtDir := dock.EffectiveWorktreeDir()
	os.MkdirAll(filepath.Join(wtDir, "b1002"), 0o755)

	// Close b1001; parent dir should remain because b1002 dir exists.
	eng.BayClose("labs", "b1001", true)

	if _, err := os.Stat(wtDir); err != nil {
		t.Error("worktree parent dir should still exist (b1002 is there)")
	}
}

func TestPlaceholder_CleanedOnBayNew(t *testing.T) {
	// When a session is created, it gets a placeholder window.
	// Creating a bay should clean it up.
	eng, _ := testEngine(t)

	bay, err := eng.BayNew(BayNewOptions{Dock: "labs"})
	if err != nil {
		t.Fatalf("BayNew failed: %v", err)
	}

	mockTmux := mockOf(eng)
	windows, _ := mockTmux.ListWindows("labs")

	// Should have exactly 1 window (the bay), no placeholder
	for _, w := range windows {
		val, _ := mockTmux.GetWindowOption(w.ID, panes.PlaceholderMarker)
		if val == "1" {
			t.Errorf("placeholder window %q should have been cleaned up", w.Name)
		}
	}
	_ = bay
}

func TestHome_CreatedOnLastBayClose(t *testing.T) {
	// Closing the last non-home bay should leave a home shell instead
	// of the legacy placeholder.
	eng, _ := testEngine(t)

	eng.BayNew(BayNewOptions{Dock: "labs"})

	err := eng.BayClose("labs", "b1001", true)
	if err != nil {
		t.Fatalf("BayClose failed: %v", err)
	}

	mockTmux := mockOf(eng)

	// Session should still exist
	has, _ := mockTmux.HasSession("labs")
	if !has {
		t.Fatal("session should still exist (home keeps it alive)")
	}

	m, err := eng.LoadManifest()
	if err != nil {
		t.Fatalf("LoadManifest: %v", err)
	}
	dock := m.FindDock("labs")
	if dock == nil {
		t.Fatal("missing labs dock")
	}
	home := dock.FindBayByID(manifest.HomeBayID)
	if home == nil || len(home.Surfaces) != 1 {
		t.Fatalf("home = %+v, want one shell surface", home)
	}

	// Should not have a placeholder window.
	windows, _ := mockTmux.ListWindows("labs")
	for _, w := range windows {
		val, _ := mockTmux.GetWindowOption(w.ID, panes.PlaceholderMarker)
		if val == "1" {
			t.Fatalf("placeholder window %q should not remain after home creation", w.Name)
		}
	}
}

func TestPlaceholder_NotCleanedIfUsed(t *testing.T) {
	// If the user has typed in the placeholder, it should not be cleaned up.
	eng, dir := testEngine(t)
	researchDir := makeCheckout(t, filepath.Join(dir, "repos", "research"))

	// Manually create session with placeholder (simulating DockNew)
	eng.DockNew("research", researchDir, "", "claude", "")

	mockTmux := mockOf(eng)

	// Find the placeholder pane and simulate user interaction
	windows, _ := mockTmux.ListWindows("research")
	for _, w := range windows {
		val, _ := mockTmux.GetWindowOption(w.ID, panes.PlaceholderMarker)
		if val == "1" {
			panes, _ := mockTmux.ListPanes(w.ID)
			if len(panes) > 0 {
				mockTmux.SetPaneCursorY(panes[0].ID, 5) // user has been typing
			}
		}
	}

	// Create a bay — should NOT clean the used placeholder
	eng.BayNew(BayNewOptions{Dock: "research"})

	windows, _ = mockTmux.ListWindows("research")
	foundUsedPlaceholder := false
	for _, w := range windows {
		val, _ := mockTmux.GetWindowOption(w.ID, panes.PlaceholderMarker)
		if val == "1" {
			foundUsedPlaceholder = true
		}
	}
	if !foundUsedPlaceholder {
		t.Error("used placeholder should not have been cleaned up")
	}
}

func TestPlaceholder_CleanedOnRecovery(t *testing.T) {
	eng, _ := testEngine(t)

	bay, _ := eng.BayNew(BayNewOptions{Dock: "labs"})
	os.MkdirAll(bay.Path, 0o755)

	mockTmux := mockOf(eng)
	mockTmux.Reset()

	// Recovery creates session (with placeholder), then bay windows,
	// then cleans placeholders
	eng.Recover()

	windows, _ := mockTmux.ListWindows("labs")
	for _, w := range windows {
		val, _ := mockTmux.GetWindowOption(w.ID, panes.PlaceholderMarker)
		if val == "1" {
			t.Error("placeholder should be cleaned after recovery")
		}
	}
}

// --- syncBayGitState tests ---

func TestSetLastFocused(t *testing.T) {
	eng, _ := testEngine(t)

	created, err := eng.BayNew(BayNewOptions{Dock: "labs", Shell: true})
	if err != nil {
		t.Fatalf("BayNew: %v", err)
	}
	eng.SurfaceAdd(SurfaceAddOptions{DockName: "labs", BayName: created.ID, Type: manifest.SurfaceTypeShell, Name: "shell-2", SplitDir: "v"})
	bay, _ := eng.BayShow("labs", created.ID)

	// Set last focused to second surface.
	err = eng.SetLastFocused("labs", created.ID, bay.Surfaces[1].ID)
	if err != nil {
		t.Fatalf("SetLastFocused: %v", err)
	}

	bay, _ = eng.BayShow("labs", created.ID)
	if bay.LastFocused != bay.Surfaces[1].ID {
		t.Errorf("LastFocused = %d, want %d", bay.LastFocused, bay.Surfaces[1].ID)
	}
}

func TestSyncBayGitState_UpdatesBranch(t *testing.T) {
	eng, _ := testEngine(t)

	// No explicit Name -> Name starts empty, so SyncAll's branch-based
	// rename can fire.
	// so SyncAll's branch-based rename can fire.
	bay, err := eng.BayNew(BayNewOptions{Dock: "labs"})
	if err != nil {
		t.Fatalf("BayNew failed: %v", err)
	}
	os.MkdirAll(bay.Path, 0o755)

	// Set mock branch
	mockGit := eng.Git.(*git.Mock)
	mockGit.SetBranch(bay.Path, "feature/sync-test")

	// SyncAll should pick up the branch
	eng.SyncAll()

	// SyncAll fills Name from the abbreviated branch; ID is unchanged.
	bay, _ = eng.BayShow("labs", bay.ID)
	if bay.Name != "sync-test" {
		t.Errorf("Name = %q, want sync-test", bay.Name)
	}
	if bay.Worktree == nil || bay.Worktree.Branch != "feature/sync-test" {
		t.Errorf("branch = %v, want feature/sync-test", bay.Worktree)
	}
}

func TestSyncBayGitState_BranchChangeUpdatesNameAndStatus(t *testing.T) {
	eng, _ := testEngine(t)

	// No explicit Name -> Name starts empty, so SyncAll's branch-based
	// rename can fire.
	// so SyncAll's branch-based rename can fire.
	bay, err := eng.BayNew(BayNewOptions{Dock: "labs"})
	if err != nil {
		t.Fatalf("BayNew failed: %v", err)
	}
	os.MkdirAll(bay.Path, 0o755)

	mockGit := eng.Git.(*git.Mock)
	mockGit.SetBranch(bay.Path, "feature/my-feature")

	eng.SyncAll()

	bay, _ = eng.BayShow("labs", bay.ID)
	if bay.Name != "my-feature" {
		t.Errorf("name = %q, want my-feature", bay.Name)
	}
}

func TestBayUpdate_BranchCollisionGetsUniqueName(t *testing.T) {
	eng, _ := testEngine(t)

	if _, err := eng.BayNew(BayNewOptions{Dock: "labs", Name: "existing", Shell: true}); err != nil {
		t.Fatalf("seed bay: %v", err)
	}
	// No explicit Name on the target -> Name starts empty, so
	// the branch update can rename it.
	target, err := eng.BayNew(BayNewOptions{Dock: "labs", Shell: true})
	if err != nil {
		t.Fatalf("target bay: %v", err)
	}

	branch := "feature/existing"
	if err := eng.BayUpdate("labs", target.ID, &branch, nil); err != nil {
		t.Fatalf("BayUpdate: %v", err)
	}

	bay, err := eng.BayShow("labs", target.ID)
	if err != nil {
		t.Fatalf("BayShow: %v", err)
	}
	if bay.Name != "existing-2" {
		t.Fatalf("name = %q, want existing-2", bay.Name)
	}
}

func TestSyncBayGitState_BranchCollisionGetsUniqueName(t *testing.T) {
	eng, _ := testEngine(t)

	if _, err := eng.BayNew(BayNewOptions{Dock: "labs", Name: "existing", Shell: true}); err != nil {
		t.Fatalf("seed bay: %v", err)
	}
	// No explicit Name on the target -> Name starts empty, so SyncAll's
	// branch-rename can fire.
	bay, err := eng.BayNew(BayNewOptions{Dock: "labs"})
	if err != nil {
		t.Fatalf("BayNew failed: %v", err)
	}
	if err := os.MkdirAll(bay.Path, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}

	mockGit := eng.Git.(*git.Mock)
	mockGit.SetBranch(bay.Path, "feature/existing")

	eng.SyncAll()

	bay, err = eng.BayShow("labs", bay.ID)
	if err != nil {
		t.Fatalf("BayShow: %v", err)
	}
	if bay.Name != "existing-2" {
		t.Fatalf("name = %q, want existing-2", bay.Name)
	}
}

func TestSyncBayGitState_DetachKeepsName(t *testing.T) {
	// Sticky-once-set: after a Name has been filled from a branch, detaching
	// the branch leaves the Name in place. Live branch state is shown via
	// right-status; the tab label is meant to be stable.
	eng, _ := testEngine(t)

	bay, err := eng.BayNew(BayNewOptions{Dock: "labs"})
	if err != nil {
		t.Fatalf("BayNew failed: %v", err)
	}
	os.MkdirAll(bay.Path, 0o755)

	// First sync: branch picked up; placeholder name gets replaced.
	mockGit := eng.Git.(*git.Mock)
	mockGit.SetBranch(bay.Path, "feature/existing")
	eng.SyncAll()

	bay, _ = eng.BayShow("labs", bay.ID)
	if bay == nil || bay.Name != "existing" {
		t.Fatalf("bay should be renamed to 'existing'; got Name=%q", bay.Name)
	}

	// Detach the branch.
	mockGit.SetBranch(bay.Path, "")
	eng.SyncAll()

	// Name is sticky — still "existing" — but branch metadata is cleared.
	bay, _ = eng.BayShow("labs", bay.ID)
	if bay == nil || bay.Name != "existing" {
		t.Fatalf("bay name should remain 'existing' after detach (sticky); got Name=%q", bay.Name)
	}
	if bay.Worktree.Branch != "" {
		t.Errorf("branch = %q, want empty after detach", bay.Worktree.Branch)
	}
}

func TestSyncBayGitState_NameOverriddenNotChanged(t *testing.T) {
	eng, _ := testEngine(t)

	bay, err := eng.BayNew(BayNewOptions{Dock: "labs"})
	if err != nil {
		t.Fatalf("BayNew failed: %v", err)
	}
	os.MkdirAll(bay.Path, 0o755)

	// Manually rename to set NameOverridden
	eng.BayRename("labs", "b1001", "custom-name")

	// Now set a git branch
	mockGit := eng.Git.(*git.Mock)
	mockGit.SetBranch(bay.Path, "feature/something-else")

	eng.SyncAll()

	bay, _ = eng.BayShow("labs", bay.ID)
	if bay.Name != "custom-name" {
		t.Errorf("name = %q, want custom-name (sticky should prevent change)", bay.Name)
	}
	// Branch should still be updated even if name is overridden
	if bay.Worktree.Branch != "feature/something-else" {
		t.Errorf("branch = %q, want feature/something-else", bay.Worktree.Branch)
	}
}

func TestCurrentContext(t *testing.T) {
	eng, _ := testEngine(t)

	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Shell: true})
	if err != nil {
		t.Fatalf("BayNew failed: %v", err)
	}
	os.MkdirAll(bay.Path, 0o755)
	if err := eng.SurfaceAdd(SurfaceAddOptions{DockName: "labs", BayName: "b1001", Type: manifest.SurfaceTypeAgent, Name: "agent", Agent: "codex", SplitDir: "v"}); err != nil {
		t.Fatalf("SurfaceAdd failed: %v", err)
	}
	bay, err = eng.BayShow("labs", "b1001")
	if err != nil {
		t.Fatalf("BayShow failed: %v", err)
	}

	if err := os.Chdir(bay.Path); err != nil {
		t.Fatalf("Chdir failed: %v", err)
	}
	t.Cleanup(func() {
		_ = os.Chdir("/")
	})

	mockTmux := mockOf(eng)
	mockTmux.SetCurrentSession("labs")
	mockTmux.SetCurrentWindowID(bay.Surfaces[0].Tmux.WindowID)
	mockTmux.SetCurrentPaneID(bay.Surfaces[1].Tmux.PaneID)

	ctx, err := eng.CurrentContext()
	if err != nil {
		t.Fatalf("CurrentContext failed: %v", err)
	}
	if ctx.Dock != "labs" || ctx.BayID != bay.ID {
		t.Fatalf("unexpected context: %#v", ctx)
	}
	if ctx.Surface != "agent" {
		t.Fatalf("surface = %q, want agent", ctx.Surface)
	}
	if ctx.SurfaceID != bay.Surfaces[1].ID {
		t.Fatalf("surface_id = %d, want %d", ctx.SurfaceID, bay.Surfaces[1].ID)
	}
}

func TestCurrentContext_OutsideTmuxStillResolvesDockAndBay(t *testing.T) {
	eng, _ := testEngine(t)

	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Shell: true})
	if err != nil {
		t.Fatalf("BayNew failed: %v", err)
	}
	if err := os.MkdirAll(bay.Path, 0o755); err != nil {
		t.Fatalf("MkdirAll failed: %v", err)
	}
	if err := os.Chdir(bay.Path); err != nil {
		t.Fatalf("Chdir failed: %v", err)
	}
	t.Cleanup(func() {
		_ = os.Chdir("/")
	})

	ctx, err := eng.CurrentContext()
	if err != nil {
		t.Fatalf("CurrentContext failed: %v", err)
	}
	if ctx.Dock != "labs" || ctx.BayID != bay.ID {
		t.Fatalf("unexpected context: %#v", ctx)
	}
	if ctx.Surface != "" || ctx.SurfaceID != 0 {
		t.Fatalf("surface should be empty outside tmux: %#v", ctx)
	}
}

// --- syncSurfaceTmuxState tests ---

func TestSyncAll_RemovesStaleSurfaces(t *testing.T) {
	// In the new model, syncSurfaceTmuxState REMOVES stale surfaces
	// whose tmux windows no longer exist.
	eng, _ := testEngine(t)

	_, err := eng.BayNew(BayNewOptions{Dock: "labs"})
	if err != nil {
		t.Fatalf("BayNew failed: %v", err)
	}

	// Add a second surface in a new layout group
	eng.SurfaceAdd(SurfaceAddOptions{DockName: "labs", BayName: "b1001", Type: manifest.SurfaceTypeShell, Name: "shell"})
	bay, _ := eng.BayShow("labs", "b1001")
	if len(bay.Surfaces) != 2 {
		t.Fatalf("expected 2 surfaces, got %d", len(bay.Surfaces))
	}

	// Kill the second surface's tmux window (simulating user closing it externally)
	mockTmux := mockOf(eng)
	mockTmux.KillWindow(bay.Surfaces[1].Tmux.WindowID)

	// SyncAll should remove the stale surface
	eng.SyncAll()

	bay, _ = eng.BayShow("labs", "b1001")
	if len(bay.Surfaces) != 1 {
		t.Errorf("expected 1 surface after sync (stale removed), got %d", len(bay.Surfaces))
	}
}

func TestList_AutoClosesOrphanAfterWindowKill(t *testing.T) {
	// Externally killing a bay's last tmux window schedules it
	// for auto-close (PendingCloseAt). With the grace window set to
	// 0, the next sync finalizes it; the first sync schedules and
	// the second one would normally finalize, but with grace=0 the
	// first pass already schedules-and-finalizes via List's SyncAll
	// call. Test at the effective-behavior level: after a sync,
	// no orphan remains.
	defer withZeroGrace()()
	eng, _ := testEngine(t)

	bay, err := eng.BayNew(BayNewOptions{Dock: "labs"})
	if err != nil {
		t.Fatalf("BayNew failed: %v", err)
	}
	os.MkdirAll(bay.Path, 0o755)

	// Kill the bay's tmux window
	mockTmux := mockOf(eng)
	mockTmux.KillWindow(bay.Surfaces[0].Tmux.WindowID)

	docks, err := eng.List()
	if err != nil {
		t.Fatalf("List failed: %v", err)
	}
	if len(docks) != 1 || len(docks[0].Bays) != 0 {
		t.Fatalf("expected orphan bay to be auto-closed, got: %#v", docks)
	}
}

func TestSyncAll_RemovesDeadPaneSurface(t *testing.T) {
	// When a tmux pane is killed, its surface should be removed
	// even if the window still exists.
	eng, _ := testEngine(t)

	_, err := eng.BayNew(BayNewOptions{Dock: "labs"})
	if err != nil {
		t.Fatalf("BayNew failed: %v", err)
	}

	// Add a split pane in the same layout group
	eng.SurfaceAdd(SurfaceAddOptions{DockName: "labs", BayName: "b1001", Type: manifest.SurfaceTypeShell, Name: "shell", SplitDir: "h"})
	bay, _ := eng.BayShow("labs", "b1001")
	if len(bay.Surfaces) != 2 {
		t.Fatalf("expected 2 surfaces, got %d", len(bay.Surfaces))
	}

	// Kill one tmux pane (not the window)
	mockTmux := mockOf(eng)
	winID := bay.Surfaces[0].Tmux.WindowID
	panes, _ := mockTmux.ListPanes(winID)
	if len(panes) < 2 {
		t.Fatalf("expected 2 tmux panes, got %d", len(panes))
	}
	mockTmux.KillPane(panes[1].ID)

	eng.SyncAll()

	bay, _ = eng.BayShow("labs", "b1001")
	if len(bay.Surfaces) != 1 {
		t.Errorf("expected 1 surface after killing pane, got %d", len(bay.Surfaces))
	}
}

// TestSyncAll_PreservesSurfacesWhenSessionDead verifies that SyncAll
// does NOT strip surfaces when the dock's tmux session is gone. If
// the session is dead (reboot, manual kill-server), the surfaces are
// needed for `bay recover` to know what to recreate. Stripping them
// leaves the bays with surfaces=0 and recover reports "nothing
// to recover."
func TestSyncAll_PreservesSurfacesWhenSessionDead(t *testing.T) {
	eng, _ := testEngine(t)

	_, err := eng.BayNew(BayNewOptions{Dock: "labs"})
	if err != nil {
		t.Fatalf("BayNew: %v", err)
	}

	// Verify the bay has a surface.
	bay, _ := eng.BayShow("labs", "b1001")
	if len(bay.Surfaces) != 1 {
		t.Fatalf("expected 1 surface, got %d", len(bay.Surfaces))
	}

	// Kill the tmux session — simulates reboot or manual kill.
	mockTmux := mockOf(eng)
	mockTmux.KillSession("labs")

	// SyncAll should NOT remove the surfaces — the session is dead,
	// and recovery needs the surface records to recreate them.
	eng.SyncAll()

	bay, _ = eng.BayShow("labs", "b1001")
	if len(bay.Surfaces) != 1 {
		t.Errorf("SyncAll stripped surfaces when session was dead; got %d surfaces, want 1 (preserved for recovery)", len(bay.Surfaces))
	}
}

// --- Orphan auto-close on sync-detected strip ---

// When sync strips the last surface of a clean+pushed bay,
// the bay should be auto-closed (after the grace window).
// Without this, tmux-native pane kills leave zero-surface orphan
// bays lingering in the manifest forever.
func TestSyncAll_AutoClosesOrphanedCleanBay(t *testing.T) {
	defer withZeroGrace()()
	eng, _ := testEngine(t)

	bay, err := eng.BayNew(BayNewOptions{Dock: "labs"})
	if err != nil {
		t.Fatalf("BayNew: %v", err)
	}
	// Worktree path must exist for BayClose's safety checks.
	os.MkdirAll(bay.Path, 0o755)

	// Kill the sole pane externally (simulates Ctrl-B x, etc.).
	mockTmux := mockOf(eng)
	if len(bay.Surfaces) == 0 || bay.Surfaces[0].Tmux == nil {
		t.Fatalf("expected 1 surface with tmux info, got %+v", bay.Surfaces)
	}
	mockTmux.KillPane(bay.Surfaces[0].Tmux.PaneID)

	eng.SyncAll()

	// Bay should be gone from the manifest entirely.
	m, _ := eng.LoadManifest()
	dock := m.FindDock("labs")
	if dock == nil {
		t.Fatal("dock missing after SyncAll")
	}
	if dock.FindBay(bay.Name) != nil {
		t.Errorf("expected orphan bay %q to be auto-closed, still present with %d surfaces", bay.Name, len(dock.FindBay(bay.Name).Surfaces))
	}
}

// Dirty orphans must NOT be auto-closed — user may have
// uncommitted work in the worktree. BayClose's gate refuses; the
// finalize path then clears PendingCloseAt so we don't retry on
// every sync, leaving a permanent orphan for manual handling.
func TestSyncAll_KeepsOrphanedDirtyBay(t *testing.T) {
	defer withZeroGrace()()
	eng, _ := testEngine(t)

	bay, err := eng.BayNew(BayNewOptions{Dock: "labs"})
	if err != nil {
		t.Fatalf("BayNew: %v", err)
	}
	os.MkdirAll(bay.Path, 0o755)

	mockGit := eng.Git.(*git.Mock)
	mockGit.SetDirty(bay.Path, true)

	mockTmux := mockOf(eng)
	mockTmux.KillPane(bay.Surfaces[0].Tmux.PaneID)

	eng.SyncAll()

	m, _ := eng.LoadManifest()
	got := m.FindDock("labs").FindBayByID(bay.ID)
	if got == nil {
		t.Fatalf("dirty orphan bay %q was auto-closed; expected it to persist", bay.Name)
	}
	if len(got.Surfaces) != 0 {
		t.Errorf("expected 0 surfaces (stripped), got %d", len(got.Surfaces))
	}
	if got.PendingCloseAt != 0 {
		t.Errorf("expected PendingCloseAt cleared after gate refusal, got %d", got.PendingCloseAt)
	}
	// The refused close is recorded, until the bay has a window again.
	if got.CloseBlocked == nil {
		t.Fatal("the refused close was not recorded")
	}
	if err := eng.SurfaceAdd(SurfaceAddOptions{DockName: "labs", BayName: bay.ID, Type: manifest.SurfaceTypeShell}); err != nil {
		t.Fatal(err)
	}
	if got, _ := eng.BayShow("labs", bay.ID); got.CloseBlocked != nil {
		t.Errorf("the reason is still recorded: %+v", got.CloseBlocked)
	}
}

// Unpushed commits are the other BayClose gate — orphan must
// persist and PendingCloseAt must be cleared so we don't keep
// retrying.
func TestSyncAll_KeepsOrphanedUnpushedBay(t *testing.T) {
	defer withZeroGrace()()
	eng, _ := testEngine(t)

	bay, err := eng.BayNew(BayNewOptions{Dock: "labs"})
	if err != nil {
		t.Fatalf("BayNew: %v", err)
	}
	os.MkdirAll(bay.Path, 0o755)

	mockGit := eng.Git.(*git.Mock)
	mockGit.SetUnpushed(bay.Path, true)

	mockTmux := mockOf(eng)
	mockTmux.KillPane(bay.Surfaces[0].Tmux.PaneID)

	eng.SyncAll()

	m, _ := eng.LoadManifest()
	got := m.FindDock("labs").FindBayByID(bay.ID)
	if got == nil {
		t.Fatalf("unpushed orphan bay %q was auto-closed; expected it to persist", bay.Name)
	}
	if got.PendingCloseAt != 0 {
		t.Errorf("expected PendingCloseAt cleared after gate refusal, got %d", got.PendingCloseAt)
	}
}

// Stripping a non-last surface should not trigger auto-close.
// Only surfaces-went-to-zero fires the cascade.
func TestSyncAll_DoesNotAutoCloseBayWithSurvivingSurfaces(t *testing.T) {
	eng, _ := testEngine(t)

	bay, err := eng.BayNew(BayNewOptions{Dock: "labs"})
	if err != nil {
		t.Fatalf("BayNew: %v", err)
	}
	os.MkdirAll(bay.Path, 0o755)
	// Add a second surface so killing one doesn't empty the bay.
	if err := eng.SurfaceAdd(SurfaceAddOptions{DockName: "labs", BayName: "b1001", Type: manifest.SurfaceTypeShell, Name: "shell", SplitDir: "h"}); err != nil {
		t.Fatalf("SurfaceAdd: %v", err)
	}
	bay, _ = eng.BayShow("labs", "b1001")
	if len(bay.Surfaces) != 2 {
		t.Fatalf("expected 2 surfaces, got %d", len(bay.Surfaces))
	}

	// Kill only the second pane.
	mockTmux := mockOf(eng)
	mockTmux.KillPane(bay.Surfaces[1].Tmux.PaneID)

	eng.SyncAll()

	bay, _ = eng.BayShow("labs", "b1001")
	if bay == nil {
		t.Fatal("bay disappeared; expected it to persist with 1 surface")
	}
	if len(bay.Surfaces) != 1 {
		t.Errorf("expected 1 surviving surface, got %d", len(bay.Surfaces))
	}
}

// Surface re-added during the grace window cancels the pending close —
// PendingCloseAt is cleared and the bay stays.
func TestSyncAll_SurfaceAddCancelsPendingClose(t *testing.T) {
	eng, _ := testEngine(t)

	bay, err := eng.BayNew(BayNewOptions{Dock: "labs"})
	if err != nil {
		t.Fatalf("BayNew: %v", err)
	}
	os.MkdirAll(bay.Path, 0o755)

	// Kill the sole pane; next sync schedules pending close (not
	// finalized because grace is the default 60s).
	mockTmux := mockOf(eng)
	mockTmux.KillPane(bay.Surfaces[0].Tmux.PaneID)
	eng.SyncAll()

	// Verify PendingCloseAt is set.
	m, _ := eng.LoadManifest()
	got := m.FindDock("labs").FindBayByID(bay.ID)
	if got == nil || got.PendingCloseAt == 0 {
		t.Fatalf("expected PendingCloseAt to be set, got %+v", got)
	}

	// User re-adds a surface (rescues the bay).
	if err := eng.SurfaceAdd(SurfaceAddOptions{DockName: "labs", BayName: bay.ID, Type: manifest.SurfaceTypeShell, Name: "saved"}); err != nil {
		t.Fatalf("SurfaceAdd: %v", err)
	}

	// PendingCloseAt should be cleared immediately (SurfaceAdd does it).
	m, _ = eng.LoadManifest()
	got = m.FindDock("labs").FindBayByID(bay.ID)
	if got.PendingCloseAt != 0 {
		t.Errorf("expected PendingCloseAt to be cleared after SurfaceAdd, got %d", got.PendingCloseAt)
	}

	// Even if we drop grace to 0 and sync again, the bay stays.
	orphanGraceSeconds = 0
	defer func() { orphanGraceSeconds = 60 }()
	eng.SyncAll()
	m, _ = eng.LoadManifest()
	if m.FindDock("labs").FindBayByID(bay.ID) == nil {
		t.Error("rescued bay disappeared on next sync")
	}
}

// Grace window not yet expired → sync does NOT finalize.
func TestSyncAll_PendingCloseRespectsGraceWindow(t *testing.T) {
	eng, _ := testEngine(t)

	bay, err := eng.BayNew(BayNewOptions{Dock: "labs"})
	if err != nil {
		t.Fatalf("BayNew: %v", err)
	}
	os.MkdirAll(bay.Path, 0o755)

	// Kill the pane → next sync schedules pending close with a
	// 60s grace. Bay must still be present after sync.
	mockTmux := mockOf(eng)
	mockTmux.KillPane(bay.Surfaces[0].Tmux.PaneID)
	eng.SyncAll()

	m, _ := eng.LoadManifest()
	got := m.FindDock("labs").FindBayByID(bay.ID)
	if got == nil {
		t.Fatal("bay was closed during grace window; expected it to persist")
	}
	if got.PendingCloseAt == 0 {
		t.Error("expected PendingCloseAt to be set")
	}
	if len(got.Surfaces) != 0 {
		t.Errorf("expected surfaces stripped, got %d", len(got.Surfaces))
	}
}

// sf close --force on the last surface closes the bay
// immediately (no grace period for explicit force).
func TestSurfaceClose_ForceOnLastSurfaceClosesImmediately(t *testing.T) {
	eng, _ := testEngine(t)

	_, err := eng.BayNew(BayNewOptions{Dock: "labs"})
	if err != nil {
		t.Fatalf("BayNew: %v", err)
	}
	bay, _ := eng.BayShow("labs", "b1001")
	surfaceName := bay.Surfaces[0].Name

	if err := eng.SurfaceClose("labs", "b1001", surfaceName, true); err != nil {
		t.Fatalf("SurfaceClose --force: %v", err)
	}

	if _, err := eng.BayShow("labs", "b1001"); err == nil {
		t.Error("bay still exists after force-close; expected immediate teardown")
	}
}

// --- ResolveSelf with symlinked CWD ---

// On macOS the user's CWD often differs from a stored bay path by a
// symlink (e.g. /var → /private/var, /tmp → /private/tmp). String equality
// would miss the match; ResolveSelf must canonicalize both sides via
// EvalSymlinks before comparing.
func TestResolveSelf_SymlinkedPath(t *testing.T) {
	eng, dir := testEngine(t)

	realBay := filepath.Join(dir, "real-bay")
	if err := os.MkdirAll(realBay, 0o755); err != nil {
		t.Fatalf("mkdir realBay: %v", err)
	}
	linkBay := filepath.Join(dir, "linked-bay")
	if err := os.Symlink(realBay, linkBay); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	// Inject a bay whose stored path is the symlink form.
	m, _ := eng.LoadManifest()
	m.Docks[0].Bays = []manifest.Bay{
		{Name: "linked", Path: linkBay},
	}
	if err := manifesttest.Save(eng.manifestPath, m); err != nil {
		t.Fatalf("save manifest: %v", err)
	}

	// Chdir into the *real* path. Without symlink normalization the
	// string compare against linkBay would miss.
	origDir, _ := os.Getwd()
	if err := os.Chdir(realBay); err != nil {
		t.Fatalf("chdir: %v", err)
	}
	defer os.Chdir(origDir)

	dockName, bayName, err := eng.ResolveSelf()
	if err != nil {
		t.Fatalf("ResolveSelf: %v", err)
	}
	if dockName != "labs" || bayName != "b1" {
		t.Errorf("ResolveSelf = (%q, %q), want (labs, b1)", dockName, bayName)
	}
}

// --- ResolveSelf with tmux window ID fallback ---

func TestResolveSelf_TmuxWindowIDFallback(t *testing.T) {
	eng, _ := testEngine(t)

	bay, err := eng.BayNew(BayNewOptions{Dock: "labs"})
	if err != nil {
		t.Fatalf("BayNew failed: %v", err)
	}

	// Set current tmux window ID to match the bay's surface
	mockTmux := mockOf(eng)
	winID := bay.Surfaces[0].Tmux.WindowID
	mockTmux.SetCurrentWindowID(winID)

	// Change CWD to something that does NOT match any bay path
	origDir, _ := os.Getwd()
	tmpDir := t.TempDir()
	os.Chdir(tmpDir)
	defer os.Chdir(origDir)

	dockName, bayName, err := eng.ResolveSelf()
	if err != nil {
		t.Fatalf("ResolveSelf failed: %v", err)
	}
	if dockName != "labs" {
		t.Errorf("dock = %q, want labs", dockName)
	}
	if bayName != bay.ID {
		t.Errorf("bayName = %q, want %s", bayName, bay.ID)
	}
}

// --- ResolveByWindowID tests ---

func TestResolveByWindowID_Found(t *testing.T) {
	eng, _ := testEngine(t)

	bay, err := eng.BayNew(BayNewOptions{Dock: "labs"})
	if err != nil {
		t.Fatalf("BayNew failed: %v", err)
	}

	winID := bay.Surfaces[0].Tmux.WindowID
	dockName, bayName, foundBay, err := eng.ResolveByWindowID(winID)
	if err != nil {
		t.Fatalf("ResolveByWindowID failed: %v", err)
	}
	if dockName != "labs" {
		t.Errorf("dock = %q, want labs", dockName)
	}
	if bayName != bay.ID {
		t.Errorf("bayName = %q, want %s", bayName, bay.ID)
	}
	if foundBay == nil {
		t.Error("returned bay is nil")
	}
}

func TestResolveByWindowID_NotFound(t *testing.T) {
	eng, _ := testEngine(t)

	_, _, _, err := eng.ResolveByWindowID("@999")
	if err == nil {
		t.Error("expected error for non-existent window ID")
	}
	if !strings.Contains(err.Error(), "no bay found") {
		t.Errorf("error = %q, want 'no bay found' message", err)
	}
}

// --- BayCloseClean tests ---

func TestBayCloseClean_ClosesCleanBays(t *testing.T) {
	eng, _ := testEngine(t)

	eng.BayNew(BayNewOptions{Dock: "labs"})
	eng.BayNew(BayNewOptions{Dock: "labs"})

	// Both bays are clean (new, no changes) — both should close.
	closed, skipped, err := eng.BayCloseClean("labs", true, false)
	if err != nil {
		t.Fatalf("BayCloseClean failed: %v", err)
	}

	if len(closed) != 2 {
		t.Errorf("expected 2 closed, got %d: %v", len(closed), closed)
	}
	if len(skipped) != 0 {
		t.Errorf("expected 0 skipped, got %d: %v", len(skipped), skipped)
	}

	m, _ := eng.LoadManifest()
	dock := m.FindDock("labs")
	if dock.FindBayByID("b1001") != nil {
		t.Error("b1001 should be closed")
	}
	if dock.FindBayByID("b1002") != nil {
		t.Error("b1002 should be closed")
	}
}

func TestBayCloseClean_SkipsDirtyBays(t *testing.T) {
	eng, _ := testEngine(t)

	eng.BayNew(BayNewOptions{Dock: "labs"})
	eng.BayNew(BayNewOptions{Dock: "labs"})

	// Make b1001 dirty via mock. The directory must exist on disk for
	// closeBayState to run the dirty check at all.
	m, _ := eng.LoadManifest()
	b1Path := m.FindDock("labs").FindBayByID("b1001").Path
	os.MkdirAll(b1Path, 0o755)
	mockGit := eng.Git.(*git.Mock)
	mockGit.SetDirty(b1Path, true)

	closed, skipped, err := eng.BayCloseClean("labs", false, false)
	if err != nil {
		t.Fatalf("BayCloseClean failed: %v", err)
	}

	// b1002 is clean -> closed; b1001 is dirty -> skipped.
	if len(closed) != 1 {
		t.Errorf("expected 1 closed, got %d: %v", len(closed), closed)
	}
	if len(skipped) != 1 {
		t.Errorf("expected 1 skipped, got %d: %v", len(skipped), skipped)
	}

	m, _ = eng.LoadManifest()
	dock := m.FindDock("labs")
	if dock.FindBayByID("b1001") == nil {
		t.Error("b1001 (dirty) should still exist")
	}
	if dock.FindBayByID("b1002") != nil {
		t.Error("b1002 (clean) should be closed")
	}
}

func TestBayCloseDone_ClosesMergedPRHead(t *testing.T) {
	eng, _ := testEngine(t)

	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Branch: "fix/squash"})
	if err != nil {
		t.Fatalf("BayNew: %v", err)
	}
	os.MkdirAll(bay.Path, 0o755)

	if err := eng.withManifest(func(m *manifest.Manifest) error {
		got := m.FindDock("labs").FindBayByID(bay.ID)
		got.Worktree.PR = "123"
		return nil
	}); err != nil {
		t.Fatalf("set PR: %v", err)
	}

	mockGit := eng.Git.(*git.Mock)
	mockGit.SetUnpushed(bay.Path, true)
	mockGit.SetLocalHeadInMergedPR(bay.Path, "123", true)

	closed, skipped, err := eng.BayCloseDone("labs", false, false)
	if err != nil {
		t.Fatalf("BayCloseDone failed: %v", err)
	}
	if len(skipped) != 0 {
		t.Fatalf("expected no skipped bays, got %v", skipped)
	}
	if len(closed) != 1 {
		t.Fatalf("expected 1 closed bay, got %v", closed)
	}

	m, _ := eng.LoadManifest()
	if got := m.FindDock("labs").FindBayByID(bay.ID); got != nil {
		t.Fatalf("bay should be closed, still present: %#v", got)
	}
}

func TestBayCloseClean_SkipsExcludedBay(t *testing.T) {
	eng, _ := testEngine(t)

	eng.BayNew(BayNewOptions{Dock: "labs"})
	eng.BayNew(BayNewOptions{Dock: "labs"})
	eng.BayNew(BayNewOptions{Dock: "labs"})

	// All clean, but exclude b1002 (simulating "self").
	closed, _, err := eng.BayCloseClean("labs", true, false, "b1002")
	if err != nil {
		t.Fatalf("BayCloseClean failed: %v", err)
	}

	if len(closed) != 2 {
		t.Errorf("expected 2 closed, got %d: %v", len(closed), closed)
	}

	m, _ := eng.LoadManifest()
	dock := m.FindDock("labs")
	if dock.FindBayByID("b1001") != nil {
		t.Error("b1001 should be closed")
	}
	if dock.FindBayByID("b1002") == nil {
		t.Error("b1002 (excluded) should still exist")
	}
	if dock.FindBayByID("b1003") != nil {
		t.Error("b1003 should be closed")
	}
}

// --- BayNew with --branch ---

func TestBayNew_WithBranch(t *testing.T) {
	eng, _ := testEngine(t)

	// No explicit Name → bay derives one from the branch.
	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Branch: "feature/new-branch"})
	if err != nil {
		t.Fatalf("BayNew with branch failed: %v", err)
	}

	// Verify git.CreateBranch was called
	mockGit := eng.Git.(*git.Mock)
	calls := mockGit.Calls("CreateBranch")
	if len(calls) != 1 {
		t.Fatalf("expected 1 CreateBranch call, got %d", len(calls))
	}
	if calls[0].Args[1] != "feature/new-branch" {
		t.Errorf("CreateBranch branch = %q, want feature/new-branch", calls[0].Args[1])
	}

	// Verify bay has branch and abbreviated name
	if bay.Worktree == nil || bay.Worktree.Branch != "feature/new-branch" {
		t.Errorf("branch = %v, want feature/new-branch", bay.Worktree)
	}
	if bay.Name != "new-branch" {
		t.Errorf("name = %q, want new-branch (abbreviated)", bay.Name)
	}
}

// TestBayNew_ExplicitNameWithBranchKeepsExplicitName verifies that when
// the user passes BOTH an explicit name and --branch, the explicit
// name wins and is NOT overwritten by the branch-derived name. The
// previous behavior silently overwrote the user's choice — this test
// pins the fix.
func TestBayNew_ExplicitNameWithBranchKeepsExplicitName(t *testing.T) {
	eng, _ := testEngine(t)

	bay, err := eng.BayNew(BayNewOptions{
		Dock:   "labs",
		Name:   "auth-fix",
		Branch: "feature/some-other-name",
	})
	if err != nil {
		t.Fatalf("BayNew: %v", err)
	}
	if bay.Name != "auth-fix" {
		t.Errorf("bay.Name = %q, want auth-fix (explicit name should not be overwritten by branch-derived name)", bay.Name)
	}
	if bay.Worktree == nil || bay.Worktree.Branch != "feature/some-other-name" {
		t.Errorf("branch wasn't set; bay.Worktree = %+v", bay.Worktree)
	}
	// Name is non-empty (explicitly set), so future syncs leave it alone —
	// sticky-once-set semantics replace the old NameOverridden flag.
}

// TestBayNew_ExplicitNameAlsoBlocksBranchSyncRename verifies that an
// explicitly-set Name prevents the background SyncAll loop from
// auto-renaming the bay later when it detects a branch change.
// Sticky-once-set: any non-empty Name (user-set or otherwise) blocks
// further automatic renames.
func TestBayNew_ExplicitNameAlsoBlocksBranchSyncRename(t *testing.T) {
	eng, _ := testEngine(t)

	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Name: "my-name"})
	if err != nil {
		t.Fatalf("BayNew: %v", err)
	}

	// Simulate the user checking out a branch outside bay's view, then
	// SyncAll detecting it. The post-rename block in SyncAll respects
	// NameOverridden, so the bay name should stay "my-name".
	mockGit := eng.Git.(*git.Mock)
	mockGit.SetBranch(bay.Path, "feature/different-name")
	if err := os.MkdirAll(bay.Path, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	eng.SyncAll()

	post, _ := eng.LoadManifest()
	updated := post.FindDock("labs").FindBay("my-name")
	if updated == nil {
		t.Fatal("bay 'my-name' missing after SyncAll; was it renamed?")
	}
	if updated.Worktree == nil || updated.Worktree.Branch != "feature/different-name" {
		t.Errorf("branch sync should still happen; got branch=%v", updated.Worktree)
	}
}

// SetEditor was removed in #113 — its only caller (bay edit --set)
// is gone, replaced by bay config editor <name> which manages the
// config file directly without going through the engine.

func TestBayClose_RemoveWorktreeFailurePreservesBayState(t *testing.T) {
	eng, _ := testEngine(t)

	bay, err := eng.BayNew(BayNewOptions{Dock: "labs"})
	if err != nil {
		t.Fatalf("BayNew failed: %v", err)
	}
	os.MkdirAll(bay.Path, 0o755)

	m, _ := eng.LoadManifest()
	repoPath := config.ExpandPath(m.FindDock("labs").Path)
	mockGit := eng.Git.(*git.Mock)
	if err := mockGit.RemoveWorktree(repoPath, bay.Path, true); err != nil {
		t.Fatalf("preparing RemoveWorktree failure: %v", err)
	}

	err = eng.BayClose("labs", "b1001", false)
	if err == nil {
		t.Fatal("expected BayClose to fail when RemoveWorktree fails")
	}

	// Bay should remain in manifest after failed close.
	// (Note: tmux windows were already killed before RemoveWorktree,
	// so surfaces will be removed by SyncAll when BayShow is called.
	// The key is that the bay itself is preserved.)
	m, loadErr := eng.LoadManifest()
	if loadErr != nil {
		t.Fatalf("LoadManifest failed: %v", loadErr)
	}
	dock := m.FindDock("labs")
	if dock == nil || dock.FindBayByID("b1001") == nil {
		t.Fatal("bay should remain in manifest after failed close")
	}
}

func TestDockClose_RemovesManifestDock(t *testing.T) {
	eng, dir := testEngine(t)
	eng.configPath = filepath.Join(dir, "config.toml")
	if err := config.Save(eng.configPath, eng.Config); err != nil {
		t.Fatalf("saving config: %v", err)
	}

	bay, err := eng.BayNew(BayNewOptions{Dock: "labs"})
	if err != nil {
		t.Fatalf("BayNew failed: %v", err)
	}
	os.MkdirAll(bay.Path, 0o755)

	if err := eng.DockClose("labs", true); err != nil {
		t.Fatalf("DockClose failed: %v", err)
	}

	m, err := eng.LoadManifest()
	if err != nil {
		t.Fatalf("loading manifest: %v", err)
	}
	if m.FindDock("labs") != nil {
		t.Fatal("dock labs should be removed from manifest")
	}

	mockTmux := mockOf(eng)
	mockTmux.Reset()
	if _, err := eng.Recover(); err != nil {
		t.Fatalf("Recover failed: %v", err)
	}
	has, _ := mockTmux.HasSession("labs")
	if has {
		t.Error("recover should not recreate force-removed dock")
	}
}

func TestRecover_FindWindowByNameRefreshesSurfaceIDs(t *testing.T) {
	eng, _ := testEngine(t)

	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Shell: true})
	if err != nil {
		t.Fatalf("BayNew failed: %v", err)
	}
	if err := eng.SurfaceAdd(SurfaceAddOptions{DockName: "labs", BayName: "b1001", Type: manifest.SurfaceTypeAgent, Name: "agent", Agent: "codex", SplitDir: "v"}); err != nil {
		t.Fatalf("SurfaceAdd failed: %v", err)
	}
	if err := os.MkdirAll(bay.Path, 0o755); err != nil {
		t.Fatalf("MkdirAll failed: %v", err)
	}

	bay, err = eng.BayShow("labs", "b1001")
	if err != nil {
		t.Fatalf("BayShow failed: %v", err)
	}
	oldWindowID := bay.Surfaces[0].Tmux.WindowID
	oldPaneID := bay.Surfaces[1].Tmux.PaneID

	mockTmux := mockOf(eng)
	if err := mockTmux.KillWindow(oldWindowID); err != nil {
		t.Fatalf("KillWindow failed: %v", err)
	}

	// Simulate another process recreating the window
	foundWindowID, err := mockTmux.NewWindow("labs", bay.Name, bay.Path)
	if err != nil {
		t.Fatalf("NewWindow failed: %v", err)
	}
	foundPaneID, err := mockTmux.SplitWindow(foundWindowID, "v", bay.Path, false)
	if err != nil {
		t.Fatalf("SplitWindow failed: %v", err)
	}

	if _, err := eng.Recover(); err != nil {
		t.Fatalf("Recover failed: %v", err)
	}

	bay, err = eng.BayShow("labs", "b1001")
	if err != nil {
		t.Fatalf("BayShow failed: %v", err)
	}

	// After recovery the window should get a new ID (not the pre-existing one,
	// since recovery creates fresh windows when the old ones are gone)
	if bay.Surfaces[0].Tmux.WindowID == oldWindowID {
		t.Error("window ID should have been updated from stale value")
	}
	// The pane IDs should be refreshed
	if bay.Surfaces[1].Tmux.PaneID == oldPaneID {
		t.Fatalf("pane id was not refreshed from stale value %q", oldPaneID)
	}
	_ = foundWindowID
	_ = foundPaneID
}

// TestBayNew_ExistingBranch verifies that --branch checks out an existing
// remote branch directly via CreateWorktree instead of creating a new one.
func TestBayNew_ExistingBranch(t *testing.T) {
	eng, dir := testEngine(t)
	mockGit := eng.Git.(*git.Mock)

	repoPath := filepath.Join(dir, "repos", "labs")
	mockGit.SetBranchExists(repoPath, "fix/existing", true)

	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Branch: "fix/existing"})
	if err != nil {
		t.Fatalf("BayNew: %v", err)
	}

	// CreateBranch should NOT have been called — branch already exists.
	if calls := mockGit.Calls("CreateBranch"); len(calls) != 0 {
		t.Errorf("expected 0 CreateBranch calls for existing branch, got %d", len(calls))
	}

	// CreateWorktree should have been called with the branch name.
	wtCalls := mockGit.Calls("CreateWorktree")
	if len(wtCalls) != 1 {
		t.Fatalf("expected 1 CreateWorktree call, got %d", len(wtCalls))
	}
	if wtCalls[0].Args[2] != "fix/existing" {
		t.Errorf("CreateWorktree branch arg = %q, want fix/existing", wtCalls[0].Args[2])
	}

	// Fetch should have been called to refresh remote refs.
	if calls := mockGit.Calls("Fetch"); len(calls) != 1 {
		t.Errorf("expected 1 Fetch call, got %d", len(calls))
	}

	// Bay metadata should be correct.
	if bay.Worktree == nil || bay.Worktree.Branch != "fix/existing" {
		t.Errorf("branch = %v, want fix/existing", bay.Worktree)
	}
	if bay.Name != "existing" {
		t.Errorf("name = %q, want existing (abbreviated)", bay.Name)
	}
}

// TestBayNew_NewBranch_NotExisting verifies that --branch with a
// non-existing branch still creates it (the current behavior).
func TestBayNew_NewBranch_NotExisting(t *testing.T) {
	eng, _ := testEngine(t)
	mockGit := eng.Git.(*git.Mock)

	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Branch: "feature/brand-new"})
	if err != nil {
		t.Fatalf("BayNew: %v", err)
	}

	// CreateBranch SHOULD have been called — branch is new.
	if calls := mockGit.Calls("CreateBranch"); len(calls) != 1 {
		t.Fatalf("expected 1 CreateBranch call for new branch, got %d", len(calls))
	}

	// CreateWorktree should have been called with empty branch (detached).
	wtCalls := mockGit.Calls("CreateWorktree")
	if len(wtCalls) != 1 {
		t.Fatalf("expected 1 CreateWorktree call, got %d", len(wtCalls))
	}
	if wtCalls[0].Args[2] != "" {
		t.Errorf("CreateWorktree branch arg = %q, want empty (detached)", wtCalls[0].Args[2])
	}

	if bay.Worktree == nil || bay.Worktree.Branch != "feature/brand-new" {
		t.Errorf("branch = %v, want feature/brand-new", bay.Worktree)
	}
}

// TestBayNew_ExistingBranchWithExplicitName verifies that an explicit name
// is preserved even when checking out an existing branch.
func TestBayNew_ExistingBranchWithExplicitName(t *testing.T) {
	eng, dir := testEngine(t)
	mockGit := eng.Git.(*git.Mock)

	repoPath := filepath.Join(dir, "repos", "labs")
	mockGit.SetBranchExists(repoPath, "fix/old-pr", true)

	bay, err := eng.BayNew(BayNewOptions{
		Dock:   "labs",
		Name:   "my-review",
		Branch: "fix/old-pr",
	})
	if err != nil {
		t.Fatalf("BayNew: %v", err)
	}

	if bay.Name != "my-review" {
		t.Errorf("name = %q, want my-review (explicit name should be preserved)", bay.Name)
	}
	if bay.Worktree == nil || bay.Worktree.Branch != "fix/old-pr" {
		t.Errorf("branch = %v, want fix/old-pr", bay.Worktree)
	}
}

// TestBayNew_FetchesBeforeWorktreeCreation verifies that bay fetches
// remote refs before creating a worktree when --branch is used,
// and does NOT fetch without --branch (to keep the common case fast).
func TestBayNew_FetchesBeforeWorktreeCreation(t *testing.T) {
	eng, dir := testEngine(t)
	mockGit := eng.Git.(*git.Mock)

	// Without --branch: no fetch.
	_, err := eng.BayNew(BayNewOptions{Dock: "labs"})
	if err != nil {
		t.Fatalf("BayNew without branch: %v", err)
	}
	if n := len(mockGit.Calls("Fetch")); n != 0 {
		t.Fatalf("expected 0 Fetch calls without --branch, got %d", n)
	}

	// With --branch: fetches once.
	_, err = eng.BayNew(BayNewOptions{Dock: "labs", Branch: "feat/test"})
	if err != nil {
		t.Fatalf("BayNew with branch: %v", err)
	}

	repoPath := filepath.Join(dir, "repos", "labs")
	fetchCalls := mockGit.Calls("Fetch")
	if len(fetchCalls) != 1 {
		t.Fatalf("expected 1 Fetch call with --branch, got %d", len(fetchCalls))
	}
	if fetchCalls[0].Args[0] != repoPath {
		t.Errorf("Fetch path = %q, want %q", fetchCalls[0].Args[0], repoPath)
	}
}

// TestSyncDetach_DeletesPushedBranch verifies that when sync detects a
// detached HEAD, it deletes the local branch if it's been pushed.
func TestSyncDetach_DeletesPushedBranch(t *testing.T) {
	eng, dir := testEngine(t)
	mockGit := eng.Git.(*git.Mock)

	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Branch: "fix/cleanup-me"})
	if err != nil {
		t.Fatalf("BayNew: %v", err)
	}
	os.MkdirAll(bay.Path, 0o755)

	// Sync picks up the branch.
	mockGit.SetBranch(bay.Path, "fix/cleanup-me")
	eng.SyncAll()

	// Now detach — simulate user running git checkout --detach.
	// Branch is pushed (HasUnpushedCommits returns false, the default).
	mockGit.SetBranch(bay.Path, "")
	eng.SyncAll()

	// Branch should have been deleted.
	repoPath := filepath.Join(dir, "repos", "labs")
	deleted := mockGit.DeletedBranches()
	found := false
	for _, c := range deleted {
		if c.Args[0] == repoPath && c.Args[1] == "fix/cleanup-me" {
			found = true
		}
	}
	if !found {
		t.Errorf("expected DeleteBranch(repo, fix/cleanup-me) after detach; got %v", deleted)
	}
}

// TestSyncDetach_KeepsBranchWhenUnpushed verifies that detach does NOT
// delete the branch if it has unpushed commits.
func TestSyncDetach_KeepsBranchWhenUnpushed(t *testing.T) {
	eng, _ := testEngine(t)
	mockGit := eng.Git.(*git.Mock)

	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Branch: "fix/wip-branch"})
	if err != nil {
		t.Fatalf("BayNew: %v", err)
	}
	os.MkdirAll(bay.Path, 0o755)

	mockGit.SetBranch(bay.Path, "fix/wip-branch")
	eng.SyncAll()

	// Branch has unpushed commits.
	mockGit.SetUnpushed(bay.Path, true)
	mockGit.SetBranch(bay.Path, "")
	eng.SyncAll()

	// Branch should NOT have been deleted.
	if len(mockGit.DeletedBranches()) != 0 {
		t.Errorf("branch should not be deleted when unpushed; got %v", mockGit.DeletedBranches())
	}
}

// --- Bay identity (Phase 2) ---

// TestBayNew_AssignsID confirms every new bay gets a canonical ID.
// IDs are assigned per-dock by manifest.AssignBayIDs after
// AddBay, so the engine doesn't need its own counter.
func TestBayNew_AssignsID(t *testing.T) {
	eng, _ := testEngine(t)
	bay1, err := eng.BayNew(BayNewOptions{Dock: "labs"})
	if err != nil {
		t.Fatalf("BayNew #1: %v", err)
	}
	if bay1.ID != "b1001" {
		t.Errorf("bay1.ID = %q, want b1001", bay1.ID)
	}

	bay2, err := eng.BayNew(BayNewOptions{Dock: "labs"})
	if err != nil {
		t.Fatalf("BayNew #2: %v", err)
	}
	if bay2.ID != "b1002" {
		t.Errorf("bay2.ID = %q, want b1002", bay2.ID)
	}
	if bay1.ID == bay2.ID {
		t.Errorf("IDs collide: bay1=%s bay2=%s", bay1.ID, bay2.ID)
	}
}

// TestSyncRename_StickyOnceUserSet covers the headline sticky behavior:
// a user-chosen Name (anything not matching the placeholder ID pattern)
// is left alone by sync's branch-driven rename block.
func TestSyncRename_StickyOnceUserSet(t *testing.T) {
	eng, _ := testEngine(t)
	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Name: "auth-fix"})
	if err != nil {
		t.Fatalf("BayNew: %v", err)
	}
	os.MkdirAll(bay.Path, 0o755)

	mockGit := eng.Git.(*git.Mock)
	mockGit.SetBranch(bay.Path, "feature/something-completely-different")
	eng.SyncAll()

	got, err := eng.BayShow("labs", bay.ID)
	if err != nil {
		t.Fatalf("BayShow: %v", err)
	}
	if got.Name != "auth-fix" {
		t.Errorf("Name = %q, want auth-fix (sticky after explicit set)", got.Name)
	}
	if got.Worktree == nil || got.Worktree.Branch != "feature/something-completely-different" {
		t.Errorf("branch wasn't recorded; Worktree = %+v", got.Worktree)
	}
}

// TestUpdateWindowNames_FallsBackToID locks in the contract that an
// empty bayName argument resolves to the bay's ID, so tabs always
// have a stable label even before Name is set. Once Phase 7 makes empty
// Names a normal state, this is the load-bearing path.
func TestUpdateWindowNames_FallsBackToID(t *testing.T) {
	eng, _ := testEngine(t)
	mockTmux := mockOf(eng)
	mockTmux.Calls = nil

	bay := &manifest.Bay{
		ID: "w7",
		Surfaces: []manifest.Surface{
			{
				Name:    "agent",
				Tmux:    &manifest.TmuxAttrs{WindowID: "@42", LayoutGroup: 1},
				Backend: manifest.SurfaceBackendTmux,
			},
		},
	}
	owner := panes.Owner{Group: "labs", ID: "id-1"}
	eng.updateWindowNames(owner, bay, "")

	for _, c := range mockTmux.Calls {
		if c.Method == "RenameWindowOf" && slices.Equal(c.Args, []string{"labs", "id-1", "@42", "w7"}) {
			return
		}
	}
	t.Errorf("expected RenameWindowOf(labs, id-1, @42, w7) (ID fallback); got calls: %v", mockTmux.Calls)
}

// TestSyncRename_ReplacesPlaceholder covers the placeholder fill: an
// generated-ID Name (or empty) is treated as fillable so the first
// branch detection still produces a meaningful tab label.
func TestSyncRename_ReplacesPlaceholder(t *testing.T) {
	eng, _ := testEngine(t)
	bay, err := eng.BayNew(BayNewOptions{Dock: "labs"})
	if err != nil {
		t.Fatalf("BayNew: %v", err)
	}
	if bay.Name != "" {
		t.Fatalf("expected empty Name from new bay (no --branch / --name), got %q", bay.Name)
	}
	os.MkdirAll(bay.Path, 0o755)

	mockGit := eng.Git.(*git.Mock)
	mockGit.SetBranch(bay.Path, "feature/cache-ttl")
	eng.SyncAll()

	got, err := eng.BayShow("labs", bay.ID)
	if err != nil {
		t.Fatalf("BayShow: %v", err)
	}
	if got.Name != "cache-ttl" {
		t.Errorf("Name = %q, want cache-ttl (placeholder filled)", got.Name)
	}
}

func TestValidateDockNameReservesALeadingUnderscore(t *testing.T) {
	for name, ok := range map[string]bool{"loom": true, "my_dock": true, "_docket": false, "_x": false, "a.b": false} {
		if err := ValidateDockName(name); (err == nil) != ok {
			t.Errorf("ValidateDockName(%q) = %v", name, err)
		}
	}
}

func TestSyncAll_IgnoredFilesKeepAnEmptiedBay(t *testing.T) {
	for _, item := range []string{"job", ""} {
		for name, c := range map[string]struct {
			found  git.Ignored
			err    error
			pushed bool // commits that are pushed and not merged
			kind   string
		}{
			"ignored":            {git.Ignored{Count: 2, Names: []string{".env", "x"}}, nil, false, manifest.BlockIgnored},
			"ignored and pushed": {git.Ignored{Count: 2, Names: []string{".env", "x"}}, nil, true, manifest.BlockIgnored},
			"unreadable":         {git.Ignored{}, errors.New("cannot be read"), false, manifest.BlockError},
			"none":               {git.Ignored{}, nil, false, ""},
		} {
			t.Run(name+" "+item, func(t *testing.T) {
				defer withZeroGrace()()
				eng, _ := testEngine(t)
				bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Item: item})
				if err != nil {
					t.Fatal(err)
				}
				if err := os.MkdirAll(bay.Path, 0o755); err != nil {
					t.Fatal(err)
				}
				eng.ItemCleanup = func(string) (bool, error) { return false, nil }
				mock := eng.Git.(*git.Mock)
				mock.SetIgnoredFiles(bay.Path, c.found, c.err)
				if c.pushed {
					mock.SetUnmerged(bay.Path, 1)
				}
				if err := eng.SurfaceClose("labs", bay.ID, bay.Surfaces[0].Name, false); err != nil {
					t.Fatal(err)
				}
				eng.SyncAll()
				m, _ := eng.LoadManifest()
				now := m.FindDock("labs").FindBayByID(bay.ID)
				removed := len(mock.Calls("RemoveWorktree"))
				if c.kind == "" {
					if now != nil || removed != 1 {
						t.Fatalf("%+v %d", now, removed)
					}
					return
				}
				if now == nil || removed != 0 {
					t.Fatal("the bay was closed")
				}
				b := now.CloseBlocked
				if b == nil || b.Kind != c.kind || b.Ignored != c.found.Count || now.PendingCloseAt != 0 {
					t.Fatalf("%+v %+v", now, b)
				}
				if c.kind == manifest.BlockIgnored && b.Short() != "2 ignored files" {
					t.Error(b.Short())
				}
				if err := eng.BayClose("labs", bay.ID, false); err == nil {
					t.Error("closed by hand, unforced")
				}
				if err := eng.BayClose("labs", bay.ID, true); err != nil {
					t.Error(err)
				}
			})
		}
	}
}

// Every way an emptied bay is checked passes the dock's checkout.
type seesExcept struct {
	*git.Mock
	got *git.Except
}

func (s seesExcept) IgnoredFiles(path string, r git.Except) (git.Ignored, error) {
	*s.got = r
	return s.Mock.IgnoredFiles(path, r)
}

func TestIgnored_ComparesWithTheDocksCheckout(t *testing.T) {
	eng, _ := testEngine(t)
	bay, err := eng.BayNew(BayNewOptions{Dock: "labs"})
	if err != nil {
		t.Fatal(err)
	}
	var got git.Except
	eng.Git = seesExcept{eng.Git.(*git.Mock), &got}
	m, _ := eng.LoadManifest()
	dock := m.FindDock("labs")
	if _, err := eng.Ignored(dock, bay, false); err != nil {
		t.Fatal(err)
	}
	if got.Checkout != dock.Path || got.Checkout == "" || got.Include != ".worktreeinclude" {
		t.Errorf("%+v", got)
	}
}

func TestCloseReason(t *testing.T) {
	for name, c := range map[string]struct {
		do   func(m *git.Mock, path string)
		want string
	}{
		"nothing":                     {func(*git.Mock, string) {}, ""},
		"old commits":                 {func(m *git.Mock, p string) { m.SetLeftBehind(p, []string{"abc"}, nil) }, manifest.BlockLeft},
		"no log":                      {func(m *git.Mock, p string) { m.SetLeftBehind(p, []string{git.NoLog}, nil) }, manifest.BlockLeft},
		"pushed":                      {func(m *git.Mock, p string) { m.SetUnmerged(p, 1) }, ""},
		"pushed, and no longer":       {func(m *git.Mock, p string) { m.SetUnmerged(p, 1); m.SetHeld(p, false, nil) }, manifest.BlockCommits},
		"pushed, and cannot be told":  {func(m *git.Mock, p string) { m.SetUnmerged(p, 1); m.SetHeld(p, true, errors.New("offline")) }, manifest.BlockError},
		"not pushed":                  {func(m *git.Mock, p string) { m.SetUnmerged(p, 1); m.SetUnpushed(p, true) }, manifest.BlockCommits},
		"files":                       {func(m *git.Mock, p string) { m.SetDirtyFiles(p, 1); m.SetDirty(p, true) }, manifest.BlockFiles},
		"files a pushed branch holds": {func(m *git.Mock, p string) { m.SetDirtyFiles(p, 1); m.SetWorktreeMatchesRecoverableRef(p, "origin/x") }, ""},
		"cannot be read":              {func(m *git.Mock, p string) { m.SetLeftBehind(p, nil, errors.New("no")) }, manifest.BlockError},
	} {
		t.Run(name, func(t *testing.T) {
			defer withZeroGrace()()
			eng, _ := testEngine(t)
			bay, err := eng.BayNew(BayNewOptions{Dock: "labs"})
			if err != nil {
				t.Fatal(err)
			}
			_ = os.MkdirAll(bay.Path, 0o755)
			c.do(eng.Git.(*git.Mock), bay.Path)
			m, _ := eng.LoadManifest()
			dock := m.FindDock("labs")
			got := ""
			if b := eng.CloseReason(dock, dock.FindBayByID(bay.ID)); b != nil {
				got = b.Kind
			}
			if got != c.want {
				t.Errorf("%q, want %q", got, c.want)
			}
			// The automatic close goes by it.
			if err := eng.SurfaceClose("labs", bay.ID, bay.Surfaces[0].Name, false); err != nil {
				t.Fatal(err)
			}
			eng.SyncAll()
			m, _ = eng.LoadManifest()
			now := m.FindDock("labs").FindBayByID(bay.ID)
			if (now != nil) != (c.want != "") {
				t.Fatalf("stays: %v", now != nil)
			}
			if now != nil && (now.CloseBlocked == nil || now.CloseBlocked.Kind != c.want) {
				t.Errorf("recorded %+v", now.CloseBlocked)
			}
		})
	}
}

// The reason recorded is what stopped the close, though it is gone by the
// time it is recorded.
func TestARefusedCloseRecordsWhatStoppedIt(t *testing.T) {
	eng, _ := testEngine(t)
	bay, err := eng.BayNew(BayNewOptions{Dock: "labs"})
	if err != nil {
		t.Fatal(err)
	}
	block := &manifest.CloseBlock{Kind: manifest.BlockIgnored, Ignored: 2, IgnoredNames: ".env\nx"}
	eng.recordRefusedClose("labs", bay.ID, &LossRefusal{block})
	m, _ := eng.LoadManifest()
	if got := m.FindDock("labs").FindBayByID(bay.ID).CloseBlocked; !got.Same(block) {
		t.Errorf("%+v", got)
	}
}

// Each way to close by hand asks the same, and --force does not.
func TestClosingByHandAsksWhatIsLost(t *testing.T) {
	ways := map[string]func(e *Engine, id string, force bool) error{
		"bay close": func(e *Engine, id string, force bool) error { return e.BayClose("labs", id, force) },
		"bay close --clean": func(e *Engine, _ string, force bool) error {
			_, _, err := e.BayCloseClean("labs", force, false)
			return err
		},
		"bay close --done": func(e *Engine, _ string, force bool) error {
			_, _, err := e.BayCloseDone("labs", force, false)
			return err
		},
		"bay close --all": func(e *Engine, _ string, force bool) error {
			_, _, err := e.BayCloseAll("labs", force, force, false)
			return err
		},
		"dock close": func(e *Engine, _ string, force bool) error { return e.DockCloseState("labs", force) },
	}
	for way, do := range ways {
		for loss, set := range map[string]func(m *git.Mock, p string){
			"":                    func(*git.Mock, string) {},
			"old commit (abc)":    func(m *git.Mock, p string) { m.SetLeftBehind(p, []string{"abc"}, nil) },
			"ignored file (.env)": func(m *git.Mock, p string) { m.SetIgnoredFiles(p, git.Ignored{Count: 1, Names: []string{".env"}}, nil) },
			"no full log":         func(m *git.Mock, p string) { m.SetLeftBehind(p, []string{git.NoLog}, nil) },
		} {
			for _, force := range []bool{false, true} {
				eng, _ := testEngine(t)
				bay, err := eng.BayNew(BayNewOptions{Dock: "labs"})
				if err != nil {
					t.Fatal(err)
				}
				_ = os.MkdirAll(bay.Path, 0o755)
				mock := eng.Git.(*git.Mock)
				set(mock, bay.Path)
				_, skipped, _ := eng.BayCloseClean("labs", force, true)
				if dry := strings.Join(skipped, " "); (dry != "") != (loss != "" && !force) || !strings.Contains(dry, loss) && !force {
					t.Errorf("%s, %s, force %v: dry run skipped %q", way, loss, force, dry)
				}
				err = do(eng, bay.ID, force)
				removed := len(mock.Calls("RemoveWorktree")) > 0
				if want := force || loss == ""; removed != want {
					t.Errorf("%s, %q, force %v: removed %v, %v", way, loss, force, removed, err)
				}
				if !removed && err != nil && !strings.Contains(err.Error(), loss) {
					t.Errorf("%s: %v does not name %q", way, err, loss)
				}
			}
		}
	}
}

func TestBayCloseApproved(t *testing.T) {
	for _, changes := range []bool{false, true} {
		eng, _ := testEngine(t)
		bay, err := eng.BayNew(BayNewOptions{Dock: "labs"})
		if err != nil {
			t.Fatal(err)
		}
		_ = os.MkdirAll(bay.Path, 0o755)
		mock := eng.Git.(*git.Mock)
		mock.SetLeftBehind(bay.Path, []string{"abc"}, nil)
		m, _ := eng.LoadManifest()
		dock := m.FindDock("labs")
		look, err := eng.LookAt(dock, dock.FindBayByID(bay.ID))
		if err != nil {
			t.Fatal(err)
		}
		if changes {
			mock.SetLogState(bay.Path, "another")
		}
		err = eng.BayCloseApproved("labs", bay.ID, look.Content)
		if removed := len(mock.Calls("RemoveWorktree")) > 0; removed == changes || (err != nil) != changes {
			t.Errorf("changed %v: removed %v, %v", changes, removed, err)
		}
	}
}

func TestEachLossOfAWorktreeIsAReason(t *testing.T) {
	for name, c := range map[string]struct {
		do     func(m *git.Mock, p string, b *manifest.Bay)
		kind   string
		losses string
	}{
		"a rebase": {func(m *git.Mock, p string, _ *manifest.Bay) { m.SetDoing(p, "rebase") }, manifest.BlockDoing, "a rebase that was begun and not ended"},
		"a recorded branch that is not checked out": {func(m *git.Mock, p string, b *manifest.Bay) {
			b.Worktree.Branch = "work"
			m.SetOtherBranch(p, "work")
			m.SetBranchUnlanded(p, "work")
		}, manifest.BlockLeft, "1 old commit (branch work)"},
		"a recorded branch that has landed": {func(m *git.Mock, p string, b *manifest.Bay) {
			b.Worktree.Branch = "work"
			m.SetOtherBranch(p, "work")
		}, "", ""},
		"a recorded branch that is gone": {func(m *git.Mock, p string, b *manifest.Bay) {
			b.Worktree.Branch = "work"
			m.SetBranchUnlanded(p, "work")
		}, "", ""},
		"in a PR merged into the default branch": {func(m *git.Mock, p string, b *manifest.Bay) {
			m.SetUnmerged(p, 1)
			m.SetHeld(p, false, nil)
			b.Worktree.PR = "7"
			m.SetLocalHeadInMergedPR(p, "7", true)
		}, "", ""},
		"in a PR merged into another branch": {func(m *git.Mock, p string, b *manifest.Bay) {
			m.SetUnmerged(p, 1)
			m.SetHeld(p, false, nil)
			b.Worktree.PR = "7"
			m.SetLocalHeadInMergedPR(p, "7", true)
			m.SetPRBaseOther(p)
		}, manifest.BlockCommits, "1 commit that nothing else has"},
		"files that only a copy of a deleted remote branch has": {func(m *git.Mock, p string, _ *manifest.Bay) {
			m.SetDirtyFiles(p, 1)
			m.SetWorktreeMatchesRecoverableRef(p, "refs/remotes/origin/x")
			m.SetHeld(p, false, nil)
		}, manifest.BlockFiles, "1 uncommitted file (file1)"},
		"files that a remote branch has": {func(m *git.Mock, p string, _ *manifest.Bay) {
			m.SetDirtyFiles(p, 1)
			m.SetWorktreeMatchesRecoverableRef(p, "refs/remotes/origin/x")
		}, "", ""},
		"five old commits": {func(m *git.Mock, p string, _ *manifest.Bay) {
			m.SetLeftBehind(p, []string{"a", "b", "c", "d", "e"}, nil)
		}, manifest.BlockLeft, "5 or more old commits (a, b, c, d, e)"},
	} {
		t.Run(name, func(t *testing.T) {
			eng, _ := testEngine(t)
			bay, err := eng.BayNew(BayNewOptions{Dock: "labs"})
			if err != nil {
				t.Fatal(err)
			}
			_ = os.MkdirAll(bay.Path, 0o755)
			m, _ := eng.LoadManifest()
			dock := m.FindDock("labs")
			b := dock.FindBayByID(bay.ID)
			if b.Worktree == nil {
				b.Worktree = &manifest.WorktreeAttrs{}
			}
			c.do(eng.Git.(*git.Mock), b.Path, b)
			kind, losses := "", ""
			if block := eng.CloseReason(dock, b); block != nil {
				kind, losses = block.Kind, strings.Join(block.Losses(), "; ")
			}
			if kind != c.kind || losses != c.losses {
				t.Errorf("%q %q, want %q %q", kind, losses, c.kind, c.losses)
			}
			if c.kind != "" {
				return
			}
			if inMerged := strings.HasPrefix(name, "in a PR merged into the default"); eng.inMergedPR(b) != inMerged {
				t.Errorf("inMergedPR is not %v", inMerged)
			}
		})
	}
}

// Commits in a PR merged into the default branch, as by squashing, are not
// what a closed item's bay holds. Any other answer about the PR, or none,
// leaves them counted.
func TestCommitsInAMergedPRAreMerged(t *testing.T) {
	// pr gives PR 7 a state and a head, and the bay a HEAD.
	pr := func(m *git.Mock, p, state, prHead, head string) {
		m.SetPRState(p, "7", state)
		m.SetPRHead(p, "7", prHead)
		m.SetHead(p, head)
	}
	for name, c := range map[string]struct {
		do      func(m *git.Mock, p string, b *manifest.Bay)
		commits int
		kind    string
	}{
		"merged by squashing": {func(m *git.Mock, p string, b *manifest.Bay) {
			pr(m, p, "MERGED", "c2", "c2")
		}, 0, ""},
		"merged, and a file changed since": {func(m *git.Mock, p string, b *manifest.Bay) {
			pr(m, p, "MERGED", "c2", "c2")
			m.SetDirtyFiles(p, 1)
		}, 0, manifest.BlockFiles},
		"merged, and committed to since": {func(m *git.Mock, p string, b *manifest.Bay) {
			pr(m, p, "MERGED", "c2", "c3")
		}, 2, manifest.BlockCommits},
		"closed without merging": {func(m *git.Mock, p string, b *manifest.Bay) {
			pr(m, p, "CLOSED", "c2", "c2")
		}, 2, manifest.BlockCommits},
		"merged into another branch": {func(m *git.Mock, p string, b *manifest.Bay) {
			m.SetLocalHeadInMergedPR(p, "7", true)
			m.SetPRBaseOther(p)
		}, 2, manifest.BlockCommits},
		"GitHub cannot be asked": {func(m *git.Mock, p string, b *manifest.Bay) {
			m.SetLocalHeadInMergedPR(p, "7", true)
			m.SetLocalHeadInMergedPRErr(p, errors.New("gh not installed"))
		}, 2, manifest.BlockCommits},
		"no PR": {func(m *git.Mock, p string, b *manifest.Bay) {
			b.Worktree.PR = ""
			m.SetLocalHeadInMergedPR(p, "", true)
		}, 2, manifest.BlockCommits},
	} {
		t.Run(name, func(t *testing.T) {
			eng, _ := testEngine(t)
			bay, err := eng.BayNew(BayNewOptions{Dock: "labs"})
			if err != nil {
				t.Fatal(err)
			}
			_ = os.MkdirAll(bay.Path, 0o755)
			m, _ := eng.LoadManifest()
			dock := m.FindDock("labs")
			b := dock.FindBayByID(bay.ID)
			b.Worktree = &manifest.WorktreeAttrs{Branch: "work", PR: "7"}
			mock := eng.Git.(*git.Mock)
			mock.SetUnmerged(b.Path, 2)
			c.do(mock, b.Path, b)
			block := eng.InspectClose(dock, b)
			commits, kind := 0, ""
			if block != nil {
				commits, kind = block.Commits, block.Kind
			}
			if commits != c.commits || kind != c.kind {
				t.Errorf("%d commits, %q; want %d, %q", commits, kind, c.commits, c.kind)
			}
		})
	}
}

// A branch in a PR that was merged into another branch is not deleted.
func TestBranchSafeToDelete_AsksWhatThePRWasMergedInto(t *testing.T) {
	for _, other := range []bool{false, true} {
		eng, _ := testEngine(t)
		bay, err := eng.BayNew(BayNewOptions{Dock: "labs"})
		if err != nil {
			t.Fatal(err)
		}
		mock := eng.Git.(*git.Mock)
		mock.SetUnpushed(bay.Path, true)
		bay.Worktree = &manifest.WorktreeAttrs{Branch: "work", PR: "7"}
		mock.SetLocalHeadInMergedPR(bay.Path, "7", true)
		if other {
			mock.SetPRBaseOther(bay.Path)
		}
		if eng.branchSafeToDelete(bay, "work") == other {
			t.Errorf("merged into another branch %v", other)
		}
	}
}

// changing is a worktree whose content differs each time it is read.
type changing struct {
	*git.Mock
	reads *int
}

func (c changing) Changes(string, string) (git.Changes, error) {
	*c.reads++
	return git.Changes{Content: strconv.Itoa(*c.reads)}, nil
}

func TestLookAt_AChangingWorktreeIsAnError(t *testing.T) {
	eng, _ := testEngine(t)
	g := eng.Git.(*git.Mock)
	dock := &manifest.Dock{Name: "labs", Path: t.TempDir()}
	bay := &manifest.Bay{ID: "b1001", Type: manifest.BayTypeWorktree, Path: t.TempDir()}
	eng.Git = changing{g, new(int)}
	if look, err := eng.LookAt(dock, bay); err == nil || !strings.Contains(err.Error(), "changing") || look.Content != "" {
		t.Errorf("%+v %v", look, err)
	}
}

// Force says what it loses before it removes anything, and only then.
func TestForceSaysWhatItLoses(t *testing.T) {
	for _, way := range []string{"close", "last surface", "clean", "all"} {
		eng, _ := testEngine(t)
		bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Shell: true})
		if err != nil {
			t.Fatal(err)
		}
		_ = os.MkdirAll(bay.Path, 0o755)
		mock := eng.Git.(*git.Mock)
		mock.SetDirtyFiles(bay.Path, 2)
		var said []string
		eng.Losing = func(dock, id, losses string) {
			if len(mock.Calls("RemoveWorktree")) > 0 {
				t.Errorf("%s: said after the removal", way)
			}
			said = append(said, dock+"/"+id+": "+losses)
		}
		switch way {
		case "close":
			err = eng.BayClose("labs", bay.ID, true)
		case "last surface":
			err = eng.SurfaceClose("labs", bay.ID, bay.Surfaces[0].Name, true)
		case "clean":
			_, _, err = eng.BayCloseClean("labs", true, false)
		default:
			_, _, err = eng.BayCloseAll("labs", true, true, false)
		}
		if err != nil || len(said) != 1 || !strings.Contains(said[0], "2 uncommitted files (file1, file2)") {
			t.Errorf("%s: %q %v", way, said, err)
		}
	}
}

// Force says which folder it could not remove, when there is one.
func TestForceSaysWhichFolderItLeft(t *testing.T) {
	for _, there := range []bool{true, false} {
		eng, _ := testEngine(t)
		bay, err := eng.BayNew(BayNewOptions{Dock: "labs"})
		if err != nil {
			t.Fatal(err)
		}
		_ = os.RemoveAll(bay.Path)
		if there {
			_ = os.MkdirAll(bay.Path, 0o755)
		}
		eng.Git = noRemoval{eng.Git.(*git.Mock)}
		var said []string
		eng.FolderLeft = func(dock, id, path string, err error) {
			said = append(said, dock+"/"+id+" "+path+" "+err.Error())
		}
		var want []string
		if there {
			want = []string{"labs/" + bay.ID + " " + bay.Path + " permission denied"}
		}
		if err := eng.BayClose("labs", bay.ID, true); err != nil || !slices.Equal(said, want) {
			t.Errorf("there %v: %q %v", there, said, err)
		}
		if _, err := eng.BayShow("labs", bay.ID); err == nil {
			t.Errorf("there %v: not closed", there)
		}
		// Undo-close cannot make the worktree again over the folder, and
		// a folder that was not there has no save.
		if entries, err := eng.ListClosedEntries("labs"); err != nil || len(entries) != 0 {
			t.Errorf("there %v: the queue has %v, %v", there, entries, err)
		}
	}
}

type noRemoval struct{ *git.Mock }

func (noRemoval) RemoveWorktree(string, string, bool) error { return errors.New("permission denied") }

// A folder that is missing is not a worktree with nothing in it while git
// still has a record of it.
func TestAMissingFolderIsClosedOnlyWhenGitForgotIt(t *testing.T) {
	for _, listed := range []bool{true, false} {
		eng, _ := testEngine(t)
		bay, err := eng.BayNew(BayNewOptions{Dock: "labs"})
		if err != nil {
			t.Fatal(err)
		}
		_ = os.RemoveAll(bay.Path)
		m, _ := eng.LoadManifest()
		eng.Git.(*git.Mock).SetWorktreeListed(m.FindDock("labs").Path, listed, nil)
		if err := eng.BayClose("labs", bay.ID, false); (err != nil) != listed {
			t.Errorf("listed %v: %v", listed, err)
		}
	}
}

// Whatever deletes a branch first forgets what the remote answered.
func TestABranchIsDeletedOnAFreshAnswer(t *testing.T) {
	for _, way := range []string{"tidy", "sync"} {
		eng, _ := testEngine(t)
		path := seedWorktreeBay(t, eng, "labs", "w1", "feature/old")
		_ = os.MkdirAll(path, 0o755)
		mock := eng.Git.(*git.Mock)
		mock.SetDefaultBranch(path, "main")
		mock.SetBranch(path, "feature/old")
		if way == "tidy" {
			if _, err := eng.BayTidy("labs", "w1"); err != nil {
				t.Fatal(err)
			}
		} else {
			mock.SetBranch(path, "")
			eng.SyncAll()
		}
		if len(mock.Calls("ForgetRemote")) == 0 {
			t.Errorf("%s: an old answer was used", way)
		}
	}
}

// A submodule's repository keeps a bay. What was not checked is named
// first, and never left out for a count.
func TestASubmoduleKeepsABayAndIsNamedFirst(t *testing.T) {
	eng, _ := testEngine(t)
	bay, err := eng.BayNew(BayNewOptions{Dock: "labs"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(bay.Path, 0o755); err != nil {
		t.Fatal(err)
	}
	mock := eng.Git.(*git.Mock)
	var names []string
	names = append(names, "a\x1b[8mb")
	for i := range 39 {
		names = append(names, fmt.Sprintf("a%02d.log", i))
	}
	mock.SetIgnoredFiles(bay.Path, git.Ignored{Count: 40, Names: names}, nil)
	mock.SetSubmodules(bay.Path, []string{"sub", "z\x1b#"}, "", nil)
	m, _ := eng.LoadManifest()
	dock := m.FindDock("labs")
	b := dock.FindBayByID(bay.ID)
	for what, block := range map[string]*manifest.CloseBlock{
		"inspect": eng.InspectClose(dock, b), "reason": eng.CloseReason(dock, b), "check": eng.CheckClose(dock, b, true),
	} {
		if block == nil || block.Kind != manifest.BlockUnchecked {
			t.Fatalf("%s: %+v", what, block)
		}
		losses := block.Losses()
		if want := []string{
			"the submodule sub: its own commits and files were not checked",
			`the submodule z\u{1b}#: its own commits and files were not checked`,
		}; !slices.Equal(losses[:2], want) || !strings.Contains(losses[2], "and 10 more") || !strings.Contains(losses[2], `a\u{1b}[8mb`) {
			t.Errorf("%s: %q", what, losses)
		}
	}
	look, err := eng.LookAt(dock, b)
	if err != nil {
		t.Fatal(err)
	}
	mock.SetSubmodules(bay.Path, []string{"sub", "z\x1b#"}, "a commit", nil)
	if again, _ := eng.LookAt(dock, b); again.Content == look.Content {
		t.Error("a commit in a submodule does not change the content")
	}
}

// Whether the remote holds a branch is asked again immediately before the
// branch is deleted, from the dock's checkout.
func TestBayClose_AsksAgainBeforeDeletingABranch(t *testing.T) {
	eng, _ := testEngine(t)
	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Branch: "fix/cleanup"})
	if err != nil {
		t.Fatal(err)
	}
	_ = os.MkdirAll(bay.Path, 0o755)
	m, _ := eng.LoadManifest()
	mockGit := eng.Git.(*git.Mock)
	// The remote deleted the branch after the bay was checked.
	mockGit.SetBranchUnlanded(m.FindDock("labs").Path, "fix/cleanup")
	if err := eng.BayClose("labs", bay.ID, false); err != nil {
		t.Fatal(err)
	}
	if deleted := mockGit.DeletedBranches(); len(deleted) != 0 {
		t.Errorf("deleted %v", deleted)
	}
}

func TestDispatchRunningWorker(t *testing.T) {
	eng, _ := testEngine(t)
	eng.configPath = "/c/config.toml"
	var calls [][]string
	eng.startWorker = func(exe string, args []string) error {
		calls = append(calls, args)
		return nil
	}
	if err := eng.DispatchRunningWorker(); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 1 || strings.Join(calls[0], " ") != "--config /c/config.toml running save --scheduled" {
		t.Fatalf("worker starts = %q, want one with --config /c/config.toml running save --scheduled", calls)
	}
}

func TestDispatchBackupWorker(t *testing.T) {
	eng, _ := testEngine(t)
	var calls [][]string
	eng.startWorker = func(exe string, args []string) error {
		calls = append(calls, args)
		return nil
	}
	if err := eng.DispatchBackupWorker(); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 1 {
		t.Fatalf("worker starts = %d, want 1", len(calls))
	}
	if got := strings.Join(calls[0], " "); !strings.HasSuffix(got, "backup --scheduled") {
		t.Fatalf("worker args = %q, want them to end with backup --scheduled", got)
	}
}
