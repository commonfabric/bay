package monitor

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/git"
	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/panes"
	"github.com/commonfabric/bay/internal/tmux"
)

const standInEnv = "BAY_TEST_MONITOR_STAND_IN" // the mode, then the directory

// TestMonitorStandIn runs only as a child process of the tests below. It
// stands in for a monitor: it holds the lock beside dir/monitor.pid, writes
// its PID there, and writes dir/ready-<mode> once it holds the lock. Then:
//
//   - exits: at SIGINT, waits 300 ms and exits.
//   - ignores: ignores SIGINT.
//   - replaces: at SIGINT, writes another PID to the PID file, as a monitor
//     started meanwhile would, and exits.
//   - execs: execs itself in mode after-exec, which takes the lock again,
//     and exits at SIGINT.
//   - cleans: runs Run with a cleanup whose change never ends, and the
//     signal handling of bay monitor run.
//   - checks: the same, with a cleanup whose checks never end.
//   - unlocked: stands in for a monitor from a bay that takes no lock. It
//     writes its PID and runtime status files, and at SIGINT removes the
//     status file after 300 ms and exits.
func TestMonitorStandIn(t *testing.T) {
	mode, dir, ok := strings.Cut(os.Getenv(standInEnv), ",")
	if !ok {
		t.Skip("child process only")
	}
	pidPath := filepath.Join(dir, "monitor.pid")
	m := New(panes.Tmux(tmux.NewMock()), "", "", pidPath, 3600)
	if mode == "unlocked" {
		status := RuntimeStatus{Schema: runtimeStatusSchema, PID: os.Getpid(), Version: "main", StartedAt: time.Now()}
		if err := WriteRuntimeStatusAtomic(StatusPathFor(pidPath), status); err != nil {
			t.Fatal(err)
		}
	} else if err := m.Lock(5 * time.Second); err != nil {
		t.Fatal(err)
	}
	if err := WritePIDFile(pidPath, os.Getpid()); err != nil {
		t.Fatal(err)
	}
	ints := make(chan os.Signal, 1)
	if mode == "ignores" {
		signal.Ignore(syscall.SIGINT)
	} else if mode != "cleans" && mode != "checks" {
		signal.Notify(ints, syscall.SIGINT)
	}
	ready := func() {
		if err := os.WriteFile(filepath.Join(dir, "ready-"+mode), []byte("ready"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	switch mode {
	case "exits":
		ready()
		<-ints
		time.Sleep(300 * time.Millisecond)
	case "ignores":
		ready()
		time.Sleep(time.Hour)
	case "replaces":
		ready()
		<-ints
		_ = WritePIDFile(pidPath, 424242)
	case "execs":
		ready()
		var env []string
		for _, kv := range os.Environ() {
			if !strings.HasPrefix(kv, standInEnv+"=") {
				env = append(env, kv)
			}
		}
		env = append(env, standInEnv+"=after-exec,"+dir)
		t.Fatal(syscall.Exec(os.Args[0], os.Args, env))
	case "after-exec":
		ready()
		<-ints
	case "unlocked":
		ready()
		<-ints
		time.Sleep(300 * time.Millisecond)
		_ = os.Remove(StatusPathFor(pidPath))
	case "cleans", "checks":
		began := make(chan struct{})
		work := func() { close(began); time.Sleep(time.Hour) }
		if mode == "cleans" {
			m.SetCleanup(func() { m.Change(work) })
		} else {
			m.SetCleanup(work)
		}
		m.dispatchCleanup(time.Now())
		<-began
		ctx, cancel := context.WithCancel(context.Background())
		defer m.CancelOnSignal(cancel, os.Stderr)()
		ready()
		_ = m.Run(ctx)
	}
	os.Exit(0)
}

// standIn is a child process running TestMonitorStandIn.
type standIn struct {
	cmd     *exec.Cmd
	dir     string
	pidPath string
}

// startStandIn starts TestMonitorStandIn in mode and waits until it holds
// the lock. The test does not reap it until reap is called, or the test
// ends.
func startStandIn(t *testing.T, mode string) *standIn {
	t.Helper()
	dir := t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run=^TestMonitorStandIn$")
	cmd.Env = append(os.Environ(), standInEnv+"="+mode+","+dir)
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	waitForFile(t, filepath.Join(dir, "ready-"+mode))
	return &standIn{cmd: cmd, dir: dir, pidPath: filepath.Join(dir, "monitor.pid")}
}

// exited reports whether the stand-in has exited. A process that has
// exited and is not reaped still answers signal 0, so this waits on it.
func (s *standIn) exited(within time.Duration) bool {
	done := make(chan struct{})
	go func() { _ = s.cmd.Wait(); close(done) }()
	select {
	case <-done:
		return true
	case <-time.After(within):
		return false
	}
}

// The stand-in is not reaped: it stays a zombie of the test after it
// exits, as a monitor does whose starter is still running.
func TestStop_WaitsForTheMonitorToExitAndNotForItsReaping(t *testing.T) {
	s := startStandIn(t, "exits")
	m := New(panes.Tmux(nil), "", "", s.pidPath, 1)
	start := time.Now()
	if err := m.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if took := time.Since(start); took < 250*time.Millisecond {
		t.Errorf("Stop returned after %s, before the monitor exited", took)
	}
	if _, err := os.Stat(s.pidPath); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("PID file after Stop: %v, want it removed", err)
	}
	if running, _, _ := m.Status(); running {
		t.Error("Status reports a monitor that has exited as running")
	}
	if !s.exited(5 * time.Second) {
		t.Error("the stand-in is still running")
	}
}

func TestStop_KeepsThePIDFileOfAMonitorThatDoesNotExit(t *testing.T) {
	old := StopWait
	StopWait = 200 * time.Millisecond
	t.Cleanup(func() { StopWait = old })
	s := startStandIn(t, "ignores")
	m := New(panes.Tmux(nil), "", "", s.pidPath, 1)
	if err := m.Stop(); err == nil {
		t.Fatal("Stop returned no error for a monitor that kept running")
	}
	if pid, _ := ReadPIDFile(s.pidPath); pid != s.cmd.Process.Pid {
		t.Errorf("PID file names %d, want %d, the monitor still running", pid, s.cmd.Process.Pid)
	}
	if running, _, _ := m.Status(); !running {
		t.Error("Status reports the monitor still running as stopped")
	}
}

func TestStop_LeavesThePIDFileOfAMonitorStartedMeanwhile(t *testing.T) {
	s := startStandIn(t, "replaces")
	m := New(panes.Tmux(nil), "", "", s.pidPath, 1)
	if err := m.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if pid, err := ReadPIDFile(s.pidPath); err != nil || pid != 424242 {
		t.Errorf("PID file = %d, %v; want the new monitor's 424242", pid, err)
	}
}

// During an upgrade, a monitor from a bay that takes no lock runs. It is
// seen as running, so nothing starts a second monitor beside it, and stop
// signals it and waits for it to exit.
func TestStop_StopsAMonitorThatHoldsNoLock(t *testing.T) {
	s := startStandIn(t, "unlocked")
	m := New(panes.Tmux(nil), "", "", s.pidPath, 1)
	if running, pid, _ := m.Status(); !running || pid != s.cmd.Process.Pid {
		t.Fatalf("Status = %v, %d; want running, %d", running, pid, s.cmd.Process.Pid)
	}
	start := time.Now()
	if err := m.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if took := time.Since(start); took < 250*time.Millisecond {
		t.Errorf("Stop returned after %s, before the monitor exited", took)
	}
	if !s.exited(5 * time.Second) {
		t.Error("the monitor is still running")
	}
	if _, err := os.Stat(s.pidPath); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("PID file after Stop: %v, want it removed", err)
	}
}

func TestRunning_CountsALiveProcessThatBothFilesName(t *testing.T) {
	dir := t.TempDir()
	pidPath := filepath.Join(dir, "monitor.pid")
	other := exec.Command("sleep", "30")
	if err := other.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = other.Process.Kill(); _ = other.Wait() })
	pid := other.Process.Pid
	if err := WritePIDFile(pidPath, pid); err != nil {
		t.Fatal(err)
	}
	if Running(pidPath) {
		t.Error("running with no status file")
	}
	// The monitor the status file describes started after the process.
	startedAt := time.Now()
	write := func(statusPID int, startedAt time.Time) {
		status := RuntimeStatus{Schema: runtimeStatusSchema, PID: statusPID, StartedAt: startedAt}
		if err := WriteRuntimeStatusAtomic(StatusPathFor(pidPath), status); err != nil {
			t.Fatal(err)
		}
	}
	write(pid+1, startedAt)
	if Running(pidPath) {
		t.Error("running with a status file that names another process")
	}
	write(pid, time.Time{})
	if Running(pidPath) {
		t.Error("running with a status file that gives no start")
	}
	write(pid, startedAt)
	if !Running(pidPath) {
		t.Error("not running with both files naming a live process and no lock file")
	}
	// A lock file that is free changes nothing.
	m := New(panes.Tmux(nil), "", "", pidPath, 1)
	if err := m.Lock(0); err != nil {
		t.Fatal(err)
	}
	m.lock.Close()
	if !Running(pidPath) {
		t.Error("not running with both files naming a live process and a free lock")
	}
}

