package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/headless"
	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/manifest/manifesttest"
)

var headlessHelper struct {
	once sync.Once
	dir  string
	path string
	err  error
}

// runHeadlessFixture runs, and ends, a test binary that a headless test
// started as a command. It returns when the binary was not started so.
func runHeadlessFixture() {
	dir := os.Getenv("BAY_HEADLESS_TEST_DIR")
	if dir != "" && len(os.Args) > 1 {
		recordMoves = false
		args := os.Args[1:]
		switch args[0] {
		case "__headless_cli":
			runFixtureCLI(args[1:])
		case "_headless-run":
			name := "runner-" + filepath.Base(args[1])
			if err := os.WriteFile(filepath.Join(dir, name), fmt.Appendf(nil, "%d", os.Getpid()), 0o600); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			if os.Getenv("BAY_TEST_HOLD_RUNNER") == "1" {
				if err := exec.Command(os.Getenv("BAY_HEADLESS_TEST_HELPER"), "wait", "release-runner").Run(); err != nil {
					fmt.Fprintln(os.Stderr, err)
					os.Exit(1)
				}
			}
			runFixtureCLI(args)
		}
	}
}

func runFixtureCLI(args []string) {
	root := NewRootCmd("test")
	root.SetArgs(args)
	ensureMonitorFn = func() {
		if os.Getenv("BAY_TEST_FAKE_CLOSE") != "1" {
			panic("headless command attempted to start the monitor")
		}
	}
	if err := root.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	os.Exit(0)
}

func buildHeadlessHelper(t *testing.T) string {
	t.Helper()
	headlessHelper.once.Do(func() {
		dir, err := os.MkdirTemp("", "bay-headless-helper-")
		if err != nil {
			headlessHelper.err = err
			return
		}
		headlessHelper.dir = dir
		headlessHelper.path = filepath.Join(dir, "headless-helper")
		cmd := exec.Command("go", "build", "-race=false", "-o", headlessHelper.path, "./testdata/headless-helper")
		if out, err := cmd.CombinedOutput(); err != nil {
			headlessHelper.err = fmt.Errorf("building headless test helper: %w\n%s", err, out)
		}
	})
	if headlessHelper.err != nil {
		t.Fatal(headlessHelper.err)
	}
	return headlessHelper.path
}

type reviewFixture struct {
	t   *testing.T
	dir string
	exe string
	env []string
}

func newReviewFixture(t *testing.T, mode string, gate bool) reviewFixture {
	t.Helper()
	f := reviewFixture{t: t, dir: t.TempDir(), env: os.Environ()}
	var err error
	f.exe, err = os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	helper := buildHeadlessHelper(t)
	bin := filepath.Join(f.dir, "bin")
	for _, dir := range []string{bin, filepath.Join(f.dir, "worktree"), filepath.Join(f.dir, "data", "bay")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	names := []string{"codex", "claude"}
	if gate {
		names = append(names, "load-gate")
	}
	for _, name := range names {
		if err := os.Symlink(helper, filepath.Join(bin, name)); err != nil {
			t.Fatal(err)
		}
	}
	f.setenv("PATH", bin)
	f.setenv("XDG_DATA_HOME", filepath.Join(f.dir, "data"))
	f.setenv("XDG_CONFIG_HOME", filepath.Join(f.dir, "config"))
	f.setenv("CODEX_HOME", filepath.Join(f.dir, "codex-home"))
	f.setenv("DOCKET_STATE", filepath.Join(f.dir, "docket"))
	f.setenv("TMUX", "fixture-must-be-removed")
	f.setenv("TMUX_PANE", "%fixture")
	f.setenv("CLAUDE_CODE_SESSION_ID", "owner-fixture")
	f.setenv("CLAUDECODE", "1")
	f.setenv("CLAUDE_CODE_MESSAGING_SOCKET", "/owner/socket")
	f.setenv("CLAUDE_CODE_MESSAGING_TOKEN", "owner-token")
	f.setenv("BAY_HEADLESS_TEST_DIR", f.dir)
	f.setenv("BAY_HEADLESS_TEST_HELPER", helper)
	// Subprocesses still detect races and exit as soon as their work ends.
	f.setenv("GORACE", strings.TrimSpace(os.Getenv("GORACE")+" atexit_sleep_ms=0"))
	f.setenv("BAY_HEADLESS_TEST_MODE", mode)
	m := manifest.New()
	m.Docks = []manifest.Dock{{Name: "labs", Bays: []manifest.Bay{{
		ID: "b1001", Path: filepath.Join(f.dir, "worktree"), Type: manifest.BayTypeExternal,
	}}}}
	if err := manifesttest.Save(filepath.Join(f.dir, "data", "bay", "manifest.json"), m); err != nil {
		t.Fatal(err)
	}
	f.write("brief", "review this\n")
	t.Cleanup(func() {
		for _, name := range []string{"release", "release-child", "release-git", "release-runner", "cleanup"} {
			_ = os.WriteFile(filepath.Join(f.dir, name), nil, 0o600)
		}
	})
	return f
}

func (f *reviewFixture) setenv(key, value string) {
	f.env = append(f.env, key+"="+value)
}

func (f reviewFixture) write(name, value string) {
	f.t.Helper()
	if err := os.WriteFile(filepath.Join(f.dir, name), []byte(value), 0o600); err != nil {
		f.t.Fatal(err)
	}
}

func (f reviewFixture) command(args ...string) *exec.Cmd {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	f.t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, f.exe, append([]string{"__headless_cli"}, args...)...)
	cmd.Env = f.env
	cmd.Dir = filepath.Join(f.dir, "worktree")
	return cmd
}

