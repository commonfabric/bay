package engine

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/config"
	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/quota"
	"github.com/commonfabric/bay/internal/tmux"
)

// accountEngine is a test engine with the account "second", a Claude
// login in a folder of its own.
func accountEngine(t *testing.T) (*Engine, string) {
	t.Helper()
	eng, _ := testEngine(t)
	dir := t.TempDir()
	eng.Config.Accounts = map[string]config.AccountConfig{
		"second": {Program: "claude", ConfigDir: dir},
	}
	return eng, dir
}

// respawnEnv is the environment of the last RespawnPane call that started
// command, among the tmux calls from the from'th on.
func respawnEnv(t *testing.T, eng *Engine, command string, from int) []string {
	t.Helper()
	var env []string
	found := false
	for _, c := range eng.Tmux.(*tmux.Mock).Calls[from:] {
		if c.Method == "RespawnPane" && len(c.Args) >= 3 && strings.Contains(c.Args[2], command) {
			env, found = c.Args[3:], true
		}
	}
	if !found {
		t.Fatalf("no RespawnPane started %q", command)
	}
	return env
}

func agentSurface(t *testing.T, eng *Engine, bayID string) manifest.Surface {
	t.Helper()
	m, err := eng.LoadManifest()
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range m.FindDock("labs").FindBayByID(bayID).Surfaces {
		if s.Type == manifest.SurfaceTypeAgent {
			return s
		}
	}
	t.Fatalf("bay %s has no agent surface", bayID)
	return manifest.Surface{}
}

// A bay started under an account starts its agent with that login's
// folder, and its pane records the account.
func TestBayNew_Account(t *testing.T) {
	eng, dir := accountEngine(t)
	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Agent: "claude", Account: "second"})
	if err != nil {
		t.Fatal(err)
	}
	if env := respawnEnv(t, eng, "claude", 0); !slices.Contains(env, "CLAUDE_CONFIG_DIR="+dir) {
		t.Errorf("agent started with %v, want CLAUDE_CONFIG_DIR=%s", env, dir)
	}
	if got := agentSurface(t, eng, bay.ID).Account; got != "second" {
		t.Errorf("surface account = %q, want second", got)
	}
}

// The account's variable takes the place of the same variable in the
// agent's own environment, and the default login sets none.
func TestLaunchEnv_AccountReplacesAgentEnv(t *testing.T) {
	eng, dir := accountEngine(t)
	eng.Config.Agents["claude"] = config.AgentConfig{
		Command: "claude",
		Env:     map[string]string{"CLAUDE_CONFIG_DIR": "/tmp/other", "ZED": "z"},
	}
	env, err := eng.launchEnv("claude", "second")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"CLAUDE_CONFIG_DIR=" + dir, "ZED=z"}; !slices.Equal(env.set, want) || env.unset != nil {
		t.Errorf("launchEnv = %+v, want set %v", env, want)
	}

	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := os.Mkdir(home+"/.claude", 0o755); err != nil {
		t.Fatal(err)
	}
	eng.Config.Accounts["main"] = config.AccountConfig{Program: "claude", ConfigDir: "~/.claude"}
	env, err = eng.launchEnv("claude", "main")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"ZED=z"}; !slices.Equal(env.set, want) || !slices.Equal(env.unset, []string{"CLAUDE_CONFIG_DIR"}) {
		t.Errorf("default login: launchEnv = %+v, want set %v and CLAUDE_CONFIG_DIR removed", env, want)
	}
	// The pane's command removes the variable, which tmux's -e cannot.
	if _, err := eng.BayNew(BayNewOptions{Dock: "labs", Agent: "claude", Account: "main"}); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, c := range eng.Tmux.(*tmux.Mock).Calls {
		if c.Method == "RespawnPane" && len(c.Args) >= 3 && strings.HasPrefix(c.Args[2], "env -u CLAUDE_CONFIG_DIR claude") {
			found = true
		}
	}
	if !found {
		t.Errorf("default login: no start began with env -u CLAUDE_CONFIG_DIR; calls=%+v", eng.Tmux.(*tmux.Mock).Calls)
	}
}

// A new agent pane starts under its account, and a pane restored after a
// close starts under the same one.
func TestSurfaceAdd_AccountAndRestore(t *testing.T) {
	eng, dir := accountEngine(t)
	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Shell: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := eng.SurfaceAdd(SurfaceAddOptions{DockName: "labs", BayName: bay.ID, Type: manifest.SurfaceTypeAgent,
		Name: "review", Agent: "claude", Account: "second", SplitDir: "v"}); err != nil {
		t.Fatal(err)
	}
	if got := agentSurface(t, eng, bay.ID).Account; got != "second" {
		t.Errorf("surface account = %q, want second", got)
	}
	if err := eng.SurfaceClose("labs", bay.ID, "review", true); err != nil {
		t.Fatal(err)
	}
	before := len(eng.Tmux.(*tmux.Mock).Calls)
	if _, err := eng.SurfaceRestore("labs"); err != nil {
		t.Fatal(err)
	}
	if env := respawnEnv(t, eng, "claude", before); !slices.Contains(env, "CLAUDE_CONFIG_DIR="+dir) {
		t.Errorf("restored agent started with %v, want CLAUDE_CONFIG_DIR=%s", env, dir)
	}
	if got := agentSurface(t, eng, bay.ID).Account; got != "second" {
		t.Errorf("restored surface account = %q, want second", got)
	}
}