// A monitor that died without removing its files leaves them naming its
// PID. A process given that PID later started after the monitor did, and
// is not taken for it: nothing counts it as running, and stop does not
// signal it.
func TestStop_LeavesAProcessThatWasGivenADeadMonitorsPID(t *testing.T) {
	dir := t.TempDir()
	pidPath := filepath.Join(dir, "monitor.pid")
	monitorStarted := time.Now().Add(-time.Hour)
	other := exec.Command("sleep", "30")
	if err := other.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = other.Process.Kill(); _ = other.Wait() })
	pid := other.Process.Pid
	if err := WritePIDFile(pidPath, pid); err != nil {
		t.Fatal(err)
	}
	status := RuntimeStatus{Schema: runtimeStatusSchema, PID: pid, StartedAt: monitorStarted}
	if err := WriteRuntimeStatusAtomic(StatusPathFor(pidPath), status); err != nil {
		t.Fatal(err)
	}
	if Running(pidPath) {
		t.Error("a process that started after the monitor is taken for it")
	}
	m := New(panes.Tmux(nil), "", "", pidPath, 1)
	if err := m.Stop(); !errors.Is(err, ErrNotRunning) {
		t.Errorf("Stop: %v, want ErrNotRunning", err)
	}
	if err := other.Process.Signal(syscall.Signal(0)); err != nil {
		t.Errorf("the process was signalled: %v", err)
	}
}

