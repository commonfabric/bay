package headless

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/occupant"
)

func testStore(t *testing.T) Store {
	s := NewStore(filepath.Join(t.TempDir(), "manifest.json"))
	s.readRetry = 100 * time.Millisecond
	return s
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
	input := `{"future_store":true,"agents":[{"number":1,"name":"review","dock":"dock","bay_id":"bay","worktree":"dock","state":"open","future_agent":{"key":"value"},"rounds":[{"state":"done","future_round":[1,2]}]}]}`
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
		rs.Agents = []Record{{Number: 1, Name: "review", Dock: "dock", Worktree: "dock", BayID: "bay", State: Open, Rounds: []Round{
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
	for i, want := range []string{BrokenOff, BrokenOff, BrokenOff, BrokenOff} {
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
	table.collect(known, nil, start, 0)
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
	if err := w.cleanUp(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		done <- err
		t.Fatalf("signalled a reused pid: %v", err)
	case <-time.After(150 * time.Millisecond):
	}
}
func TestHeadlessChecksPIDAgainBeforeSignal(t *testing.T) {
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
	calls := 0
	s.processes = func() ([]occupant.Process, error) {
		calls++
		if calls == 1 {
			return []occupant.Process{{PID: pid, Start: start}}, nil
		}
		return []occupant.Process{{PID: pid, Start: start.Add(time.Second)}}, nil
	}
	w := runner{store: s, known: map[int]time.Time{pid: start}}
	if err := w.cleanUp(); err != nil {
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

func TestHeadlessPsIdentityRequiresEquality(t *testing.T) {
	start := time.Now().UTC().Truncate(time.Second)
	table := processTable{15: {PID: 15, Start: start.Add(time.Second)}}
	if table.matches(15, start) {
		t.Fatal("a one-second difference matched a reused PID")
	}
}

func TestHeadlessCollectsOrphanedGroupMember(t *testing.T) {
	start := time.Now().UTC().Truncate(time.Second)
	var processes []occupant.Process
	// The member was reparented before the snapshot. The group leader is
	// still known, and its start bounds the lifetime of the group.
	if err := json.Unmarshal([]byte(fmt.Sprintf(`[
		{"PID":40,"PPID":1,"PGID":40,"Start":%q},
		{"PID":41,"PPID":1,"PGID":40,"Start":%q},
		{"PID":50,"PPID":1,"PGID":50,"Start":%q},
		{"PID":51,"PPID":1,"PGID":50,"Start":%q}
	]`, start.Format(time.RFC3339), start.Format(time.RFC3339), start.Add(-time.Second).Format(time.RFC3339), start.Format(time.RFC3339))), &processes); err != nil {
		t.Fatal(err)
	}
	table := processTable{}
	for _, proc := range processes {
		table[proc.PID] = proc
	}
	known := map[int]time.Time{40: start, 50: start.Add(-time.Second)}
	table.collect(known, make(map[int]time.Time), start, 0)
	if _, ok := known[41]; !ok {
		t.Error("orphan in a recorded process group was missed")
	}
	if _, ok := known[51]; ok {
		t.Error("group older than the round was included")
	}
}

func TestHeadlessStoreSyncsAroundRename(t *testing.T) {
	s := testStore(t)
	var phases []string
	s.syncFile = func(file *os.File) error {
		if file.Name() != filepath.Dir(s.path) {
			phases = append(phases, "file")
		} else if _, err := os.Stat(s.path); os.IsNotExist(err) {
			phases = append(phases, "directory before rename")
		} else {
			phases = append(phases, "directory after rename")
		}
		return file.Sync()
	}
	if err := s.update(func(*records) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if want := []string{"file", "directory before rename", "file", "directory after rename"}; !slices.Equal(phases, want) {
		t.Fatalf("sync order = %v, want %v", phases, want)
	}
}

func TestHeadlessRecordedGroupSurvivesItsLeader(t *testing.T) {
	start := time.Now().UTC().Truncate(time.Second)
	known := map[int]time.Time{40: start, 43: start}
	groups := map[int]time.Time{40: start}
	table := processTable{41: {PID: 41, PPID: 1, PGID: 40, Start: start}, 43: {PID: 43, PPID: 1, PGID: 40, Start: start}}
	if !table.collect(known, groups, start, 0) || !known[41].Equal(start) {
		t.Fatalf("surviving group member missing from %v", known)
	}
	reused := processTable{
		40: {PID: 40, PPID: 1, PGID: 40, Start: start.Add(time.Second)},
		42: {PID: 42, PPID: 1, PGID: 40, Start: start.Add(time.Second)},
	}
	reused.collect(known, groups, start, 0)
	if !known[42].IsZero() {
		t.Fatal("reused group was included")
	}
}

func TestHeadlessNeverCollectsTheRunnersGroup(t *testing.T) {
	start := time.Now().UTC().Truncate(time.Second)
	table := processTable{
		39: {PID: 39, PGID: 39, Start: start},
		40: {PID: 40, PPID: 39, PGID: 40, Start: start},
		41: {PID: 41, PPID: 40, PGID: 39, Start: start},
	}
	known := map[int]time.Time{40: start}
	table.collect(known, make(map[int]time.Time), start, 39)
	if known[41].IsZero() || !known[39].IsZero() {
		t.Fatalf("recorded child and runner = %v, %v", known[41], known[39])
	}
}

func TestHeadlessWaitDoesNotRecreateAnAbandonedBriefDirectory(t *testing.T) {
	s := testStore(t)
	dir := filepath.Join(filepath.Dir(s.path), "abandoned")
	record := Record{Number: 1, Rounds: []Round{{State: Waiting, Brief: filepath.Join(dir, "brief.txt")}}}
	if err := s.update(func(rs *records) error {
		rs.Agents = append(rs.Agents, record)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	round, err := s.wait(context.Background(), &record)
	if err != nil || round.State != BrokenOff {
		t.Fatalf("abandoned round = %+v, %v", round, err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("wait recreated abandoned directory: %v", err)
	}
}

func TestHeadlessStorePreservesUnknownCloserFields(t *testing.T) {
	s := testStore(t)
	data := []byte(`{"closing_bays":[{"worktree":"/work","bay_id":"b1","pid":1234,"future_closer":true}]}`)
	if err := os.WriteFile(s.path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.update(func(*records) error { return nil }); err != nil {
		t.Fatal(err)
	}
	saved, err := os.ReadFile(s.path)
	if err != nil || !strings.Contains(string(saved), `"future_closer"`) {
		t.Fatalf("store lost unknown closer fields: %s, %v", saved, err)
	}
}

func TestReviewReadyEOFCannotOverwriteBrief(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	s := NewStore(filepath.Join(dir, "manifest.json"))
	t.Setenv("PATH", dir)
	for name, text := range map[string]string{"runner": "#!/bin/sh\nexit 1\n", "codex": "#!/bin/sh\nexit 1\n", "brief.txt": "keep me"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	_, err := s.Start(Record{Program: "codex", Role: "review"}, []byte("new brief"), filepath.Join(dir, "runner"))
	if err == nil {
		t.Fatal("a runner with no directory was accepted")
	}
	if got, err := os.ReadFile("brief.txt"); err != nil || string(got) != "keep me" {
		t.Fatalf("working directory brief = %q, %v", got, err)
	}
}

func TestReviewLostRunnerDoesNotAdoptGroup(t *testing.T) {
	start := time.Now().UTC().Truncate(time.Second)
	var r Round
	if err := json.Unmarshal([]byte(fmt.Sprintf(`{"state":"broken-off","start":%q,"process_groups":{"40":%q}}`, start.Format(time.RFC3339), start.Format(time.RFC3339))), &r); err != nil {
		t.Fatal(err)
	}
	table := processTable{41: {PID: 41, PGID: 40, Start: start.Add(time.Second)}}
	r.checkProcesses(table)
	if r.Active() {
		t.Fatal("an unrecorded member of a reused group made an orphan active")
	}
	known := map[int]time.Time{40: start}
	table.collect(known, map[int]time.Time{40: start}, start, 0)
	if !known[41].IsZero() {
		t.Fatal("process group lost its last verified anchor")
	}
}

func TestReviewProbeRunsOutsideStoreAndManifestLocks(t *testing.T) {
	s := testStore(t)
	if err := s.update(func(rs *records) error {
		rs.Agents = []Record{{Number: 1, Worktree: "/work", BayID: "b1", Name: "review", Rounds: []Round{{State: Waiting}}}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	s.processes = func() ([]occupant.Process, error) {
		for _, path := range []string{s.manifestPath, s.path} {
			f, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0o600)
			if err != nil {
				t.Fatal(err)
			}
			err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
			f.Close()
			if err != nil {
				t.Errorf("process probe held lock %s: %v", path, err)
			}
		}
		return nil, nil
	}
	if _, err := s.List("/work", "b1"); err != nil {
		t.Fatal(err)
	}
}

func TestReviewCloseFailureCannotLeaveReservation(t *testing.T) {
	s := testStore(t)
	s.processes = func() ([]occupant.Process, error) {
		return []occupant.Process{{PID: os.Getpid(), Start: time.Now().UTC().Truncate(time.Second)}}, nil
	}
	calls := 0
	s.syncFile = func(*os.File) error {
		calls++
		if calls == 4 {
			return errors.New("post-rename flush failed")
		}
		return nil
	}
	release, err := s.BeginClose("/work")
	if err == nil {
		if err := release.Close(); err != nil {
			t.Fatal(err)
		}
	}
	release, err = s.BeginClose("/work")
	if err != nil {
		t.Fatalf("failed reservation is still held: %v", err)
	}
	if err := release.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestReviewEarlierBootRecordIsGone(t *testing.T) {
	boot := time.Now().UTC().Truncate(time.Second)
	r := Round{State: Running, Start: boot.Add(-time.Hour), RunnerPID: 20, RunnerStart: boot, ProgramPID: 21, ProgramStart: boot}
	r.checkProcesses(processTable{1: {PID: 1, Start: boot}, 20: {PID: 20, Start: boot}, 21: {PID: 21, Start: boot}})
	if r.State != BrokenOff || r.Active() {
		t.Fatalf("previous boot round = %+v", r)
	}
}

func reviewSleeper(t *testing.T) (int, <-chan error) {
	t.Helper()
	cmd := exec.Command("/bin/sleep", "30")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	return cmd.Process.Pid, done
}

func TestReviewCleanupRepeatsSignalPasses(t *testing.T) {
	s := testStore(t)
	pid, done := reviewSleeper(t)
	start := time.Now().UTC().Truncate(time.Second)
	calls := 0
	s.processes = func() ([]occupant.Process, error) {
		calls++
		// The fresh check for the first signal cannot verify the PID.
		if calls == 2 || syscall.Kill(pid, 0) != nil {
			return nil, nil
		}
		return []occupant.Process{{PID: pid, Start: start}}, nil
	}
	w := runner{store: s, known: map[int]time.Time{pid: start}, signalled: make(map[int]bool)}
	if err := w.cleanUp(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("cleanup never ended the process")
	}
}

func TestReviewCleanupSignalsWithUnreadableStore(t *testing.T) {
	s := testStore(t)
	parent, _ := reviewSleeper(t)
	child, done := reviewSleeper(t)
	start := time.Now().UTC().Truncate(time.Second)
	if err := os.WriteFile(s.path, []byte("unreadable"), 0o600); err != nil {
		t.Fatal(err)
	}
	s.processes = func() ([]occupant.Process, error) {
		var rows []occupant.Process
		for _, p := range []occupant.Process{{PID: parent, Start: start}, {PID: child, PPID: parent, Start: start}} {
			if syscall.Kill(p.PID, 0) == nil {
				rows = append(rows, p)
			}
		}
		return rows, nil
	}
	r := &Record{Number: 1, Rounds: []Round{{Start: start}}}
	w := runner{store: s, record: r, known: map[int]time.Time{parent: start}, groups: make(map[int]time.Time), signalled: make(map[int]bool)}
	if err := w.cleanUp(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("cleanup did not signal the newly recorded child")
	}
}

func TestReviewStarterSyncsBriefAndDirectory(t *testing.T) {
	s := testStore(t)
	dir := filepath.Join(filepath.Dir(s.path), "headless-round-fixture")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", filepath.Dir(s.path))
	t.Setenv("REVIEW_READY_DIR", dir)
	launcher := filepath.Join(filepath.Dir(s.path), "runner")
	if err := os.WriteFile(launcher, []byte("#!/bin/sh\nprintf '%s' \"$REVIEW_READY_DIR\" >&3\nexec 3>&-\nread ignored <&4\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(s.path), "codex"), []byte("#!/bin/sh\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	s.processes = func() ([]occupant.Process, error) { return nil, errors.New("probe deliberately failed") }
	var synced []string
	s.syncFile = func(f *os.File) error {
		synced = append(synced, filepath.Base(f.Name()))
		return f.Sync()
	}
	if _, err := s.Start(Record{Program: "codex", Role: "review"}, []byte("review this"), launcher); err == nil {
		t.Fatal("fixture unexpectedly passed the process probe")
	}
	if want := []string{"brief.txt", filepath.Base(dir)}; !slices.Equal(want, synced) {
		t.Fatalf("synced before publication = %v, want %v", synced, want)
	}
}

func TestReviewSavedDoneRoundWithLiveHelperStaysActive(t *testing.T) {
	start := time.Now().UTC().Truncate(time.Second)
	r := Round{State: Done, Start: start, Descendants: map[int]time.Time{42: start}}
	r.checkProcesses(processTable{42: {PID: 42, Start: start}})
	if !r.Active() || r.State != Failed {
		t.Fatalf("saved round with a live helper = %+v", r)
	}
}