// Recovery resumes an agent under the account its pane records.
func TestRecover_Account(t *testing.T) {
	eng, dir := accountEngine(t)
	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Agent: "claude", Account: "second"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(bay.Path, 0o755); err != nil {
		t.Fatal(err)
	}
	mock := eng.Tmux.(*tmux.Mock)
	mock.Reset()
	if _, err := eng.Recover(); err != nil {
		t.Fatal(err)
	}
	want := "env CLAUDE_CONFIG_DIR='" + dir + "' claude"
	for _, c := range mock.Calls {
		if c.Method == "SendKeys" && len(c.Args) >= 2 && strings.HasPrefix(c.Args[1], want) {
			return
		}
	}
	t.Errorf("recover did not type %q; calls=%+v", want, mock.Calls)
}

// An account that does not fit is refused before anything is made.
func TestAccount_Refused(t *testing.T) {
	eng, _ := accountEngine(t)
	eng.Config.Accounts["gone"] = config.AccountConfig{Program: "claude", ConfigDir: "/nonexistent/bay-account"}
	for _, c := range []struct {
		name string
		opts BayNewOptions
		want string
	}{
		{"not configured", BayNewOptions{Dock: "labs", Agent: "claude", Account: "nope"}, `account "nope" is not configured`},
		{"another program", BayNewOptions{Dock: "labs", Agent: "codex", Account: "second"}, `account "second" is a claude login, and agent "codex" runs "codex"`},
		{"no folder", BayNewOptions{Dock: "labs", Agent: "claude", Account: "gone"}, "its folder /nonexistent/bay-account does not exist"},
		{"a shell", BayNewOptions{Dock: "labs", Shell: true, Account: "second"}, "an account is for an agent pane"},
	} {
		mock := eng.Tmux.(*tmux.Mock)
		mock.Reset()
		_, err := eng.BayNew(c.opts)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want %q", c.name, err, c.want)
		}
		for _, call := range mock.Calls {
			if call.Method == "NewWindow" || call.Method == "RespawnPane" {
				t.Errorf("%s: %s was called before the refusal", c.name, call.Method)
			}
		}
	}

	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Shell: true})
	if err != nil {
		t.Fatal(err)
	}
	err = eng.SurfaceAdd(SurfaceAddOptions{DockName: "labs", BayName: bay.ID, Type: manifest.SurfaceTypeShell, Account: "second"})
	if err == nil || !strings.Contains(err.Error(), "an account is for an agent pane") {
		t.Errorf("shell pane: err = %v", err)
	}
	if err := eng.CanStartAgent("labs", "claude", "nope"); err == nil {
		t.Error("CanStartAgent accepted an account that is not configured")
	}
}

// fakeLogins chooses the candidate whose account is pick, and records the
// candidates it was given.
type fakeLogins struct {
	pick  string
	calls [][]quota.Candidate
}

func (f *fakeLogins) Choose(_ context.Context, cands []quota.Candidate) (quota.Choice, bool) {
	f.calls = append(f.calls, cands)
	for _, c := range cands {
		if c.Account == f.pick {
			return quota.Choice{Candidate: c}, true
		}
	}
	return quota.Choice{}, false
}

