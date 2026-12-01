package headless

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/occupant"
)

func testStore(t *testing.T) Store {
	return NewStore(filepath.Join(t.TempDir(), "manifest.json"))
}

func TestCorruptStoreIsAnError(t *testing.T) {
	for _, input := range []string{`{"agents":`, "null", `{"agents":[{"number":1}]}`, "directory", "dangling symlink"} {
		t.Run(input, func(t *testing.T) {
			s := testStore(t)
			var err error
			switch input {
			case "directory":
				err = os.Mkdir(s.path, 0o700)
			case "dangling symlink":
				err = os.Symlink(s.path+".missing", s.path)
			default:
				err = os.WriteFile(s.path, []byte(input), 0o600)
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.List("dock", "bay"); err == nil {
				t.Fatal("corrupt store was read as an empty store")
			}
			if err := s.CheckName("dock", "bay", "review"); err == nil {
				t.Fatal("corrupt store did not refuse a candidate name")
			}
		})
	}
}

func TestStorePreservesUnknownFields(t *testing.T) {
	s := testStore(t)
	input := `{"future_store":true,"agents":[{"number":1,"name":"review","dock":"dock","bay_id":"bay","state":"open","future_agent":{"key":"value"},"rounds":[{"state":"done","future_round":[1,2]}]}]}`
	if err := os.WriteFile(s.path, []byte(input), 0o600); err != nil {
		t.Fatal(err)
	}
	old, err := os.Open(s.path)
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	if err := s.End("dock", "bay", "review"); err != nil {
		t.Fatal(err)
	}
	if data, err := io.ReadAll(old); err != nil || string(data) != input {
		t.Fatalf("rewrite changed the original file: %q, %v", data, err)
	}
	data, err := os.ReadFile(s.path)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"future_store", "future_agent", "future_round"} {
		if !strings.Contains(string(data), key) {
			t.Fatalf("lost unknown field %s in %s", key, data)
		}
	}
	if r, err := s.Show("dock", "bay", "review"); err != nil || r.State != Ended {
		t.Fatalf("ended record = %+v, %v", r, err)
	}
}

func TestRunnerIdentityUsesOneSnapshot(t *testing.T) {
	s := testStore(t)
	start := time.Now().UTC().Truncate(time.Second)
	calls := 0
	s.processes = func() ([]occupant.Process, error) {
		calls++
		return []occupant.Process{
			{PID: 10, Start: start.Add(2 * time.Second)},
			{PID: 11, Start: start.Add(time.Second)},
			{PID: 12, Start: start.Add(-time.Second)},
		}, nil
	}
	if err := s.update(func(rs *records) error {
		rs.Agents = []Record{{Number: 1, Name: "review", Dock: "dock", BayID: "bay", State: Open, Rounds: []Round{
			{State: Running, RunnerPID: 10, RunnerStart: start},
			{State: Running, RunnerPID: 11, RunnerStart: start},
			{State: Waiting, RunnerPID: 12, RunnerStart: start},
			{State: Waiting, RunnerPID: 13, RunnerStart: start},
		}}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	records, err := s.List("dock", "bay")
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("process snapshots = %d, want 1", calls)
	}
	for i, want := range []string{BrokenOff, Running, Waiting, BrokenOff} {
		if got := records[0].Rounds[i].State; got != want {
			t.Errorf("round %d = %s, want %s", i, got, want)
		}
	}
	s.processes = func() ([]occupant.Process, error) { return nil, errors.New("fixture ps failed") }
	if _, err := s.List("dock", "bay"); err == nil || !strings.Contains(err.Error(), "fixture ps failed") {
		t.Fatalf("process-table error = %v", err)
	}
}

func TestDescendantsFollowRecordedOrphan(t *testing.T) {
	start := time.Now().UTC()
	known := map[int]time.Time{10: start, 11: start}
	table := processTable{
		10: {PID: 10, Start: start.Add(3 * time.Second)},
		11: {PID: 11, PPID: 1, Start: start},
		12: {PID: 12, PPID: 11, Start: start},
		13: {PID: 13, PPID: 10, Start: start},
		14: {PID: 14, PPID: 12, Start: start},
	}
	table.collect(known)
	if !known[12].Equal(start) || !known[14].Equal(start) || !known[13].IsZero() {
		t.Fatalf("recorded tree = %v", known)
	}
}

type syncFailureFile struct {
	*os.File
	err error
}

func (f syncFailureFile) Sync() error { return f.err }

func TestResultSyncFailure(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "result")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString("review"); err != nil {
		t.Fatal(err)
	}
	syncErr := errors.New("fixture disk sync failed")
	if err := syncResult(syncFailureFile{File: f, err: syncErr}); !errors.Is(err, syncErr) {
		t.Fatalf("syncResult = %v, want %v", err, syncErr)
	}
}

func TestStopSkipsReusedPID(t *testing.T) {
	cmd := exec.Command("/bin/sleep", "20")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	defer func() {
		_ = cmd.Process.Kill()
		<-done
	}()
	s := testStore(t)
	pid, start := cmd.Process.Pid, time.Now().UTC()
	s.processes = func() ([]occupant.Process, error) {
		return []occupant.Process{{PID: pid, Start: start.Add(3 * time.Second)}}, nil
	}
	w := runner{store: s, known: map[int]time.Time{pid: start}}
	if err := w.killRemaining(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		done <- err
		t.Fatalf("signalled a reused pid: %v", err)
	case <-time.After(150 * time.Millisecond):
	}
}

func TestStoreSerializesWrites(t *testing.T) {
	s := testStore(t)
	firstEntered := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 2)
	go func() {
		done <- s.update(func(rs *records) error {
			close(firstEntered)
			<-release
			rs.Agents = append(rs.Agents, Record{Number: 1, Rounds: []Round{{State: Done}}})
			return nil
		})
	}()
	<-firstEntered
	go func() {
		done <- s.update(func(rs *records) error {
			rs.Agents = append(rs.Agents, Record{Number: 2, Rounds: []Round{{State: Done}}})
			return nil
		})
	}()
	select {
	case err := <-done:
		close(release)
		<-done
		t.Fatalf("second writer finished while first held the lock: %v", err)
	case <-time.After(150 * time.Millisecond):
	}
	close(release)
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	rs, err := s.load()
	if err != nil || len(rs.Agents) != 2 {
		t.Fatalf("store = %+v, %v", rs, err)
	}
}

func TestNameCheckAcquiresManifestLock(t *testing.T) {
	s := testStore(t)
	if err := os.WriteFile(s.manifestPath, []byte(`{"version":7,"docks":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	if err := manifest.WithLock(s.manifestPath, func() error {
		go func() { done <- s.withManifest(func(*manifest.Manifest) error { return nil }) }()
		select {
		case err := <-done:
			t.Fatalf("entered a name check while the manifest lock was held: %v", err)
		case <-time.After(150 * time.Millisecond):
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