func (f reviewFixture) start(args ...string) *exec.Cmd {
	opts := []string{"agent", "--headless", "--brief", filepath.Join(f.dir, "brief")}
	return f.command(append(opts, args...)...)
}

func (f reviewFixture) run(cmd *exec.Cmd, want string, success bool) string {
	f.t.Helper()
	out, err := cmd.CombinedOutput()
	if (err == nil) != success || !strings.Contains(string(out), want) {
		f.t.Fatalf("%q returned %q, %v. Want success=%v and %q", cmd.Args[2:], out, err, success, want)
	}
	return string(out)
}

func (f reviewFixture) show(name string) headless.Record {
	f.t.Helper()
	var r headless.Record
	if err := json.Unmarshal([]byte(f.run(f.command("agent", "show", name, "--json"), "", true)), &r); err != nil {
		f.t.Fatal(err)
	}
	return r
}

func (f reviewFixture) savedRecord(id string) headless.Record {
	f.t.Helper()
	var record headless.Record
	if err := json.Unmarshal([]byte(f.read(filepath.Join("data/bay/headless/reviews", id, "record.json"))), &record); err != nil {
		f.t.Fatal(err)
	}
	return record
}

func (f reviewFixture) read(name string) string {
	f.t.Helper()
	b, err := os.ReadFile(filepath.Join(f.dir, name))
	if err != nil {
		f.t.Fatal(err)
	}
	return string(b)
}

func eventually(t *testing.T, check func() bool) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if check() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("condition did not become true")
}

func (f reviewFixture) waitForFile(name string) {
	f.t.Helper()
	eventually(f.t, func() bool {
		_, err := os.Stat(filepath.Join(f.dir, name))
		return err == nil
	})
}

func (f reviewFixture) waitRunning(id string) {
	f.t.Helper()
	eventually(f.t, func() bool {
		r := f.savedRecord(id)
		return r.State == headless.Running && r.ConversationID == "review-thread"
	})
}

func (f reviewFixture) manifestPath() string {
	return filepath.Join(f.dir, "data", "bay", "manifest.json")
}