// An agent started with no account starts under the login the chooser
// picks, from the default login and the configured accounts. A restored
// pane keeps the login it had.
func TestChooseAccount(t *testing.T) {
	eng, dir := accountEngine(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := os.Mkdir(home+"/.claude", 0o755); err != nil {
		t.Fatal(err)
	}
	logins := &fakeLogins{pick: "second"}
	eng.Logins = logins
	eng.Stderr = io.Discard
	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Agent: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	if got := agentSurface(t, eng, bay.ID).Account; got != "second" {
		t.Errorf("surface account = %q, want second", got)
	}
	want := []quota.Candidate{{Program: "claude", Login: home + "/.claude"}, {Program: "claude", Account: "second", Login: dir}}
	if len(logins.calls) != 1 || !slices.Equal(logins.calls[0], want) {
		t.Errorf("candidates = %+v, want %+v", logins.calls, want)
	}

	logins.calls = nil
	if err := eng.SurfaceAdd(SurfaceAddOptions{DockName: "labs", BayName: bay.ID, Type: manifest.SurfaceTypeAgent, Name: "again", Agent: "claude", Resume: true}); err != nil {
		t.Fatal(err)
	}
	if len(logins.calls) != 0 {
		t.Errorf("a resumed pane asked the chooser: %+v", logins.calls)
	}

	// With one login there is nothing to choose.
	delete(eng.Config.Accounts, "second")
	if _, err := eng.BayNew(BayNewOptions{Dock: "labs", Agent: "claude"}); err != nil {
		t.Fatal(err)
	}
	if len(logins.calls) != 0 {
		t.Errorf("one login asked the chooser: %+v", logins.calls)
	}
}

// An agent under a login other than the default keeps its memories in
// the default login's folder, named by --settings.
func TestLoginArgsShareMemory(t *testing.T) {
	eng, dir := accountEngine(t)
	var gotLogin string
	eng.SharedMemory = func(login, main, cwd string) (string, error) {
		gotLogin = login
		return "/main/projects/p/memory", nil
	}
	if _, err := eng.BayNew(BayNewOptions{Dock: "labs", Agent: "claude", Account: "second"}); err != nil {
		t.Fatal(err)
	}
	if gotLogin != dir {
		t.Errorf("shared memory asked for login %q, want %q", gotLogin, dir)
	}
	found := false
	for _, c := range eng.Tmux.(*tmux.Mock).Calls {
		if c.Method == "RespawnPane" && len(c.Args) >= 3 && strings.Contains(c.Args[2], `--settings '{"autoMemoryDirectory":"/main/projects/p/memory"}'`) {
			found = true
		}
	}
	if !found {
		t.Errorf("the agent was not started with the memory setting; calls=%+v", eng.Tmux.(*tmux.Mock).Calls)
	}
	if args := eng.loginArgs("claude", "", "/x"); args != nil {
		t.Errorf("default login args = %v, want none", args)
	}
}

type readingLogins struct {
	byLogin map[string]quota.Reading
	calls   [][]quota.Candidate
}

func (r *readingLogins) Choose(_ context.Context, cands []quota.Candidate) (quota.Choice, bool) {
	r.calls = append(r.calls, cands)
	bestIdx := -1
	for i, c := range cands {
		rd, ok := r.byLogin[c.Login]
		if !ok {
			continue
		}
		if bestIdx < 0 || rd.UsedPercent < r.byLogin[cands[bestIdx].Login].UsedPercent {
			bestIdx = i
		}
	}
	if bestIdx < 0 {
		return quota.Choice{}, false
	}
	c := cands[bestIdx]
	return quota.Choice{Candidate: c, Reading: r.byLogin[c.Login]}, true
}

func TestChooseAgentFallback(t *testing.T) {
	eng, secondDir := accountEngine(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, d := range []string{".claude", ".codex", ".codex2", ".gemini/antigravity-cli"} {
		if err := os.MkdirAll(filepath.Join(home, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	eng.Config.DefaultAgent = "claude"
	eng.Config.FallbackAgents = []string{"codex", "antigravity"}
	eng.Config.Accounts["codex2"] = config.AccountConfig{Program: "codex", ConfigDir: "~/.codex2"}
	eng.Stderr = io.Discard

	future := time.Now().Add(48 * time.Hour)
	claudeMain := filepath.Join(home, ".claude")
	codexMain := filepath.Join(home, ".codex")
	codexSecond := filepath.Join(home, ".codex2")

	// All Claude logins at >= 90%: implicit agent falls back to codex and picks
	// the codex login with lower usage.
	logins := &readingLogins{byLogin: map[string]quota.Reading{
		claudeMain:  {Program: "claude", Login: claudeMain, UsedPercent: 100, ResetsAt: future},
		secondDir:   {Program: "claude", Login: secondDir, UsedPercent: 95, ResetsAt: future},
		codexMain:   {Program: "codex", Login: codexMain, UsedPercent: 80, ResetsAt: future},
		codexSecond: {Program: "codex", Login: codexSecond, UsedPercent: 10, ResetsAt: future},
	}}
	eng.Logins = logins
	bay, err := eng.BayNew(BayNewOptions{Dock: "labs"})
	if err != nil {
		t.Fatal(err)
	}
	s := agentSurface(t, eng, bay.ID)
	if s.Agent == nil || *s.Agent != "codex" || s.Account != "codex2" {
		t.Errorf("fallback surface = agent %v account %q, want codex/codex2", s.Agent, s.Account)
	}

	// Explicit --agent claude stays on least-used Claude login instead of falling back.
	bay2, err := eng.BayNew(BayNewOptions{Dock: "labs", Agent: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	s2 := agentSurface(t, eng, bay2.ID)
	if s2.Agent == nil || *s2.Agent != "claude" || s2.Account != "second" {
		t.Errorf("explicit agent surface = agent %v account %q, want claude/second", s2.Agent, s2.Account)
	}

	// Disabled fallback_agents stays on Claude.
	eng.Config.FallbackAgents = []string{}
	bay3, err := eng.BayNew(BayNewOptions{Dock: "labs"})
	if err != nil {
		t.Fatal(err)
	}
	s3 := agentSurface(t, eng, bay3.ID)
	if s3.Agent == nil || *s3.Agent != "claude" || s3.Account != "second" {
		t.Errorf("disabled fallback surface = agent %v account %q, want claude/second", s3.Agent, s3.Account)
	}

	// Custom agent with no readable logins never falls back even when
	// fallback_agents is configured.
	eng.Config.Agents["pi"] = config.AgentConfig{Command: "pi"}
	eng.Config.Docks["labs"] = config.DockConfig{Agent: "pi"}
	eng.Config.FallbackAgents = []string{"codex"}
	logins.calls = nil
	bay4, err := eng.BayNew(BayNewOptions{Dock: "labs"})
	if err != nil {
		t.Fatal(err)
	}
	s4 := agentSurface(t, eng, bay4.ID)
	if s4.Agent == nil || *s4.Agent != "pi" || s4.Account != "" || len(logins.calls) != 0 {
		t.Errorf("custom agent = %v/%q calls=%d, want pi/\"\" with 0 calls", s4.Agent, s4.Account, len(logins.calls))
	}

	// SurfaceAdd rejects an unknown agent before reaching fallback logic.
	if err := eng.SurfaceAdd(SurfaceAddOptions{
		DockName: "labs", BayName: bay4.ID, Type: manifest.SurfaceTypeAgent,
		Name: "bad", Agent: "no-such-agent", AllowFallback: true, SplitDir: "v",
	}); err == nil || !strings.Contains(err.Error(), "unknown agent") {
		t.Errorf("unknown agent SurfaceAdd err = %v, want unknown agent", err)
	}
}

func TestChooseAccount_SingleConfiguredAccountKeepsDefaultEnv(t *testing.T) {
	eng, _ := accountEngine(t)
	home := t.TempDir()
	t.Setenv("HOME", home) // no ~/.claude, so only the single configured account exists
	logins := &fakeLogins{pick: "second"}
	eng.Logins = logins
	eng.Stderr = io.Discard

	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Agent: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	if got := agentSurface(t, eng, bay.ID).Account; got != "" {
		t.Errorf("single configured account = %q, want empty", got)
	}
	if len(logins.calls) != 0 {
		t.Errorf("single login without fallback called chooser: %+v", logins.calls)
	}
}

// Fallback to a program whose only login is a configured account (no default
// folder) keeps that account so CODEX_HOME is set for the launched agent.
func TestChooseAgentFallback_SingleConfiguredFallbackAccountKept(t *testing.T) {
	eng, secondDir := accountEngine(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	codexWork := filepath.Join(home, ".codex-work")
	for _, d := range []string{filepath.Join(home, ".claude"), codexWork} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	eng.Config.FallbackAgents = []string{"codex"}
	eng.Config.Accounts["cx"] = config.AccountConfig{Program: "codex", ConfigDir: "~/.codex-work"}
	eng.Stderr = io.Discard

	future := time.Now().Add(48 * time.Hour)
	claudeMain := filepath.Join(home, ".claude")
	eng.Logins = &readingLogins{byLogin: map[string]quota.Reading{
		claudeMain: {Program: "claude", Login: claudeMain, UsedPercent: 100, ResetsAt: future},
		secondDir:  {Program: "claude", Login: secondDir, UsedPercent: 95, ResetsAt: future},
		codexWork:  {Program: "codex", Login: codexWork, UsedPercent: 10, ResetsAt: future},
	}}

	bay, err := eng.BayNew(BayNewOptions{Dock: "labs"})
	if err != nil {
		t.Fatal(err)
	}
	s := agentSurface(t, eng, bay.ID)
	if s.Agent == nil || *s.Agent != "codex" || s.Account != "cx" {
		t.Fatalf("fallback surface = agent %v account %q, want codex/cx", s.Agent, s.Account)
	}
	foundEnv := false
	for _, c := range eng.Tmux.(*tmux.Mock).Calls {
		if c.Method != "RespawnPane" || len(c.Args) < 4 {
			continue
		}
		for _, env := range c.Args[3:] {
			if env == "CODEX_HOME="+codexWork {
				foundEnv = true
			}
		}
	}
	if !foundEnv {
		t.Errorf("fallback codex launch missing CODEX_HOME=%s; calls=%+v", codexWork, eng.Tmux.(*tmux.Mock).Calls)
	}
}
