package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/detach"
	"github.com/commonfabric/bay/internal/headless"
	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/manifest/manifesttest"
	"golang.org/x/sys/unix"
)

var headlessHelper struct {
	once sync.Once
	dir  string
	path string
	err  error
}

func TestMain(m *testing.M) {
	dir := os.Getenv("BAY_HEADLESS_TEST_DIR")
	if dir != "" && len(os.Args) > 1 {
		args := os.Args[1:]
		switch args[0] {
		case "__headless_cli":
			runFixtureCLI(args[1:])
		case "_headless-run", "_headless-exec":
			if folder := os.Getenv("BAY_TEST_READY_DIRECTORY"); folder != "" && args[0] == "_headless-run" {
				ready := os.NewFile(3, "fixture-ready")
				_, _ = io.WriteString(ready, folder)
				_ = ready.Close()
				os.Exit(0)
			}
			sid, err := unix.Getsid(0)
			if err == nil && args[0] == "_headless-run" {
				err = os.WriteFile(filepath.Join(dir, "runner-session"), fmt.Appendf(nil, "%d %d", os.Getpid(), sid), 0o600)
			}
			if err == nil && args[0] == "_headless-run" && os.Getenv("BAY_TEST_HOLD_BEFORE_READY") == "1" {
				err = exec.Command(os.Getenv("BAY_HEADLESS_TEST_HELPER"), "wait", "allow-ready").Run()
			}
			if err == nil {
				err = exec.Command(os.Getenv("BAY_HEADLESS_TEST_HELPER"), "register",
					strconv.Itoa(os.Getpid()), strconv.Itoa(os.Getppid())).Run()
			}
			if err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			runFixtureCLI(args)
		}
	}
	code := m.Run()
	if headlessHelper.dir != "" {
		_ = os.RemoveAll(headlessHelper.dir)
	}
	os.Exit(code)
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
	if args[0] == "agent" && strings.Contains(strings.Join(args, " "), "--headless") && os.Getenv("BAY_TEST_HOLD_AFTER_GO") == "1" {
		_ = os.WriteFile(filepath.Join(os.Getenv("BAY_HEADLESS_TEST_DIR"), "go-sent"), nil, 0o600)
		_ = exec.Command(os.Getenv("BAY_HEADLESS_TEST_HELPER"), "wait", "cleanup").Run()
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
	names := []string{"codex", "ps"}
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
	f.setenv("BAY_HEADLESS_TEST_DIR", f.dir)
	f.setenv("BAY_HEADLESS_TEST_HELPER", helper)
	// Subprocesses still detect races and exit as soon as their work ends.
	f.setenv("GORACE", strings.TrimSpace(os.Getenv("GORACE")+" atexit_sleep_ms=0"))
	f.setenv("BAY_HEADLESS_TEST_MODE", mode)
	m := manifest.New()
	m.Docks = []manifest.Dock{{Name: "labs", Bays: []manifest.Bay{{
		ID: "b1001", Path: filepath.Join(f.dir, "worktree"), Type: manifest.BayTypeExternal,
		Surfaces: []manifest.Surface{{ID: 1, Name: "pane-agent", Type: manifest.SurfaceTypeAgent}},
	}}}}
	if err := manifesttest.Save(filepath.Join(f.dir, "data", "bay", "manifest.json"), m); err != nil {
		t.Fatal(err)
	}
	f.write("brief", "review this\n")
	t.Cleanup(func() { _ = os.WriteFile(filepath.Join(f.dir, "cleanup"), nil, 0o600) })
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
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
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
	if err := json.Unmarshal([]byte(f.run(f.command("agent", "show", name), "", true)), &r); err != nil {
		f.t.Fatal(err)
	}
	return r
}

// Read the atomically published record without starting bay or reading ps.
func (f reviewFixture) savedRecord(name string) headless.Record {
	f.t.Helper()
	var store struct{ Agents []headless.Record }
	if err := json.Unmarshal([]byte(f.read("data/bay/headless.json")), &store); err != nil {
		f.t.Fatal(err)
	}
	for _, record := range store.Agents {
		if record.Name == name {
			return record
		}
	}
	f.t.Fatalf("headless agent %q missing", name)
	return headless.Record{}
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

func TestHeadlessReviewSurvivesStarter(t *testing.T) {
	t.Parallel()
	f := newReviewFixture(t, "done", true)
	out := f.run(f.start("codex", "review", "--role", "review", "--model", "model-test"), "review", true)
	if out != "review\n" {
		t.Fatalf("starter output = %q", out)
	}
	eventually(t, func() bool {
		_, err := os.Stat(filepath.Join(f.dir, "at-gate"))
		return err == nil
	})
	var pid, sid int
	fmt.Sscan(f.read("runner-session"), &pid, &sid)
	if pid <= 0 || pid != sid {
		t.Fatalf("runner pid %d, session %d", pid, sid)
	}
	r := f.show("review")
	if r.Latest().State != headless.Waiting || r.ConversationID != "" {
		t.Fatalf("agent at gate = %+v; round %+v", r, r.Latest())
	}
	f.run(f.command("agent", "end", "review"), "round in progress", false)
	f.write("admit", "")
	eventually(t, func() bool {
		r = f.savedRecord("review")
		return r.ConversationID == "review-thread" && r.Latest().State == headless.Running
	})
	output, err := os.ReadFile(r.Latest().Output)
	if err != nil || !strings.Contains(string(output), "thread.started") {
		t.Fatalf("live transcript = %s, %v", output, err)
	}
	if r.OwnerID != "owner-fixture" || r.Model != "model-test" || r.Role != "review" || r.Program != "codex" || r.Dock != "labs" || r.BayID != "b1001" || r.Number <= 0 || r.Latest().Start.IsZero() || r.Latest().RunnerStart.IsZero() || r.Worktree != headless.WorktreePath(filepath.Join(f.dir, "worktree")) {
		t.Fatalf("record = %+v", r)
	}
	wait := f.command("agent", "wait", "review")
	var outputFromWait bytes.Buffer
	wait.Stdout, wait.Stderr = &outputFromWait, &outputFromWait
	if err := wait.Start(); err != nil {
		t.Fatal(err)
	}
	waited := make(chan string, 1)
	go func() {
		err := wait.Wait()
		out := outputFromWait.String()
		if err != nil {
			out += err.Error()
		}
		waited <- out
	}()
	waitSamples := filepath.Join(f.dir, fmt.Sprintf("ps-%d-*", wait.Process.Pid))
	eventually(t, func() bool {
		snapshots, _ := filepath.Glob(waitSamples)
		return len(snapshots) == 1
	})
	select {
	case out := <-waited:
		t.Fatalf("wait finished before Codex replied: %s", out)
	case <-time.After(600 * time.Millisecond):
	}
	snapshots, err := filepath.Glob(waitSamples)
	if err != nil || len(snapshots) != 1 {
		t.Fatalf("wait read the process table %d times before completion, want 1 (%v)", len(snapshots), err)
	}
	f.write("release", "")
	if got := <-waited; got != "review result\n" {
		t.Fatalf("wait = %q", got)
	}
	r = f.show("review")
	if r.Latest().State != headless.Done || r.Latest().End.IsZero() {
		t.Fatalf("finished round = %+v", r.Latest())
	}
	f.run(f.command("agent", "end", "review"), "", true)
	var listed []headless.Record
	if err := json.Unmarshal([]byte(f.run(f.command("agent", "ls", "--json"), "", true)), &listed); err != nil || len(listed) != 1 || listed[0].State != headless.Ended {
		t.Fatalf("ended records = %+v, %v", listed, err)
	}
	for _, path := range []string{r.Latest().Brief, r.Latest().Output, r.Latest().Error, r.Latest().Result} {
		if info, err := os.Stat(path); err != nil || info.Size() == 0 {
			t.Fatalf("file %s was not kept with its contents: %v", path, err)
		}
	}
	f.run(f.command("agent", "reopen", "review"), "", true)
	if got := f.show("review"); got.State != headless.Open || got.Number != r.Number || got.Latest().State != headless.Done {
		t.Fatalf("reopened record = %+v", got)
	}
}

func TestHeadlessRoundFailure(t *testing.T) {
	for _, mode := range []string{"empty", "failed"} {
		t.Run(mode, func(t *testing.T) {
			f := newReviewFixture(t, mode, false)
			f.run(f.start(), "review\n", true)
			f.run(f.command("agent", "wait", "review"), "review round failed", false)
			r := f.show("review")
			log, err := os.ReadFile(r.Latest().Error)
			want := "review result is empty"
			if mode == "failed" {
				want = "fake Codex failed"
			}
			if err != nil || !strings.Contains(string(log), want) {
				t.Fatalf("error log = %q, %v. Want %q", log, err, want)
			}
		})
	}
}

func TestHeadlessStopAtGate(t *testing.T) {
	f := newReviewFixture(t, "gate", true)
	f.run(f.start("codex", "review"), "review", true)
	eventually(t, func() bool {
		_, err := os.Stat(filepath.Join(f.dir, "at-gate"))
		return err == nil
	})
	f.run(f.command("agent", "stop", "review"), "", true)
	f.run(f.command("agent", "wait", "review"), "review round stopped", false)
	if got := f.read("interrupted"); got != "gate" || f.show("review").ConversationID != "" {
		t.Fatalf("gate stop was processed by %q", got)
	}
}

func TestHeadlessStopReparentedChild(t *testing.T) {
	f := newReviewFixture(t, "child", false)
	f.run(f.start("codex", "review"), "review", true)
	eventually(t, func() bool { return f.savedRecord("review").ConversationID == "review-thread" })
	f.write("spawn-child", "")
	eventually(t, func() bool {
		_, err := os.Stat(filepath.Join(f.dir, "child"))
		return err == nil
	})
	var pid, pgid int
	fmt.Sscan(f.read("child"), &pid, &pgid)
	if pid <= 0 || pid != pgid {
		t.Fatalf("child pid %d, process group %d", pid, pgid)
	}
	// The child must resist a hangup and remain in its own process group.
	if err := syscall.Kill(pid, syscall.SIGHUP); err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	f.run(f.command("agent", "stop", "review"), "", true)
	interrupted, err := os.Stat(filepath.Join(f.dir, "interrupted"))
	if err != nil {
		t.Fatal(err)
	}
	if elapsed := interrupted.ModTime().Sub(started); elapsed > 200*time.Millisecond {
		t.Fatalf("Codex got SIGINT after %s, want within 200 ms", elapsed)
	}
	if got := f.read("interrupted"); got != "codex" {
		t.Fatalf("SIGINT was processed by %q", got)
	}
	eventually(t, func() bool { return syscall.Kill(pid, 0) == syscall.ESRCH })
}

func TestHeadlessRefusalsAndCompletion(t *testing.T) {
	f := newReviewFixture(t, "empty", false)
	for _, program := range []string{"claude", "antigravity"} {
		f.run(f.start(program), "--headless supports Codex only", false)
	}
	f.run(f.start("--role", "implement"), "supports only --role review", false)
	f.run(f.command("agent", "--headless"), "requires --brief", false)
	f.run(f.start("codex", "pane-agent"), "in use by a surface", false)
	f.run(f.command("agent", "wait", "pane-agent"), "runs in a pane", false)

	cfg := filepath.Join(f.dir, "reserved.toml")
	f.write("reserved.toml", "[agents.wait]\ncommand = 'fake'\n[agents.ls]\nextends = 'claude'\nmodel = 'fake'\n")
	f.run(f.command("--config", cfg, "agent", "wait"), "rename it in your bay config", false)
	f.run(f.command("--config", cfg, "agent", "ls", "--json"), "rename it in your bay config", false)
	f.run(f.start(), "review", true)
	f.run(f.command("agent", "wait", "review"), "review round failed", false)
	f.run(f.command("__complete", "agent", "wait", "re"), "review\topen", true)
	f.run(f.command("__complete", "agent", "--headless", "--role", ""), "review", true)
}

func TestHeadlessConcurrentCreate(t *testing.T) {
	f := newReviewFixture(t, "empty", false)
	type outcome struct {
		output []byte
		err    error
	}
	done := make(chan outcome, 2)
	for range 2 {
		go func() {
			out, err := f.start("codex", "review").CombinedOutput()
			done <- outcome{out, err}
		}()
	}
	successes := 0
	for range 2 {
		got := <-done
		if got.err == nil {
			successes++
		} else if !strings.Contains(string(got.output), "in use by an open headless agent") {
			t.Fatalf("unexpected create error: %s %v", got.output, got.err)
		}
	}
	if successes != 1 {
		t.Fatalf("created %d agents with the same name", successes)
	}
	f.run(f.command("agent", "wait", "review"), "review round failed", false)
}

func TestHeadlessBrokenOffWait(t *testing.T) {
	f := newReviewFixture(t, "empty", false)
	path := filepath.Join(f.dir, "data", "bay", "headless.json")
	data := fmt.Sprintf(`{"agents":[{"number":1,"name":"lost","dock":"labs","bay_id":"b1001","worktree":%q,"state":"open","rounds":[{"state":"running","runner_pid":1234,"runner_start":"2026-01-02T00:00:00Z"}]}]}`, filepath.Join(f.dir, "worktree"))
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	f.run(f.command("agent", "wait", "lost"), "round broken-off", false)
	f.run(f.command("agent", "end", "lost"), "", true)
}

func TestHeadlessStopEscalates(t *testing.T) {
	t.Parallel()
	f := newReviewFixture(t, "ignore", false)
	f.run(f.start("codex", "review"), "review", true)
	eventually(t, func() bool {
		_, err := os.Stat(filepath.Join(f.dir, "child"))
		return err == nil
	})
	begin := time.Now()
	f.run(f.command("agent", "stop", "review"), "", true)
	elapsed := time.Since(begin)
	if elapsed < 10*time.Second || elapsed >= 16*time.Second {
		t.Fatalf("stop took %s, want about ten seconds", elapsed)
	}
	if got := f.read("interrupted"); got != "codex" {
		t.Fatalf("SIGINT was processed by %q", got)
	}
}

func TestHeadlessWaitWakesIfRunnerDies(t *testing.T) {
	f := newReviewFixture(t, "crash", false)
	f.run(f.start("codex", "review"), "review", true)
	var pid int
	eventually(t, func() bool {
		r := f.savedRecord("review")
		pid = r.Latest().RunnerPID
		return r.ConversationID == "review-thread" && r.Latest().State == headless.Running
	})
	wait := f.command("agent", "wait", "review")
	var output bytes.Buffer
	wait.Stdout, wait.Stderr = &output, &output
	if err := wait.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- wait.Wait() }()
	eventually(t, func() bool {
		paths, _ := filepath.Glob(filepath.Join(f.dir, fmt.Sprintf("ps-%d-*", wait.Process.Pid)))
		return len(paths) == 1
	})
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	defer f.write("release", "")
	select {
	case err := <-done:
		if err == nil || !strings.Contains(output.String(), "round broken-off") {
			t.Fatalf("wait after runner death = %q, %v", output.String(), err)
		}
	case <-time.After(30 * time.Second):
		_ = wait.Process.Kill()
		t.Fatal("wait stayed blocked after the runner died")
	}
}

func TestHeadlessDefaultNameSkipsSurfacesAndOpenAgents(t *testing.T) {
	f := newReviewFixture(t, "empty", false)
	path := filepath.Join(f.dir, "data/bay/manifest.json")
	if err := manifest.LockedUpdate(path, func(m *manifest.Manifest) error {
		bay := m.FindDock("labs").FindBayByID("b1001")
		_, err := bay.AddSurface(manifest.Surface{Name: "review", Type: manifest.SurfaceTypeShell})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	f.run(f.start(), "review-2\n", true)
	f.run(f.start("codex"), "review-3\n", true)
	f.run(f.start("codex", "review"), "in use by a surface", false)
	f.run(f.start("codex", "review-2"), "in use by an open headless agent", false)
	for _, name := range []string{"review-2", "review-3"} {
		f.run(f.command("agent", "wait", name), "review round failed", false)
	}
	f.run(f.command("agent", "end", "review-2"), "", true)
	f.run(f.start(), "review-2\n", true)
	f.run(f.command("agent", "wait", "review-2"), "review round failed", false)
}

func TestHeadlessWaitAddsMissingNewline(t *testing.T) {
	f := newReviewFixture(t, "no-newline", false)
	f.run(f.start(), "review\n", true)
	f.write("release", "")
	if got := f.run(f.command("agent", "wait", "review"), "review result", true); got != "review result\n" {
		t.Fatalf("wait output = %q, want a final newline", got)
	}
}

func TestHeadlessProcessSampling(t *testing.T) {
	t.Parallel()
	f := newReviewFixture(t, "steady", false)
	f.run(f.start(), "review\n", true)
	r := f.savedRecord("review")
	var samples []time.Time
	eventually(t, func() bool {
		paths, err := filepath.Glob(filepath.Join(f.dir, fmt.Sprintf("ps-%d-*", r.Latest().RunnerPID)))
		if err != nil {
			t.Fatal(err)
		}
		samples = samples[:0]
		for _, path := range paths {
			info, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			samples = append(samples, info.ModTime())
		}
		return len(samples) >= 3
	})
	slices.SortFunc(samples, time.Time.Compare)
	// The runner reads its identity, then the launched program's identity.
	// The next snapshot is the first periodic sample.
	if elapsed := samples[2].Sub(samples[1]); elapsed < 400*time.Millisecond || elapsed > time.Second {
		t.Fatalf("first periodic process sample after %s, want about 500 ms", elapsed)
	}
	f.write("release", "")
	f.run(f.command("agent", "wait", "review"), "review result\n", true)
}

func TestHeadlessPathIdentityIgnoresDockName(t *testing.T) {
	f := newReviewFixture(t, "empty", false)
	f.run(f.start(), "review", true)
	f.run(f.command("agent", "wait", "review"), "round failed", false)
	if err := manifest.LockedUpdate(filepath.Join(f.dir, "data/bay/manifest.json"), func(m *manifest.Manifest) error {
		m.Docks[0].Name = "renamed"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	f.run(f.command("agent", "show", "review"), "review", true)
}

func TestHeadlessHomeReviewsStayWithCheckout(t *testing.T) {
	f := newReviewFixture(t, "empty", false)
	file := filepath.Join(f.dir, "worktree")
	record := fmt.Sprintf(`{"agents":[{"number":1,"name":"review","dock":"labs","bay_id":"home","worktree":%q,"state":"open","rounds":[{"state":"done"}]}]}`, file+"-old")
	f.write("data/bay/headless.json", record)
	if err := manifest.LockedUpdate(filepath.Join(f.dir, "data/bay/manifest.json"), func(m *manifest.Manifest) error {
		m.Docks[0].Path = file
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	out := f.run(f.command("agent", "ls", "--bay", "home", "--dock", "labs", "--json"), "", true)
	if out != "[]\n" {
		t.Fatalf("home inherited another checkout's records: %s", out)
	}
}

func TestHeadlessStopAfterRunnerDies(t *testing.T) {
	t.Parallel()
	f := newReviewFixture(t, "child", false)
	f.run(f.start(), "review", true)
	eventually(t, func() bool { return f.savedRecord("review").ConversationID != "" })
	f.write("spawn-child", "")
	childFile := filepath.Join(f.dir, "child")
	eventually(t, func() bool { _, err := os.Stat(childFile); return err == nil })
	var child int
	fmt.Sscan(f.read("child"), &child)
	if child <= 0 {
		t.Fatal("missing child PID")
	}
	time.Sleep(700 * time.Millisecond) // Allow the runner to record a descendant.
	record := f.savedRecord("review")
	pid := record.Latest().RunnerPID
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() bool { return syscall.Kill(pid, 0) == syscall.ESRCH })
	f.run(f.command("agent", "end", "review"), "stop it", false)
	f.run(f.command("agent", "stop", "review"), fmt.Sprint(child), true)
	eventually(t, func() bool { return syscall.Kill(child, 0) == syscall.ESRCH })
}

func TestHeadlessWaitAndStopPreferPane(t *testing.T) {
	t.Parallel()
	f := newReviewFixture(t, "no-newline", false)
	f.run(f.start(), "review", true)
	f.write("release", "")
	f.run(f.command("agent", "wait", "review"), "review result", true)
	f.run(f.command("agent", "end", "review"), "", true)
	if err := manifest.LockedUpdate(filepath.Join(f.dir, "data/bay/manifest.json"), func(m *manifest.Manifest) error {
		_, err := m.Docks[0].Bays[0].AddSurface(manifest.Surface{Name: "review", Type: manifest.SurfaceTypeShell})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	for _, verb := range []string{"wait", "stop"} {
		f.run(f.command("agent", verb, "review"), "runs in a pane", false)
	}
}

func TestHeadlessDisabledCodex(t *testing.T) {
	f := newReviewFixture(t, "empty", false)
	f.write("disabled.toml", "[agents.codex]\ndisabled = true\n")
	f.run(f.start("--config", filepath.Join(f.dir, "disabled.toml")), "disabled", false)
}

func TestHeadlessExpandedHome(t *testing.T) {
	f := newReviewFixture(t, "no-newline", false)
	f.setenv("HOME", f.dir)
	if err := manifest.LockedUpdate(filepath.Join(f.dir, "data/bay/manifest.json"), func(m *manifest.Manifest) error {
		m.Docks[0].Path = "~/worktree"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	f.run(f.start("--bay", "home", "--dock", "labs"), "review", true)
	f.write("release", "")
	f.run(f.command("agent", "wait", "review", "--bay", "home", "--dock", "labs"), "review result", true)
}

func TestHeadlessLargeBrief(t *testing.T) {
	t.Parallel()
	f := newReviewFixture(t, "no-newline", false)
	f.write("brief", strings.Repeat("review this\n", 30000))
	f.run(f.start(), "review", true)
	f.write("release", "")
	f.run(f.command("agent", "wait", "review"), "review result", true)
}

func TestHeadlessCompletionPrefersOpenRecord(t *testing.T) {
	t.Parallel()
	f := newReviewFixture(t, "empty", false)
	for i := range 2 {
		f.run(f.start(), "review", true)
		f.run(f.command("agent", "wait", "review"), "round failed", false)
		if i == 0 {
			f.run(f.command("agent", "end", "review"), "", true)
		}
	}
	f.run(f.command("__complete", "agent", "show", "re"), "review\topen", true)
}

func TestHeadlessStarterDeathDuringProbe(t *testing.T) {
	f := newReviewFixture(t, "empty", false)
	f.write("hold-starter-ps", "")
	starter := f.start()
	if err := starter.Start(); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() bool { _, err := os.Stat(filepath.Join(f.dir, "starter-ps")); return err == nil })
	// The process probe can block without holding the manifest lock.
	err := manifest.LockedUpdateMaybeWithin(filepath.Join(f.dir, "data/bay/manifest.json"), 100*time.Millisecond,
		func(*manifest.Manifest) (bool, error) { return false, nil })
	if killErr := starter.Process.Kill(); killErr != nil {
		t.Fatal(killErr)
	}
	_ = starter.Wait()
	f.write("release-ps", "")
	if err != nil {
		t.Errorf("manifest unavailable during startup probe: %v", err)
	}
	eventually(t, func() bool {
		dirs, _ := filepath.Glob(filepath.Join(f.dir, "data/bay/headless-round-*"))
		probes, _ := filepath.Glob(filepath.Join(f.dir, fmt.Sprintf("ps-%d-*", starter.Process.Pid)))
		return len(dirs) == 0 && len(probes) == 1
	})
}

func TestHeadlessStopFailsWhileProgramStillReportedAlive(t *testing.T) {
	t.Parallel()
	f := newReviewFixture(t, "stubborn", false)
	f.run(f.start(), "review", true)
	eventually(t, func() bool { _, err := os.Stat(filepath.Join(f.dir, "child")); return err == nil })
	f.run(f.command("agent", "stop", "review"), "did not exit", false)
	if r := f.savedRecord("review"); r.Latest().State != headless.Failed {
		t.Fatalf("round state = %s, want failed", r.Latest().State)
	}
	f.run(f.command("agent", "end", "review"), "stop it", false)
}

func TestHeadlessLiveCloserBlocksStartAndReopen(t *testing.T) {
	t.Parallel()
	f := newReviewFixture(t, "empty", false)
	f.run(f.start(), "review", true)
	f.run(f.command("agent", "wait", "review"), "round failed", false)
	f.run(f.command("agent", "end", "review"), "", true)

	store := headless.NewStore(filepath.Join(f.dir, "data/bay/manifest.json"))
	lock, err := store.BeginClose(filepath.Join(f.dir, "worktree"))
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	f.run(f.start(), "is closing", false)
	f.run(f.command("agent", "reopen", "review"), "is closing", false)
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	f.run(f.command("agent", "reopen", "review"), "", true)
	f.run(f.start(), "review-2", true)
	f.run(f.command("agent", "wait", "review-2"), "round failed", false)
}

func TestHeadlessStarterDeathWhileWaitingForManifest(t *testing.T) {
	f := newReviewFixture(t, "empty", false)
	path := filepath.Join(f.dir, "data/bay/manifest.json")
	if err := manifest.WithLock(path, func() error {
		starter := f.start()
		if err := starter.Start(); err != nil {
			return err
		}
		eventually(t, func() bool {
			probes, _ := filepath.Glob(filepath.Join(f.dir, fmt.Sprintf("ps-%d-*", starter.Process.Pid)))
			return len(probes) == 1
		})
		if err := starter.Process.Kill(); err != nil {
			return err
		}
		_ = starter.Wait()
		eventually(t, func() bool {
			dirs, _ := filepath.Glob(filepath.Join(f.dir, "data/bay/headless-round-*"))
			return len(dirs) == 0
		})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestHeadlessPublishedRunnerAbortsWithoutGo(t *testing.T) {
	f := newReviewFixture(t, "empty", false)
	ready, readyWrite, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer ready.Close()
	permit, permitWrite, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer permitWrite.Close()
	path := filepath.Join(f.dir, "data/bay/manifest.json")
	cmd := exec.Command(f.exe, "_headless-run", path)
	cmd.Env = f.env
	cmd.ExtraFiles = []*os.File{readyWrite, permit}
	if err := detach.Start(cmd); err != nil {
		t.Fatal(err)
	}
	readyWrite.Close()
	permit.Close()
	if err := ready.SetReadDeadline(time.Now().Add(30 * time.Second)); err != nil {
		t.Fatal(err)
	}
	dir, err := io.ReadAll(ready)
	if err != nil {
		t.Fatal(err)
	}
	brief := filepath.Join(string(dir), "brief.txt")
	if err := os.WriteFile(brief, []byte("unapproved"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.write("data/bay/headless.json", fmt.Sprintf(`{"agents":[{"number":1,"name":"review","dock":"labs","bay_id":"b1001","worktree":%q,"state":"open","rounds":[{"state":"waiting","brief_path":%q,"runner_pid":%d}]}]}`, filepath.Join(f.dir, "worktree"), brief, cmd.Process.Pid))
	// This is the state a killed starter leaves after committing the record
	// and before sending approval.
	permitWrite.Close()
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(string(dir)); !os.IsNotExist(err) {
		t.Fatalf("unapproved brief directory remains: %v", err)
	}
	f.run(f.command("agent", "wait", "review"), "broken-off", false)
}

func TestHeadlessStarterDeathBeforeReady(t *testing.T) {
	t.Parallel()
	f := newReviewFixture(t, "empty", false)
	starter := f.start()
	starter.Env = append(starter.Env, "BAY_TEST_HOLD_BEFORE_READY=1")
	if err := starter.Start(); err != nil {
		t.Fatal(err)
	}
	var pid int
	eventually(t, func() bool {
		b, _ := os.ReadFile(filepath.Join(f.dir, "runner-session"))
		fmt.Sscan(string(b), &pid)
		return pid > 0
	})
	if err := starter.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = starter.Wait()
	f.write("allow-ready", "")
	eventually(t, func() bool { return syscall.Kill(pid, 0) == syscall.ESRCH })
	dirs, err := filepath.Glob(filepath.Join(f.dir, "data/bay/headless-round-*"))
	if err != nil || len(dirs) != 0 {
		t.Fatalf("abandoned directories = %v, %v", dirs, err)
	}
}

func TestHeadlessStarterDeathAfterGoKeepsRound(t *testing.T) {
	t.Parallel()
	f := newReviewFixture(t, "no-newline", false)
	starter := f.start()
	starter.Env = append(starter.Env, "BAY_TEST_HOLD_AFTER_GO=1")
	if err := starter.Start(); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() bool { _, err := os.Stat(filepath.Join(f.dir, "go-sent")); return err == nil })
	if err := starter.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = starter.Wait()
	f.write("release", "")
	f.run(f.command("agent", "wait", "review"), "review result", true)
}

func TestReviewReservedProfileRefusesVerbWithName(t *testing.T) {
	t.Parallel()
	f := newReviewFixture(t, "empty", false)
	f.write("reserved.toml", "[agents.stop]\ncommand = 'fake'\n[agents.ls]\ncommand = 'fake'\n")
	cfg := filepath.Join(f.dir, "reserved.toml")
	f.run(f.command("--config", cfg, "agent", "stop", "review"), "rename it", false)
	f.run(f.command("--config", cfg, "agent", "stop", "review", "--window"), "rename it", false)
	f.run(f.command("--config", cfg, "agent", "ls"), "rename it", false)
}

func TestReviewClosedBayResultCanBeRead(t *testing.T) {
	t.Parallel()
	f := newReviewFixture(t, "no-newline", false)
	f.run(f.start(), "review", true)
	f.write("release", "")
	f.run(f.command("agent", "wait", "review"), "review result", true)
	if err := manifest.LockedUpdate(filepath.Join(f.dir, "data/bay/manifest.json"), func(m *manifest.Manifest) error {
		return m.FindDock("labs").RemoveBay("b1001")
	}); err != nil {
		t.Fatal(err)
	}
	for _, verb := range []string{"wait", "show", "ls"} {
		f.run(f.command("agent", verb, "review", "--dock", "labs", "--bay", "b1001"), "review", true)
		f.run(f.command("agent", verb, "review", "--worktree", filepath.Join(f.dir, "worktree")), "review", true)
	}
}

func TestReviewTransientStoreReadKeepsProgramRunning(t *testing.T) {
	t.Parallel()
	f := newReviewFixture(t, "no-newline", false)
	f.run(f.start(), "review", true)
	eventually(t, func() bool { return f.savedRecord("review").ConversationID != "" })
	path := filepath.Join(f.dir, "data/bay/headless.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("temporary read error"), 0o600); err != nil {
		t.Fatal(err)
	}
	time.Sleep(250 * time.Millisecond)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	f.write("release", "")
	f.run(f.command("agent", "wait", "review"), "review result", true)
}

func TestReviewHomePathCannotChangeDuringStartup(t *testing.T) {
	t.Parallel()
	f := newReviewFixture(t, "empty", false)
	path := filepath.Join(f.dir, "data/bay/manifest.json")
	changePath := func(work string) {
		if err := manifest.LockedUpdate(path, func(m *manifest.Manifest) error {
			m.FindDock("labs").Path = work
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	changePath(filepath.Join(f.dir, "worktree"))
	f.write("hold-starter-ps", "")
	starter := f.start("--dock", "labs", "--bay", "home")
	var output bytes.Buffer
	starter.Stdout, starter.Stderr = &output, &output
	if err := starter.Start(); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() bool { _, err := os.Stat(filepath.Join(f.dir, "starter-ps")); return err == nil })
	changePath(f.dir)
	f.write("release-ps", "")
	if err := starter.Wait(); err == nil || !strings.Contains(output.String(), "path changed") {
		t.Fatalf("start after moving home = %q, %v", output.String(), err)
	}
}

func TestReviewRunnerDeathBeforePublicationRemovesBrief(t *testing.T) {
	t.Parallel()
	f := newReviewFixture(t, "empty", false)
	f.write("hold-starter-ps", "")
	starter := f.start()
	if err := starter.Start(); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() bool { _, err := os.Stat(filepath.Join(f.dir, "starter-ps")); return err == nil })
	var pid int
	fmt.Sscan(f.read("runner-session"), &pid)
	if pid <= 0 {
		t.Fatal("missing runner PID")
	}
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() bool { return syscall.Kill(pid, 0) == syscall.ESRCH })
	f.write("release-ps", "")
	if err := starter.Wait(); err == nil {
		t.Fatal("start accepted a dead runner")
	}
	dirs, err := filepath.Glob(filepath.Join(f.dir, "data/bay/headless-round-*"))
	if err != nil || len(dirs) != 0 {
		t.Fatalf("unlisted brief folders = %v, %v", dirs, err)
	}
}

func TestReviewResultWithLiveHelperStaysStoppable(t *testing.T) {
	t.Parallel()
	f := newReviewFixture(t, "linger", false)
	f.run(f.start(), "review", true)
	eventually(t, func() bool { _, err := os.Stat(filepath.Join(f.dir, "child")); return err == nil })
	var child int
	fmt.Sscan(f.read("child"), &child)
	eventually(t, func() bool {
		record := f.savedRecord("review")
		_, seen := record.Latest().Descendants[child]
		return seen
	})
	f.write("release", "")
	f.run(f.command("agent", "wait", "review"), "live", false)
	f.run(f.command("agent", "show", "review"), `"processes_alive": true`, true)
	f.run(f.command("agent", "stop", "review"), "Ended processes", true)
}

func reviewCloseFixture(t *testing.T) (reviewFixture, string) {
	f := newReviewFixture(t, "empty", false)
	f.setenv("BAY_TEST_FAKE_CLOSE", "1")
	if err := os.Symlink(buildHeadlessHelper(t), filepath.Join(f.dir, "bin/git")); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(f.dir, "data/bay/manifest.json")
	if err := manifest.LockedUpdate(path, func(m *manifest.Manifest) error {
		d := m.FindDock("labs")
		d.Path = f.dir
		d.Bays[0].Type = manifest.BayTypeWorktree
		d.Bays[0].Worktree = &manifest.WorktreeAttrs{}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.WriteFile(filepath.Join(f.dir, "release-git"), nil, 0o600) })
	return f, path
}

func TestReviewClosingGitKeepsReservationAfterParentDies(t *testing.T) {
	t.Parallel()
	f, _ := reviewCloseFixture(t)
	closer := f.command("close", "b1001", "--dock", "labs", "--force")
	if err := closer.Start(); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() bool { _, err := os.Stat(filepath.Join(f.dir, "git-removing")); return err == nil })
	if err := closer.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = closer.Wait()
	f.run(f.start(), "is closing", false)
	f.write("release-git", "")
}

func TestReviewDockCloseBlocksStartInNewBay(t *testing.T) {
	t.Parallel()
	f, path := reviewCloseFixture(t)
	closer := f.command("dock", "close", "labs", "--force")
	if err := closer.Start(); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() bool { _, err := os.Stat(filepath.Join(f.dir, "git-removing")); return err == nil })
	sibling := filepath.Join(f.dir, "sibling")
	if err := os.Mkdir(sibling, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := manifest.LockedUpdate(path, func(m *manifest.Manifest) error {
		return m.FindDock("labs").AddBay(manifest.Bay{ID: "b1002", Path: sibling, Type: manifest.BayTypeExternal})
	}); err != nil {
		t.Fatal(err)
	}
	f.run(f.start("--bay", "b1002", "--dock", "labs"), "is closing", false)
	f.write("release-git", "")
	_ = closer.Wait()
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

func TestReviewReadyRejectsOtherDirectories(t *testing.T) {
	t.Parallel()
	f := newReviewFixture(t, "empty", false)
	for _, location := range []string{"relative", filepath.Join(f.dir, "worktree"), filepath.Join(f.dir, "data", "bay", "headless-round-missing")} {
		cmd := f.start()
		cmd.Env = append(cmd.Env, "BAY_TEST_READY_DIRECTORY="+location)
		f.run(cmd, "invalid headless runner directory", false)
	}
	if _, err := os.Stat(filepath.Join(f.dir, "worktree", "brief.txt")); !os.IsNotExist(err) {
		t.Fatalf("unexpected brief in repository: %v", err)
	}
}

func TestReviewStarterRefusesClosingAncestor(t *testing.T) {
	t.Parallel()
	f := newReviewFixture(t, "empty", false)
	state := headless.NewStore(filepath.Join(f.dir, "data/bay/manifest.json"))
	lock, err := state.BeginClose(f.dir)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	f.run(f.start(), "is closing", false)
}