func TestHeadlessReviewSurvivesStarter(t *testing.T) {
	t.Parallel()
	f := newReviewFixture(t, "done", true)
	f.setenv("GIT_DIR", filepath.Join(f.dir, "irrelevant-git-dir"))
	f.setenv("BAY_HEADLESS_TEST_GIT_ENV", filepath.Join(f.dir, "irrelevant-git-dir"))
	brief := "--profile must be treated as review text\n" + strings.Repeat("large review brief\n", 60_000)
	f.write("brief", brief)
	start := f.command("agent", "codex", "--headless", "--brief", "-", "--role", "review", "--model", "model-test")
	start.Stdin = strings.NewReader(brief)
	if got := f.run(start, "r1", true); got != "r1\n" {
		t.Fatalf("starter output = %q", got)
	}
	f.waitForFile("at-gate")
	r := f.show("r1")
	if r.State != headless.Waiting || r.ConversationID != "" || r.Started != nil {
		t.Fatalf("review at gate = %+v", r)
	}
	f.write("admit", "")
	f.waitRunning("r1")
	r = f.savedRecord("r1")
	worktree, err := filepath.EvalSymlinks(filepath.Join(f.dir, "worktree"))
	if err != nil {
		t.Fatal(err)
	}
	if r.OwnerID != "owner-fixture" || r.Model != "model-test" || r.Role != "review" ||
		r.Program != "codex" || r.Dock != "labs" || r.BayID != "b1001" || r.Number != 1 ||
		r.Created.IsZero() || r.Started == nil || r.Worktree != worktree {
		t.Fatalf("record = %+v", r)
	}
	f.waitForFile("admitted")
	if events := f.read("data/bay/headless/reviews/r1/events.jsonl"); !strings.Contains(events, "thread.started") {
		t.Fatalf("live events = %q", events)
	}
	f.write("release", "")
	if got := f.run(f.command("agent", "wait", "r1", "--timeout", "30s"), r.ResultPath, true); got != r.ResultPath+"\n" {
		t.Fatalf("wait output = %q", got)
	}
	if got := f.run(f.command("agent", "wait", "r1", "--print"), "review result", true); got != "review result\n" {
		t.Fatalf("wait --print output = %q", got)
	}
	r = f.show("r1")
	if r.State != headless.Done || r.Ended == nil || r.ExitCode == nil || *r.ExitCode != 0 {
		t.Fatalf("finished review = %+v", r)
	}
	for _, path := range []string{r.BriefPath, r.EventsPath, r.StderrPath, r.ResultPath} {
		if info, err := os.Stat(path); err != nil || info.Size() == 0 {
			t.Fatalf("review file %s is unavailable or empty: %v", path, err)
		}
	}
	f.run(f.command("agent", "show", "r1"), r.ResultPath, true)
}

func TestHeadlessRoundFailure(t *testing.T) {
	for _, fixture := range []struct {
		mode, failure string
		exitCode      int
	}{
		{"empty", "review result is empty", 0},
		{"missing", "opening review result", 0},
		{"failed", "exit status 1", 1},
	} {
		t.Run(fixture.mode, func(t *testing.T) {
			t.Parallel()
			f := newReviewFixture(t, fixture.mode, false)
			f.run(f.start(), "r1\n", true)
			out := f.run(f.command("agent", "wait", "r1", "--print"), "review round failed", false)
			if fixture.mode == "failed" && !strings.HasPrefix(out, "partial result\n") {
				t.Fatalf("wait omitted the partial result: %s", out)
			}
			r := f.show("r1")
			if r.State != headless.Failed || !strings.Contains(r.Error, fixture.failure) ||
				r.ExitCode == nil || *r.ExitCode != fixture.exitCode {
				t.Fatalf("record = %+v", r)
			}
		})
	}
}

func TestHeadlessWaitAddsMissingNewline(t *testing.T) {
	t.Parallel()
	f := newReviewFixture(t, "no-newline", false)
	f.run(f.start(), "r1\n", true)
	f.write("release", "")
	if got := f.run(f.command("agent", "wait", "r1", "--print"), "review result", true); got != "review result\n" {
		t.Fatalf("wait output = %q, want a final newline", got)
	}
}

func TestHeadlessStopAtGate(t *testing.T) {
	t.Parallel()
	f := newReviewFixture(t, "gate", true)
	f.run(f.start("codex"), "r1\n", true)
	f.waitForFile("at-gate")
	f.run(f.command("agent", "stop", "r1"), "", true)
	f.run(f.command("agent", "wait", "r1"), "review round stopped", false)
	if r := f.show("r1"); r.State != headless.Stopped || r.Started != nil || r.ConversationID != "" || r.Ended == nil {
		t.Fatalf("review stopped at gate = %+v", r)
	}
}

func TestHeadlessGateFailure(t *testing.T) {
	t.Parallel()
	f := newReviewFixture(t, "gate-error", true)
	f.run(f.start("codex"), "r1\n", true)
	f.run(f.command("agent", "wait", "r1"), "checking load-gate: exit status 1", false)
}