func TestProcessStart_IsWhenThisProcessStarted(t *testing.T) {
	started, err := processStart(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	if now := time.Now(); started.After(now) || started.Before(now.Add(-time.Hour)) {
		t.Errorf("processStart = %v, now %v", started, now)
	}
	child := exec.Command("sleep", "30")
	before := time.Now()
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = child.Process.Kill(); _ = child.Wait() })
	got, err := processStart(child.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	if got.Before(before.Add(-startSlack)) || got.After(time.Now().Add(startSlack)) {
		t.Errorf("child started %v, want between %v and now", got, before)
	}
}

// A PID file whose process holds no lock names no monitor; the process
// may be another program that was given the PID.
func TestStop_SignalsNothingWhenNoMonitorHoldsTheLock(t *testing.T) {
	dir := t.TempDir()
	pidPath := filepath.Join(dir, "monitor.pid")
	other := exec.Command("sleep", "30")
	if err := other.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = other.Process.Kill(); _ = other.Wait() })
	if err := WritePIDFile(pidPath, other.Process.Pid); err != nil {
		t.Fatal(err)
	}
	m := New(panes.Tmux(nil), "", "", pidPath, 1)
	if err := m.Stop(); !errors.Is(err, ErrNotRunning) {
		t.Errorf("Stop: %v, want ErrNotRunning", err)
	}
	if err := other.Process.Signal(syscall.Signal(0)); err != nil {
		t.Errorf("the other process was signalled: %v", err)
	}
	if _, err := os.Stat(pidPath); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("PID file left behind: %v, want it removed", err)
	}
}

// A stop does not wait for the checks of a cleanup.
func TestStop_EndsAMonitorWhoseCleanupIsStillChecking(t *testing.T) {
	s := startStandIn(t, "checks")
	m := New(panes.Tmux(nil), "", "", s.pidPath, 1)
	if err := m.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if !s.exited(5 * time.Second) {
		t.Error("the stand-in is still running")
	}
}

// A second stop ends a monitor at once whose cleanup does not finish.
func TestStop_ASecondStopEndsAMonitorThatIsStillCleaning(t *testing.T) {
	old := StopWait
	StopWait = 300 * time.Millisecond
	t.Cleanup(func() { StopWait = old })
	s := startStandIn(t, "cleans")
	m := New(panes.Tmux(nil), "", "", s.pidPath, 1)
	if err := m.Stop(); err == nil {
		t.Fatal("the first Stop returned no error for a monitor still cleaning")
	}
	if err := m.Stop(); err != nil {
		t.Fatalf("the second Stop: %v", err)
	}
	if !s.exited(5 * time.Second) {
		t.Error("the stand-in is still running")
	}
}

