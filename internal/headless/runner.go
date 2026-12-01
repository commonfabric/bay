package headless

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/commonfabric/bay/internal/config"
	"github.com/commonfabric/bay/internal/detach"
	"github.com/commonfabric/bay/internal/manifest"
)

const (
	checkInterval   = 50 * time.Millisecond
	processInterval = 500 * time.Millisecond
	stopGrace       = 10 * time.Second
)

var errStop = errors.New("stop requested")

// Start prepares the detached runner before taking either store lock.
func (s Store) Start(record Record, brief []byte, executable string) (string, error) {
	if err := ValidateReview(record.Program, record.Role); err != nil {
		return "", err
	}
	if _, err := exec.LookPath(record.Program); err != nil {
		return "", err
	}
	ready, notify, err := os.Pipe()
	if err != nil {
		return "", err
	}
	defer ready.Close()
	permission, goAhead, err := os.Pipe()
	if err != nil {
		notify.Close()
		return "", err
	}
	defer goAhead.Close()
	cmd := exec.Command(executable, "_headless-run", s.manifestPath)
	cmd.ExtraFiles = []*os.File{notify, permission}
	startErr := detach.Start(cmd)
	notify.Close()
	permission.Close()
	if startErr != nil {
		return "", fmt.Errorf("starting headless runner: %w", startErr)
	}
	go func() { _ = cmd.Wait() }()
	if err := ready.SetReadDeadline(time.Now().Add(30 * time.Second)); err != nil {
		return "", err
	}
	directory, err := io.ReadAll(ready)
	if err != nil {
		return "", fmt.Errorf("waiting for headless runner to start: %w", err)
	}
	dir, err := s.readyDirectory(string(directory))
	if err != nil {
		return "", err
	}
	round := Round{
		State: Waiting, Start: time.Now().UTC(),
		Brief: filepath.Join(dir, "brief.txt"), Output: filepath.Join(dir, "output.jsonl"),
		Error: filepath.Join(dir, "error.log"), Result: filepath.Join(dir, "result.txt"),
	}
	file, err := os.OpenFile(round.Brief, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	approved := false
	defer func() {
		if !approved {
			_ = os.RemoveAll(dir)
		}
	}()
	_, writeErr := file.Write(brief)
	if err := errors.Join(writeErr, s.syncFile(file), file.Close(), s.syncDirectory(dir)); err != nil {
		return "", err
	}
	table, err := s.snapshot()
	if err != nil {
		return "", err
	}
	runner := table[cmd.Process.Pid]
	if !table.matches(runner.PID, runner.Start) {
		return "", fmt.Errorf("headless runner pid %d is missing from the process table", cmd.Process.Pid)
	}
	round.RunnerPID, round.RunnerStart = runner.PID, runner.Start
	err = s.withManifest(func(m *manifest.Manifest) error {
		bay, err := checkSurface(m, record.Dock, record.BayID, record.Name)
		if err != nil {
			return err
		}
		if !filepath.IsAbs(config.ExpandPath(bay.Path)) {
			return fmt.Errorf("bay %q needs an absolute worktree path", record.BayID)
		}
		worktree := WorktreePath(bay.Path)
		if record.Worktree != "" && record.Worktree != worktree {
			return fmt.Errorf("bay %q worktree path changed during startup", record.BayID)
		}
		record.Worktree = worktree
		return s.update(func(rs *records) error {
			if err := s.checkClosing(record.Dock, record.Worktree); err != nil {
				return err
			}
			if record.Name == "" {
				record.Name = bay.UniqueSurfaceName("review", rs.openNames(record.Worktree, record.BayID))
			} else if err := rs.checkName(record.Worktree, record.BayID, record.Name); err != nil {
				return err
			}
			record.Number, record.State = 1, Open
			for _, existing := range rs.Agents {
				record.Number = max(record.Number, existing.Number+1)
			}
			record.Rounds = []Round{round}
			rs.Agents = append(rs.Agents, record)
			return nil
		})
	})
	if err != nil {
		return "", err
	}
	if _, err := fmt.Fprintln(goAhead, record.Number); err != nil {
		return "", fmt.Errorf("giving headless runner permission to start: %w", err)
	}
	approved = true
	return record.Name, nil
}

func (s Store) readyDirectory(path string) (string, error) {
	data := WorktreePath(filepath.Dir(s.path))
	if filepath.IsAbs(path) {
		dir := WorktreePath(path)
		if filepath.Dir(dir) == data && strings.HasPrefix(filepath.Base(dir), "headless-round-") {
			if info, err := os.Stat(dir); err == nil && info.IsDir() {
				return dir, nil
			}
		}
	}
	return "", fmt.Errorf("invalid headless runner directory %q", path)
}

func (s Store) syncDirectory(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	defer dir.Close()
	return s.syncFile(dir)
}

func (s Store) byNumber(number int) (*Record, error) {
	rs, err := s.load()
	if err != nil {
		return nil, err
	}
	return rs.byNumber(number)
}

func (rs *records) byNumber(number int) (*Record, error) {
	for i := range rs.Agents {
		if rs.Agents[i].Number == number {
			return &rs.Agents[i], nil
		}
	}
	return nil, fmt.Errorf("headless agent number %d not found", number)
}

func (s Store) updateRound(number int, fn func(*Record, *Round) error) error {
	return s.update(func(rs *records) error {
		r, err := rs.byNumber(number)
		if err != nil {
			return err
		}
		return fn(r, r.Latest())
	})
}

func (s Store) Wait(ctx context.Context, worktree, bay, name string) (*Round, error) {
	r, err := s.Show(worktree, bay, name)
	if err != nil {
		return nil, err
	}
	return s.wait(ctx, r)
}

func completionPath(dir string) string { return filepath.Join(dir, "completion") }

func (s Store) wait(ctx context.Context, r *Record) (*Round, error) {
	if !r.Latest().inProgress() {
		return r.Latest(), nil
	}
	// The kernel releases the completion lock even if the runner crashes.
	path := completionPath(filepath.Dir(r.Latest().Brief))
	done := make(chan error, 1)
	go func() { done <- manifest.WithExistingLock(path, func() error { return nil }) }()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case err := <-done:
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	r, err := s.byNumber(r.Number)
	if err != nil {
		return nil, err
	}
	if r.Latest().inProgress() {
		r.Latest().State = BrokenOff
	}
	return r.Latest(), nil
}

func (s Store) Stop(ctx context.Context, worktree, bay, name string) ([]int, error) {
	var record *Record
	if err := s.inspect(func(rs *records, table processTable) error {
		var err error
		record, err = rs.find(WorktreePath(worktree), bay, name)
		if err != nil {
			return err
		}
		record.refresh(table)
		if !record.Latest().Active() {
			return fmt.Errorf("agent %q has no round in progress (%s)", name, record.Latest().State)
		}
		record.Latest().StopRequested = true
		return s.save(rs)
	}); err != nil {
		return nil, err
	}
	round, err := s.wait(ctx, record)
	if err != nil {
		return nil, err
	}
	if round.State == BrokenOff || (round.State == Failed && record.Latest().Live) {
		return s.stopOrphan(ctx, record.Number, round)
	}
	if round.State != Stopped {
		return round.EndedPIDs, fmt.Errorf("round %s while stopping agent %q: %s", round.State, name, round.Failure)
	}
	return round.EndedPIDs, nil
}

// Run owns the round directory until the starter publishes the record
// and sends its number. EOF releases an abandoned directory.
func (s Store) Run(ready io.WriteCloser, permission io.ReadCloser) error {
	defer ready.Close()
	defer permission.Close()
	dir, err := os.MkdirTemp(filepath.Dir(s.path), "headless-round-")
	if err != nil {
		return err
	}
	approved := false
	defer func() {
		if !approved {
			_ = os.RemoveAll(dir)
		}
	}()
	return manifest.WithLock(completionPath(dir), func() error {
		if _, err := io.WriteString(ready, dir); err != nil {
			return err
		}
		ready.Close()
		var number int
		if _, err := fmt.Fscan(permission, &number); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		permission.Close()
		approved = true
		log, err := os.Create(filepath.Join(dir, "error.log"))
		if err != nil {
			return err
		}
		defer log.Close()
		os.Stderr = log
		if err := s.runRound(number, dir); err != nil {
			fmt.Fprintln(log, err)
			return err
		}
		return nil
	})
}

// ExecProgram waits until the runner has recorded this PID before it
// replaces itself with load-gate or Codex.
func ExecProgram(permission, ready *os.File, argv []string) error {
	_, readyErr := ready.Write([]byte{1})
	ready.Close()
	if readyErr != nil {
		permission.Close()
		return readyErr
	}
	var token [1]byte
	_, err := io.ReadFull(permission, token[:])
	permission.Close()
	if errors.Is(err, io.EOF) {
		return nil
	}
	if err != nil {
		return err
	}
	return syscall.Exec(argv[0], argv, os.Environ())
}

func (s Store) runRound(number int, dir string) error {
	record, err := s.readRecord(func(rs *records) (*Record, error) { return rs.byNumber(number) })
	if err != nil {
		return err
	}
	round := record.Latest()
	if round.RunnerPID != os.Getpid() || !round.Active() || WorktreePath(filepath.Dir(round.Brief)) != WorktreePath(dir) {
		return fmt.Errorf("process does not own headless round %d", number)
	}

	worker := runner{store: s, record: record, known: make(map[int]time.Time), groups: make(map[int]time.Time), signalled: make(map[int]bool)}
	runErr := worker.run()
	if runErr == nil {
		runErr = worker.checkFinished()
	}
	state := Done
	var failure string
	switch {
	case errors.Is(runErr, errStop):
		state = Stopped
	case runErr != nil:
		state, failure = Failed, runErr.Error()
		fmt.Fprintln(os.Stderr, runErr)
	}
	finish := func(_ *Record, round *Round) error {
		if round.StopRequested && state != Stopped && !errors.Is(runErr, errStopFailed) {
			return errStop
		}
		round.State, round.End, round.Failure = state, time.Now().UTC(), failure
		round.EndedPIDs, round.Descendants = worker.ended, worker.known
		return nil
	}
	err = s.updateRound(number, finish)
	if errors.Is(err, errStop) {
		runErr = worker.cleanUp()
		state, failure = Stopped, ""
		if runErr != nil {
			state, failure = Failed, runErr.Error()
			runErr = errors.Join(errStopFailed, runErr)
			fmt.Fprintln(os.Stderr, failure)
		}
		err = s.updateRound(number, finish)
	}
	return err
}

type runner struct {
	store     Store
	record    *Record
	known     map[int]time.Time
	groups    map[int]time.Time
	signalled map[int]bool
	ended     []int
}

var errStopFailed = errors.New("could not stop the round")

func (w *runner) run() error {
	round := w.record.Latest()
	adapter, err := programAdapter(w.record.Program)
	if err != nil {
		return err
	}
	prompt, err := os.Open(round.Brief)
	if err != nil {
		return err
	}
	defer prompt.Close()
	if round.StopRequested {
		return errStop
	}
	if gate, err := exec.LookPath("load-gate"); err == nil {
		cmd := exec.Command(gate, "--label", w.record.BayID+": "+w.record.Name, "--", "/usr/bin/true")
		cmd.Stderr = os.Stderr
		if err := w.supervise(cmd, nil, adapter.interrupt); err != nil {
			return fmt.Errorf("waiting at load-gate: %w", err)
		}
	} else if !errors.Is(err, exec.ErrNotFound) {
		return err
	}

	if err := w.store.updateRound(w.record.Number, func(_ *Record, r *Round) error {
		if r.StopRequested {
			return errStop
		}
		r.State = Running
		return nil
	}); err != nil {
		if errors.Is(err, errStop) {
			if err := w.cleanUp(); err != nil {
				return errors.Join(errStopFailed, err)
			}
		}
		return err
	}

	out, err := os.OpenFile(round.Output, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer out.Close()
	// Open a separate descriptor so the reader and the child have separate offsets.
	events, err := os.Open(round.Output)
	if err != nil {
		return err
	}
	defer events.Close()
	readEvents := w.eventReader(bufio.NewReader(events), adapter)
	cmd := exec.Command(w.record.Program, adapter.startArgs(w.record)...)
	cmd.Env, cmd.Dir = programEnv(), w.record.Worktree
	cmd.Stdin, cmd.Stdout, cmd.Stderr = prompt, out, os.Stderr
	if err := w.supervise(cmd, readEvents, adapter.interrupt); err != nil {
		return fmt.Errorf("running %s: %w", w.record.Program, err)
	}

	result, err := os.OpenFile(round.Result, os.O_RDWR, 0)
	if err != nil {
		return fmt.Errorf("opening review result: %w", err)
	}
	defer result.Close()
	return errors.Join(syncResult(result), w.store.syncDirectory(filepath.Dir(round.Result)))
}

func syncResult(result interface {
	Stat() (os.FileInfo, error)
	Sync() error
}) error {
	info, err := result.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("review result is not a regular file")
	}
	if info.Size() == 0 {
		return fmt.Errorf("review result is empty")
	}
	return result.Sync()
}

func (w *runner) eventReader(events *bufio.Reader, adapter adapter) func() error {
	var partial []byte
	found := false
	return func() error {
		for !found {
			line, err := events.ReadBytes('\n')
			partial = append(partial, line...)
			if id := adapter.conversationID(bytes.TrimSpace(partial)); id != "" {
				found = true
				return w.store.updateRound(w.record.Number, func(r *Record, _ *Round) error {
					r.ConversationID = id
					return nil
				})
			}
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return err
			}
			partial = partial[:0]
		}
		return nil
	}
}