func TestHeadlessStopRunning(t *testing.T) {
	t.Parallel()
	f := newReviewFixture(t, "stop", false)
	f.run(f.start(), "r1\n", true)
	f.waitRunning("r1")
	f.waitForFile("child-started")
	f.run(f.command("agent", "wait", "r1", "--timeout", "10s"), "timed out waiting for review r1", false)
	f.run(f.command("agent", "stop", "r1"), "", true)
	f.run(f.command("agent", "wait", "r1"), "review round stopped", false)
	if got := f.read("interrupted"); got != "codex" {
		t.Fatalf("interrupt received by %q", got)
	}
	f.write("release-child", "")
	f.waitForFile("child-ended")
}

func TestHeadlessStopEscalates(t *testing.T) {
	t.Parallel()
	f := newReviewFixture(t, "ignore", false)
	f.run(f.start(), "r1\n", true)
	f.waitRunning("r1")
	f.run(f.command("agent", "stop", "r1"), "", true)
	r := f.show("r1")
	if f.read("interrupted") != "codex" || r.State != headless.Stopped || r.ExitCode == nil || *r.ExitCode != -1 {
		t.Fatalf("review after stop = %+v", r)
	}
}

func TestHeadlessRefusals(t *testing.T) {
	t.Parallel()
	f := newReviewFixture(t, "empty", false)
	f.run(f.start("antigravity"), "--headless supports Codex and Claude only", false)
	f.run(f.start("claude", "--role", "implement"), "headless claude supports --role review only", false)
	f.run(f.start("claude", "--model", "--dangerously-skip-permissions"), "starts with -", false)
	f.run(f.start("--role", "other"), "supports --role review or implement", false)
	f.run(f.command("agent", "--headless"), "requires --brief", false)
	f.run(f.start("codex", "r5"), "looks like a round number", false)
	f.run(f.start("codex", "a:b"), "invalid name", false)

	cfg := filepath.Join(f.dir, "reserved.toml")
	for _, verb := range []string{"wait", "show", "ls", "stop", "bring-back"} {
		f.write("reserved.toml", fmt.Sprintf("[agents.%s]\ncommand = 'codex'\n", verb))
		f.run(f.command("--config", cfg, "agent", verb), "uses a reserved name", false)
	}
}

func TestHeadlessConcurrentCreate(t *testing.T) {
	t.Parallel()
	f := newReviewFixture(t, "empty", false)
	// Every existing review folder reserves its number, even without a record.
	if err := os.MkdirAll(filepath.Join(f.dir, "data/bay/headless/reviews/r9"), 0o700); err != nil {
		t.Fatal(err)
	}
	type outcome struct {
		output []byte
		err    error
	}
	const starts = 4
	done := make(chan outcome, starts)
	for range starts {
		cmd := f.start("codex", "--dock", "labs", "--bay", "b1001")
		go func() {
			out, err := cmd.CombinedOutput()
			done <- outcome{out, err}
		}()
	}
	var ids []string
	for range starts {
		got := <-done
		if got.err != nil {
			t.Errorf("start failed: %s %v", got.output, got.err)
			continue
		}
		ids = append(ids, strings.TrimSpace(string(got.output)))
	}
	slices.Sort(ids)
	if want := []string{"r10", "r11", "r12", "r13"}; !slices.Equal(ids, want) {
		t.Fatalf("review numbers = %v, want %v", ids, want)
	}
	for _, id := range ids {
		f.run(f.command("agent", "wait", id), "review result is empty", false)
	}
}