// The lock is let go at an exec, and the new program takes it again.
func TestLock_IsTakenAgainAfterAnExec(t *testing.T) {
	s := startStandIn(t, "execs")
	waitForFile(t, filepath.Join(s.dir, "ready-after-exec"))
	if !Running(s.pidPath) {
		t.Fatal("no monitor holds the lock after the exec")
	}
	if pid, _ := ReadPIDFile(s.pidPath); pid != s.cmd.Process.Pid {
		t.Errorf("PID file names %d, want %d", pid, s.cmd.Process.Pid)
	}
	m := New(panes.Tmux(nil), "", "", s.pidPath, 1)
	if err := m.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
}

func TestStartDetached_ReapsTheChildWhenItExits(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "fake-bay")
	script := "#!/bin/sh\necho \"$$\" >\"$(dirname \"$0\")/child.pid\"\n"
	if err := os.WriteFile(exe, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := startDetached(exe, []string{exe}, filepath.Join(dir, "monitor.log")); err != nil {
		t.Fatal(err)
	}
	pidFile := filepath.Join(dir, "child.pid")
	waitForFile(t, pidFile)
	pid, err := ReadPIDFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for syscall.Kill(pid, syscall.Signal(0)) == nil {
		if time.Now().After(deadline) {
			t.Fatal("the child exited and is not reaped")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestRunning_IsWhetherTheLockIsHeld(t *testing.T) {
	pidPath := filepath.Join(t.TempDir(), "monitor.pid")
	if Running(pidPath) {
		t.Error("running with no lock file")
	}
	m := New(panes.Tmux(nil), "", "", pidPath, 1)
	if err := m.Lock(0); err != nil {
		t.Fatal(err)
	}
	// A check does not hold back the next one.
	for range 2 {
		if !Running(pidPath) {
			t.Error("not running while the lock is held")
		}
	}
	m.lock.Close()
	if Running(pidPath) {
		t.Error("running after the lock was let go")
	}
}

func TestCancelOnSignal_CancelsAtTheFirstAndExitsAtTheSecond(t *testing.T) {
	exited := make(chan int, 1)
	exit = func(code int) { exited <- code }
	t.Cleanup(func() { exit = os.Exit })
	statusPath := filepath.Join(t.TempDir(), "monitor-status.json")
	own := RuntimeStatus{Schema: runtimeStatusSchema, PID: os.Getpid()}
	if err := WriteRuntimeStatusAtomic(statusPath, own); err != nil {
		t.Fatal(err)
	}
	m := New(panes.Tmux(nil), "", "", "", 1)
	m.SetRuntimeStatus(statusPath, "v1")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stop := m.CancelOnSignal(cancel, io.Discard)
	defer stop()
	_ = syscall.Kill(os.Getpid(), syscall.SIGINT)
	select {
	case <-ctx.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the first signal did not cancel")
	}
	select {
	case <-exited:
		t.Fatal("exited at the first signal")
	default:
	}
	_ = syscall.Kill(os.Getpid(), syscall.SIGTERM)
	select {
	case code := <-exited:
		if code != 1 {
			t.Errorf("exit status %d, want 1", code)
		}
		if _, err := os.Stat(statusPath); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("status file at the exit: %v, want it removed", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the second signal did not exit")
	}
}

// runUntilStatusWritten runs m until it has written its runtime status,
// and returns a function that cancels the run and returns its error.
func runUntilStatusWritten(t *testing.T, m *Monitor, statusPath string) (stop func() error) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- m.Run(ctx) }()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if s, err := ReadRuntimeStatus(statusPath); err == nil && s.PID == os.Getpid() {
			break
		}
		if time.Now().After(deadline) {
			cancel()
			t.Fatal("Run never wrote its runtime status")
		}
		time.Sleep(10 * time.Millisecond)
	}
	return func() error {
		cancel()
		select {
		case err := <-done:
			return err
		case <-time.After(5 * time.Second):
			t.Fatal("Run did not return after it was cancelled")
			return nil
		}
	}
}

func TestRun_RemovesItsOwnRuntimeStatusOnExit(t *testing.T) {
	statusPath := filepath.Join(t.TempDir(), "monitor-status.json")
	m := New(panes.Tmux(nil), "", "", "", 3600)
	m.SetRuntimeStatus(statusPath, "v1")
	stop := runUntilStatusWritten(t, m, statusPath)
	_ = stop()
	if _, err := os.Stat(statusPath); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("status file after Run: %v, want it removed", err)
	}
}