func (w *runner) supervise(program *exec.Cmd, events func() error, interrupt func(int) error) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	if program.Err != nil {
		return program.Err
	}
	permission, goAhead, err := os.Pipe()
	if err != nil {
		return err
	}
	defer goAhead.Close()
	ready, readyWrite, err := os.Pipe()
	if err != nil {
		permission.Close()
		return err
	}
	defer ready.Close()
	cmd := exec.Command(self, append([]string{"_headless-exec", program.Path}, program.Args[1:]...)...)
	cmd.Dir, cmd.Env = program.Dir, program.Env
	cmd.Stdin, cmd.Stdout, cmd.Stderr = program.Stdin, program.Stdout, program.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.ExtraFiles = []*os.File{permission, readyWrite}
	startErr := cmd.Start()
	permission.Close()
	readyWrite.Close()
	if startErr != nil {
		return startErr
	}
	if err := ready.SetReadDeadline(time.Now().Add(30 * time.Second)); err == nil {
		var token [1]byte
		_, err = io.ReadFull(ready, token[:])
		if err == nil {
			ready.Close()
		} else {
			goAhead.Close()
			_ = cmd.Wait()
			return err
		}
	} else {
		goAhead.Close()
		_ = cmd.Wait()
		return err
	}
	pid := cmd.Process.Pid
	table, err := w.store.snapshot()
	rootStart := table[pid].Start
	if err == nil && rootStart.IsZero() {
		err = fmt.Errorf("program pid %d is missing from the process table", pid)
	}
	if err == nil {
		w.known[pid] = rootStart
		table.collect(w.known, w.groups, w.record.Latest().Start, w.record.Latest().RunnerPID)
		err = w.store.updateRound(w.record.Number, func(_ *Record, round *Round) error {
			round.ProgramPID, round.ProgramStart = pid, rootStart
			round.Descendants = w.known
			if round.StopRequested {
				return errStop
			}
			return nil
		})
	}
	if err != nil {
		goAhead.Close()
		_ = cmd.Wait()
		return err
	}
	_, err = goAhead.Write([]byte{1})
	goAhead.Close()
	if err != nil {
		_ = cmd.Wait()
		return err
	}

	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	tick := time.NewTicker(checkInterval)
	defer tick.Stop()
	sample := time.NewTicker(processInterval)
	defer sample.Stop()
	var sampled <-chan processTable
	var deadline time.Time
	var runErr, streamErr error
	exited := false
	for {
		if events != nil && streamErr == nil {
			streamErr = events()
		}
		select {
		case runErr = <-done:
			exited = true
		default:
		}
		if deadline.IsZero() {
			r, err := w.store.byNumber(w.record.Number)
			streamErr = errors.Join(streamErr, err)
			if streamErr != nil || r.Latest().StopRequested {
				deadline = time.Now().Add(stopGrace)
				streamErr = errors.Join(streamErr, w.discover())
				if !exited {
					streamErr = errors.Join(streamErr, w.signal(pid, rootStart, interrupt))
				}
			}
		}
		if !deadline.IsZero() && (exited || !time.Now().Before(deadline)) {
			if err := w.cleanUp(); err != nil {
				return errors.Join(errStopFailed, streamErr, err)
			}
			if !exited {
				select {
				case <-done:
				case <-time.After(2 * checkInterval):
					return errors.Join(errStopFailed, streamErr, fmt.Errorf("pid %d did not exit after SIGKILL", pid))
				}
			}
			if streamErr != nil {
				return errors.Join(errStopFailed, streamErr)
			}
			return errStop
		}
		if exited {
			if events != nil {
				return errors.Join(runErr, events())
			}
			return runErr
		}
		select {
		case runErr = <-done:
			exited = true
		case <-tick.C:
		case <-sample.C:
			if sampled == nil {
				result := make(chan processTable, 1)
				sampled = result
				go func() {
					table, _ := w.store.snapshot()
					result <- table
				}()
			}
		case table := <-sampled:
			sampled = nil
			if table != nil {
				if deadline.IsZero() {
					streamErr = errors.Join(streamErr, w.remember(table))
				} else {
					w.collect(table)
				}
			}
		}
	}
}

