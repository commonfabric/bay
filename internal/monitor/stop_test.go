package monitor

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// startMonitorStandIn starts sh running script in place of a monitor,
// writes its PID file, and returns a channel that is closed once the
// process has exited and been reaped.
func startMonitorStandIn(t *testing.T, pidPath, script string) (*exec.Cmd, <-chan struct{}) {
	t.Helper()
	cmd := exec.Command("sh", "-c", script)
	cmd.Env = append(os.Environ(), "PIDFILE="+pidPath)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(exited)
	}()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		<-exited
	})
	if err := WritePIDFile(pidPath, cmd.Process.Pid); err != nil {
		t.Fatal(err)
	}
	// The shell sets its trap before the test signals it.
	time.Sleep(100 * time.Millisecond)
	return cmd, exited
}

func TestStop_WaitsForTheMonitorToExit(t *testing.T) {
	pidPath := filepath.Join(t.TempDir(), "monitor.pid")
	_, exited := startMonitorStandIn(t, pidPath,
		`trap 'sleep 0.3; exit 0' INT; while :; do sleep 0.05; done`)
	m := New(nil, "", "", pidPath, 1)
	if err := m.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	select {
	case <-exited:
	default:
		t.Fatal("Stop returned while the monitor was still running")
	}
	if _, err := os.Stat(pidPath); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("PID file after Stop: %v, want it removed", err)
	}
}

func TestStop_KeepsThePIDFileOfAMonitorThatDoesNotExit(t *testing.T) {
	old := StopWait
	StopWait = 200 * time.Millisecond
	t.Cleanup(func() { StopWait = old })
	pidPath := filepath.Join(t.TempDir(), "monitor.pid")
	cmd, _ := startMonitorStandIn(t, pidPath, `trap '' INT; while :; do sleep 0.05; done`)
	m := New(nil, "", "", pidPath, 1)
	err := m.Stop()
	if err == nil {
		t.Fatal("Stop returned no error for a monitor that kept running")
	}
	if pid, _ := ReadPIDFile(pidPath); pid != cmd.Process.Pid {
		t.Errorf("PID file names %d, want %d, the monitor still running", pid, cmd.Process.Pid)
	}
}

func TestStop_LeavesThePIDFileOfAMonitorStartedMeanwhile(t *testing.T) {
	pidPath := filepath.Join(t.TempDir(), "monitor.pid")
	// The stand-in writes another PID, as a new monitor would, as it exits.
	startMonitorStandIn(t, pidPath,
		`trap 'echo 424242 >"$PIDFILE"; exit 0' INT; while :; do sleep 0.05; done`)
	m := New(nil, "", "", pidPath, 1)
	if err := m.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if pid, err := ReadPIDFile(pidPath); err != nil || pid != 424242 {
		t.Errorf("PID file = %d, %v; want the new monitor's 424242", pid, err)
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
	m := New(nil, "", "", "", 3600)
	m.SetRuntimeStatus(statusPath, "v1")
	stop := runUntilStatusWritten(t, m, statusPath)
	_ = stop()
	if _, err := os.Stat(statusPath); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("status file after Run: %v, want it removed", err)
	}
}

func TestRun_LeavesAnotherMonitorsRuntimeStatus(t *testing.T) {
	statusPath := filepath.Join(t.TempDir(), "monitor-status.json")
	m := New(nil, "", "", "", 3600)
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

func TestRun_FinishesARunningCleanupBeforeItReturns(t *testing.T) {
	m := New(nil, "", "", "", 3600)
	release := make(chan struct{})
	m.SetCleanup(func() { <-release })
	m.dispatchCleanup(time.Now())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	done := make(chan error, 1)
	go func() { done <- m.Run(ctx) }()
	select {
	case <-done:
		t.Fatal("Run returned while the cleanup was still running")
	case <-time.After(200 * time.Millisecond):
	}
	close(release)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after the cleanup finished")
	}
}

func TestLock_OneMonitorHoldsItAtATime(t *testing.T) {
	pidPath := filepath.Join(t.TempDir(), "data", "monitor.pid")
	first := New(nil, "", "", pidPath, 1)
	if err := first.Lock(0); err != nil {
		t.Fatalf("first Lock: %v", err)
	}
	second := New(nil, "", "", pidPath, 1)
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
	m := New(nil, "", "", "/data/bay/monitor.pid", 1)
	if got, want := m.LockPath(), "/data/bay/monitor.lock"; got != want {
		t.Errorf("LockPath() = %q, want %q", got, want)
	}
}