func TestRun_LeavesAnotherMonitorsRuntimeStatus(t *testing.T) {
	statusPath := filepath.Join(t.TempDir(), "monitor-status.json")
	m := New(panes.Tmux(nil), "", "", "", 3600)
	m.SetRuntimeStatus(statusPath, "v1")
	stop := runUntilStatusWritten(t, m, statusPath)
	// A monitor started after this one writes its own status.
	other := RuntimeStatus{Schema: runtimeStatusSchema, PID: os.Getpid() + 1, Version: "v2"}
	if err := WriteRuntimeStatusAtomic(statusPath, other); err != nil {
		t.Fatal(err)
	}
	_ = stop()
	s, err := ReadRuntimeStatus(statusPath)
	if err != nil {
		t.Fatalf("status file after Run: %v, want the other monitor's", err)
	}
	if s.PID != other.PID {
		t.Errorf("status names pid %d, want %d", s.PID, other.PID)
	}
}

func TestRun_FinishesAChangeThatHasBegunAndBeginsNoOther(t *testing.T) {
	m := New(panes.Tmux(nil), "", "", "", 3600)
	began, release := make(chan struct{}), make(chan struct{})
	sawStop, another := false, false
	m.SetCleanup(func() {
		m.Change(func() {
			close(began)
			<-release
			sawStop = m.Stopping()
			m.Change(func() { another = true })
		})
	})
	m.dispatchCleanup(time.Now())
	<-began
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	done := make(chan error, 1)
	go func() { done <- m.Run(ctx) }()
	select {
	case <-done:
		t.Fatal("Run returned while the change was still being made")
	case <-time.After(200 * time.Millisecond):
	}
	close(release)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after the change was finished")
	}
	if !sawStop {
		t.Error("the cleanup was not told that the monitor is stopping")
	}
	if another {
		t.Error("a change was begun after the stop")
	}
}

// The checks of a cleanup can take minutes. A stop does not wait for them,
// and what they find changes nothing.
func TestRun_DoesNotWaitForTheChecksOfACleanup(t *testing.T) {
	m := New(panes.Tmux(nil), "", "", "", 3600)
	began, release, ended := make(chan struct{}), make(chan struct{}), make(chan struct{})
	changed := false
	m.SetCleanup(func() {
		defer close(ended)
		close(began)
		<-release
		m.Change(func() { changed = true })
	})
	m.dispatchCleanup(time.Now())
	<-began
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	done := make(chan error, 1)
	go func() { done <- m.Run(ctx) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run waited for the checks")
	}
	close(release)
	<-ended
	if changed {
		t.Error("a change was made after Run returned")
	}
}

func TestAStoppingMonitorStartsNoCleanupAndFetchesNothing(t *testing.T) {
	g := git.NewMock()
	m := NewWithGit(panes.Tmux(nil), g, "", "", "", 1)
	m.SetCleanup(func() { t.Error("a cleanup was started") })
	m.beginStop()
	m.dispatchCleanup(time.Now())
	if m.cleaning.Load() {
		t.Error("a cleanup runs")
	}
	mf := &manifest.Manifest{Docks: []manifest.Dock{{Name: "labs", Bays: []manifest.Bay{{
		ID: "b1", Path: t.TempDir(), LastActive: time.Now().Unix(),
		Worktree: &manifest.WorktreeAttrs{Branch: "work"},
	}}}}}
	m.detectMerges(mf)
	if n := len(g.Calls("FetchOrigin")); n > 0 {
		t.Errorf("%d fetches after the stop", n)
	}
}

func TestLock_OneMonitorHoldsItAtATime(t *testing.T) {
	pidPath := filepath.Join(t.TempDir(), "data", "monitor.pid")
	first := New(panes.Tmux(nil), "", "", pidPath, 1)
	if err := first.Lock(0); err != nil {
		t.Fatalf("first Lock: %v", err)
	}
	second := New(panes.Tmux(nil), "", "", pidPath, 1)
	if err := second.Lock(100 * time.Millisecond); !errors.Is(err, ErrAnotherMonitor) {
		t.Fatalf("second Lock while the first holds it: %v, want ErrAnotherMonitor", err)
	}
	// A monitor that exits lets the lock go; one that waits then gets it.
	go func() {
		time.Sleep(100 * time.Millisecond)
		first.lock.Close()
	}()
	if err := second.Lock(5 * time.Second); err != nil {
		t.Fatalf("second Lock after the first exited: %v", err)
	}
	second.lock.Close()
}

func TestLockPathBesidePIDFile(t *testing.T) {
	m := New(panes.Tmux(nil), "", "", "/data/bay/monitor.pid", 1)
	if got, want := m.LockPath(), "/data/bay/monitor.lock"; got != want {
		t.Errorf("LockPath() = %q, want %q", got, want)
	}
}