func (w *runner) collect(table processTable) bool {
	return w.groups != nil && table.collect(w.known, w.groups, w.record.Latest().Start, w.record.Latest().RunnerPID)
}

func (w *runner) remember(table processTable) error {
	if !w.collect(table) {
		return nil
	}
	return w.store.updateRound(w.record.Number, func(_ *Record, round *Round) error {
		round.Descendants = w.known
		return nil
	})
}

func (w *runner) discover() error {
	table, err := w.store.snapshot()
	if err == nil {
		w.collect(table)
	}
	return err
}

func (w *runner) checkFinished() error {
	table, err := w.store.snapshot()
	if err != nil {
		return err
	}
	w.collect(table)
	if live := table.remaining(w.known, w.groups); len(live) > 0 {
		return fmt.Errorf("review left live processes %v", live)
	}
	return nil
}

// Read an identity immediately before each signal, including individual
// descendants. The kernel still identifies the target by its numeric PID.
func (w *runner) signal(pid int, start time.Time, send func(int) error) error {
	table, err := w.store.snapshot()
	if err != nil || !table.matches(pid, start) || (w.record != nil && table.earlierBoot(w.record.Latest().Start)) {
		return err
	}
	if err := send(pid); err != nil {
		if !errors.Is(err, syscall.ESRCH) {
			return fmt.Errorf("signalling pid %d: %w", pid, err)
		}
		return nil
	}
	if w.signalled != nil {
		w.signalled[pid] = true
	}
	return nil
}