func TestHeadlessListScopesReviewsToBay(t *testing.T) {
	t.Parallel()
	f := newReviewFixture(t, "empty", false)
	if err := manifest.LockedUpdate(f.manifestPath(), func(m *manifest.Manifest) error {
		dock := m.FindDock("labs")
		dock.Bays[0].ID = "b1"
		return dock.AddBay(manifest.Bay{
			ID: "b1002", Path: filepath.Join(f.dir, "worktree"), Type: manifest.BayTypeExternal,
		})
	}); err != nil {
		t.Fatal(err)
	}
	f.run(f.start(), "r1\n", true)
	f.run(f.start("--bay", "b1002"), "r2\n", true)
	for _, id := range []string{"r1", "r2"} {
		f.run(f.command("agent", "wait", id), "review result is empty", false)
	}
	if err := manifest.LockedUpdate(f.manifestPath(), func(m *manifest.Manifest) error {
		m.FindDock("labs").Name = "renamed"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		args []string
		want []int
	}{
		{[]string{"agent", "ls", "--json"}, []int{1}},
		{[]string{"agent", "ls", "--all", "--json"}, []int{1, 2}},
	} {
		var records []headless.Record
		cmd := f.command(tc.args...)
		if len(tc.want) == 2 {
			cmd.Dir = f.dir
		}
		if err := json.Unmarshal([]byte(f.run(cmd, "", true)), &records); err != nil {
			t.Fatal(err)
		}
		got := make([]int, 0, len(records))
		for _, r := range records {
			got = append(got, r.Number)
		}
		if !slices.Equal(got, tc.want) {
			t.Fatalf("%v returned %v, want %v", tc.args, got, tc.want)
		}
	}
}

func reviewCloseFixture(t *testing.T, mode string) reviewFixture {
	t.Helper()
	f := newReviewFixture(t, mode, false)
	f.setenv("BAY_TEST_FAKE_CLOSE", "1")
	if err := os.Symlink(buildHeadlessHelper(t), filepath.Join(f.dir, "bin/git")); err != nil {
		t.Fatal(err)
	}
	if err := manifest.LockedUpdate(f.manifestPath(), func(m *manifest.Manifest) error {
		d := m.FindDock("labs")
		d.Path = f.dir
		d.Bays[0].Type = manifest.BayTypeWorktree
		d.Bays[0].Worktree = &manifest.WorktreeAttrs{}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return f
}

func TestHeadlessBrokenOffWait(t *testing.T) {
	t.Parallel()
	f := reviewCloseFixture(t, "running")
	f.run(f.start(), "r1\n", true)
	f.waitRunning("r1")
	if r := f.show("r1"); r.State != headless.Running {
		t.Fatalf("review with locked runner = %+v", r)
	}
	var pid int
	if _, err := fmt.Sscan(f.read("runner-r1"), &pid); err != nil || pid <= 0 {
		t.Fatalf("bad runner pid %d: %v", pid, err)
	}
	proc, err := os.FindProcess(pid)
	if err != nil {
		t.Fatal(err)
	}
	if err := proc.Kill(); err != nil {
		t.Fatal(err)
	}
	f.run(f.command("agent", "wait", "r1"), "review round broken-off", false)
	if r := f.savedRecord("r1"); r.State != headless.Running {
		t.Fatalf("on-disk record was modified after runner death: %+v", r)
	}
	f.run(f.command("agent", "stop", "r1"), "review r1 is not running", false)
	if _, err := os.Stat(filepath.Join(f.dir, "data/bay/headless/reviews/r1/stop")); !os.IsNotExist(err) {
		t.Fatalf("stop request written for dead runner: %v", err)
	}
	f.write("release-git", "")
	f.run(f.command("close", "b1001", "--dock", "labs", "--force"), "", true)
	f.write("release", "")
	f.waitForFile("data/bay/headless/reviews/r1/result.md")
}

func TestHeadlessCloseRejectsRunningReview(t *testing.T) {
	for _, alias := range []string{"same", "case", "symlink", "ancestor", "relative", "tilde"} {
		t.Run(alias, func(t *testing.T) {
			t.Parallel()
			f := reviewCloseFixture(t, "running")
			worktree := filepath.Join(f.dir, "worktree")
			closePath := worktree
			switch alias {
			case "case":
				closePath = filepath.Join(f.dir, "WORKTREE")
				if _, err := os.Stat(closePath); os.IsNotExist(err) {
					t.Skip("case-sensitive filesystem")
				} else if err != nil {
					t.Fatal(err)
				}
			case "symlink":
				closePath = filepath.Join(f.dir, "alias")
				if err := os.Symlink(worktree, closePath); err != nil {
					t.Fatal(err)
				}
			case "ancestor":
				closePath = f.dir
			case "relative":
				closePath = "worktree"
			case "tilde":
				closePath = homeRelativePath(t, worktree)
			}
			if err := manifest.LockedUpdate(f.manifestPath(), func(m *manifest.Manifest) error {
				return m.FindDock("labs").AddBay(manifest.Bay{
					ID: "b1002", Path: closePath, Type: manifest.BayTypeWorktree, Worktree: &manifest.WorktreeAttrs{},
				})
			}); err != nil {
				t.Fatal(err)
			}
			f.run(f.start("--bay", "b1001"), "r1\n", true)
			f.waitRunning("r1")
			f.run(f.command("close", "b1002", "--force"), "a review is running", false)
			f.run(f.command("dock", "close", "labs", "--force"), "a review is running", false)
			f.write("release", "")
			f.run(f.command("agent", "wait", "r1"), "result.md", true)
		})
	}
}

// The close lock stays in bay's process: git, and any program git
// starts, never holds it.
func TestReviewStartRefusedWhileClosingAndGitHoldsNoLock(t *testing.T) {
	t.Parallel()
	f := reviewCloseFixture(t, "empty")
	closer := f.command("close", "b1001", "--dock", "labs", "--force")
	if err := closer.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = closer.Process.Kill()
		_ = closer.Wait()
	}()
	f.waitForFile("git-removing")
	f.run(f.start(), "the bay is closing", false)
	r := f.show("r1")
	if r.State != headless.Failed || r.Error != "the bay is closing" || r.Started != nil {
		t.Fatalf("record while closing = %+v", r)
	}
	if err := closer.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = closer.Wait()
	// git is still running and holds no lock.
	store := headless.NewStore(f.manifestPath())
	if err := store.CheckClose(filepath.Join(f.dir, "worktree")); err != nil {
		t.Fatalf("git kept the close lock after bay's process ended: %v", err)
	}
	f.write("release-git", "")
}

func TestReviewStartRefusesSavedRelativeWorktree(t *testing.T) {
	t.Parallel()
	f := newReviewFixture(t, "empty", false)
	path := filepath.Join(f.dir, "data/bay/manifest.json")
	if err := manifest.LockedUpdate(path, func(m *manifest.Manifest) error {
		m.FindDock("labs").FindBayByID("b1001").Path = "."
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	f.run(f.start("--dock", "labs", "--bay", "b1001"), "absolute worktree path", false)
}

func homeRelativePath(t *testing.T, path string) string {
	t.Helper()
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	rel, err := filepath.Rel(home, path)
	if err != nil {
		t.Fatal(err)
	}
	return "~/" + rel
}

func TestHeadlessClosePassesSavedPathToGit(t *testing.T) {
	for _, spelling := range []string{"relative", "tilde"} {
		t.Run(spelling, func(t *testing.T) {
			t.Parallel()
			f := reviewCloseFixture(t, "empty")
			saved := "worktree"
			if spelling == "tilde" {
				saved = homeRelativePath(t, filepath.Join(f.dir, "worktree"))
			}
			if err := manifest.LockedUpdate(f.manifestPath(), func(m *manifest.Manifest) error {
				m.FindDock("labs").Bays[0].Path = saved
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			f.write("release-git", "")
			f.run(f.command("close", "b1001", "--dock", "labs", "--force"), "", true)
			if got := f.read("git-path"); got != saved {
				t.Fatalf("git received %q, want saved path %q", got, saved)
			}
		})
	}
}

func TestHeadlessTimedOutStartStopsLateRunner(t *testing.T) {
	t.Parallel()
	f := newReviewFixture(t, "empty", false)
	f.setenv("BAY_TEST_HOLD_RUNNER", "1")
	f.run(f.start(), "review r1 did not start within 10s", false)

	dir := filepath.Join(f.dir, "data", "bay", "headless", "reviews", "r1")
	if _, err := os.Stat(filepath.Join(dir, "stop")); err != nil {
		t.Fatalf("start timeout did not leave a stop request: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "record.json")); !os.IsNotExist(err) {
		t.Fatalf("runner already published its first record: %v", err)
	}
	f.write("release-runner", "")
	f.waitForFile("data/bay/headless/reviews/r1/record.json")
	f.run(f.command("agent", "wait", "r1"), "review round stopped", false)
	r := f.show("r1")
	if r.State != headless.Stopped || r.Started != nil || r.ConversationID != "" {
		t.Fatalf("late runner record = %+v", r)
	}
	if _, err := os.Stat(r.EventsPath); !os.IsNotExist(err) {
		t.Fatalf("late runner created the Codex event stream: %v", err)
	}
}

func TestHeadlessWaitEndsForUnpublishedReview(t *testing.T) {
	t.Parallel()
	f := newReviewFixture(t, "empty", false)
	dir := filepath.Join(f.dir, "data", "bay", "headless", "reviews", "r1")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Minute)
	if err := os.Chtimes(dir, old, old); err != nil {
		t.Fatal(err)
	}
	f.run(f.command("agent", "wait", "r1", "--timeout", "15s"), "review round broken-off (the runner did not start)", false)
	f.run(f.command("agent", "ls", "--all"), "r1\tbroken-off", true)
	if r := f.show("r1"); r.State != headless.BrokenOff || r.Error != "the runner did not start" {
		t.Fatalf("unpublished review = %+v", r)
	}
}

func TestHeadlessNamedAgent(t *testing.T) {
	t.Parallel()
	f := newReviewFixture(t, "done", false)
	if err := manifest.LockedUpdate(f.manifestPath(), func(m *manifest.Manifest) error {
		b := &m.FindDock("labs").Bays[0]
		b.Item = "my-item"
		b.Surfaces = append(b.Surfaces, manifest.Surface{Name: "editor", Type: manifest.SurfaceTypeShell})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	f.run(f.start("codex", "editor"), "has a pane named editor", false)
	f.run(f.start("codex", "reviewer", "--model", "model-test"), "r1\n", true)
	f.run(f.start("codex", "reviewer", "--model", "model-test"), "review r1 of this bay is named reviewer and has not finished", false)
	f.waitRunning("r1")
	f.run(f.command("agent", "ls"), "r1\trunning\tlabs/b1001\treview\treviewer\tmodel-test\n", true)
	f.write("release", "")
	r := f.show("r1")
	f.run(f.command("agent", "wait", "my-item/reviewer"), r.ResultPath, true)
	if r := f.show("r1"); r.Name != "reviewer" {
		t.Fatalf("record name = %q", r.Name)
	}
	// A finished agent's name can be given to a new round, which the name
	// then means.
	if err := os.Remove(filepath.Join(f.dir, "release")); err != nil {
		t.Fatal(err)
	}
	f.run(f.start("codex", "reviewer", "--model", "model-test"), "r2\n", true)
	f.run(f.command("agent", "show", "reviewer"), "data/bay/headless/reviews/r2/", true)
	f.run(f.command("agent", "show", "my-item/other"), "no headless agent named other in bay labs:b1001", false)
	f.run(f.command("agent", "show", "other-item/reviewer"), "no bay works on item other-item", false)
	f.write("release", "")
	f.run(f.command("agent", "wait", "my-item/reviewer"), "reviews/r2/result.md", true)
}

func TestHeadlessClaudeReview(t *testing.T) {
	t.Parallel()
	f := newReviewFixture(t, "done", false)
	f.run(f.start("claude", "--model", "model-test"), "r1\n", true)
	eventually(t, func() bool {
		r := f.savedRecord("r1")
		return r.State == headless.Running && r.ConversationID == "claude-session" && r.Program == "claude"
	})
	f.write("release", "")
	if got := f.run(f.command("agent", "wait", "r1", "--print"), "claude result", true); got != "claude result\n" {
		t.Fatalf("wait --print = %q", got)
	}
	if r := f.show("r1"); r.State != headless.Done || r.ExitCode == nil || *r.ExitCode != 0 {
		t.Fatalf("finished Claude round = %+v", r)
	}
}

func TestHeadlessClaudeReviewError(t *testing.T) {
	t.Parallel()
	f := newReviewFixture(t, "done", false)
	f.write("claude-error", "")
	f.run(f.start("claude", "--model", "model-test"), "r1\n", true)
	f.write("release", "")
	f.run(f.command("agent", "wait", "r1", "--print"), "partial claude result", false)
	if r := f.show("r1"); r.State != headless.Failed {
		t.Fatalf("failed Claude round = %+v", r)
	}
}