func (w *runner) killPass(table processTable) error {
	var signalErr error
	for pid, start := range w.known {
		if table.matches(pid, start) {
			signalErr = errors.Join(signalErr, w.signal(pid, start, func(pid int) error {
				return syscall.Kill(pid, syscall.SIGKILL)
			}))
		}
	}
	return signalErr
}

func (w *runner) cleanUp() error {
	table, err := w.store.snapshot()
	if err != nil {
		return err
	}
	var signalErr error
	for range 5 {
		w.collect(table)
		if len(table.remaining(w.known, w.groups)) == 0 {
			break
		}
		signalErr = errors.Join(signalErr, w.killPass(table))
		time.Sleep(checkInterval)
		table, err = w.store.snapshot()
		if err != nil {
			return errors.Join(signalErr, err)
		}
	}
	w.collect(table)
	w.ended = w.ended[:0]
	for pid := range w.signalled {
		if !table.matches(pid, w.known[pid]) {
			w.ended = append(w.ended, pid)
		}
	}
	slices.Sort(w.ended)
	if live := table.remaining(w.known, w.groups); len(live) > 0 {
		return errors.Join(signalErr, fmt.Errorf("processes %v did not exit after SIGKILL or could not be identified safely", live))
	}
	return signalErr
}

func (s Store) stopOrphan(ctx context.Context, number int, round *Round) ([]int, error) {
	if round.ProgramPID == 0 && len(round.Descendants) == 0 {
		return nil, fmt.Errorf("headless round broke off before launching a program")
	}
	var ended []int
	err := manifest.WithLock(completionPath(filepath.Dir(round.Brief)), func() error {
		record, err := s.byNumber(number)
		if err != nil {
			return err
		}
		round := record.Latest()
		if round.State == Stopped {
			ended = round.EndedPIDs
			return nil
		}
		adapter, err := programAdapter(record.Program)
		if err != nil {
			return err
		}
		known := round.Descendants
		if known == nil {
			known = make(map[int]time.Time)
		}
		if round.ProgramPID > 0 {
			known[round.ProgramPID] = round.ProgramStart
		}
		w := runner{store: s, record: record, known: known, signalled: make(map[int]bool)}
		var stopErr error
		if round.ProgramPID > 0 {
			stopErr = errors.Join(stopErr, w.signal(round.ProgramPID, round.ProgramStart, adapter.interrupt))
		}
		deadline := time.Now().Add(stopGrace)
		for time.Now().Before(deadline) {
			table, err := s.snapshot()
			if err != nil {
				stopErr = errors.Join(stopErr, err)
				break
			}
			if !table.matches(round.ProgramPID, round.ProgramStart) {
				break
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(processInterval):
			}
		}
		stopErr = errors.Join(stopErr, w.cleanUp())
		ended = w.ended
		writeErr := s.updateRound(number, func(_ *Record, r *Round) error {
			r.State, r.End, r.Failure, r.EndedPIDs = Stopped, time.Now().UTC(), "", ended
			if stopErr != nil {
				r.State, r.Failure = Failed, stopErr.Error()
			}
			return nil
		})
		return errors.Join(stopErr, writeErr)
	})
	return ended, err
}
