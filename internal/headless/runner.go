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
	"strconv"
	"syscall"
	"time"

	"github.com/commonfabric/bay/internal/detach"
	"github.com/commonfabric/bay/internal/manifest"
)

const (
	checkInterval   = 100 * time.Millisecond
	processInterval = 2 * time.Second
	stopGrace       = 10 * time.Second
)

var errStop = errors.New("stop requested")

// Start gives the runner its own session and publishes its identity before
// releasing the store lock. The runner takes that lock before reading the round.
func (s Store) Start(record Record, brief []byte, executable string) (string, error) {
	if err := ValidateReview(record.Program, record.Role); err != nil {
		return "", err
	}
	if _, err := exec.LookPath(record.Program); err != nil {
		return "", err
	}

	var worker *exec.Cmd
	var dir string
	err := s.withManifest(func(m *manifest.Manifest) error {
		bay, err := checkSurface(m, record.Dock, record.BayID, record.Name)
		if err != nil {
			return err
		}
		if bay.Path == "" {
			return fmt.Errorf("bay %q has no working directory", record.BayID)
		}
		record.Worktree = bay.Path
		return s.update(func(rs *records) error {
			if record.Name == "" {
				record.Name = bay.UniqueSurfaceName("review", rs.openNames(record.Dock, record.BayID))
			} else if err := rs.checkName(record.Dock, record.BayID, record.Name); err != nil {
				return err
			}
			record.Number, record.State = 1, Open
			for _, existing := range rs.Agents {
				record.Number = max(record.Number, existing.Number+1)
			}
			dir, err = os.MkdirTemp(filepath.Dir(s.path), "headless-round-")
			if err != nil {
				return err
			}
			round := Round{
				State: Waiting, Start: time.Now().UTC(),
				Brief: filepath.Join(dir, "brief.txt"), Output: filepath.Join(dir, "output.jsonl"),
				Error: filepath.Join(dir, "error.log"), Result: filepath.Join(dir, "result.txt"),
			}
			if err := os.WriteFile(round.Brief, brief, 0o600); err != nil {
				return err
			}
			log, err := os.Create(round.Error)
			if err != nil {
				return err
			}
			defer log.Close()
			ready, notify, err := os.Pipe()
			if err != nil {
				return err
			}
			defer ready.Close()
			cmd := exec.Command(executable, "_headless-run", s.manifestPath, strconv.Itoa(record.Number), dir)
			cmd.Dir = record.Worktree
			cmd.Stderr = log
			cmd.ExtraFiles = []*os.File{notify}
			startErr := detach.Start(cmd)
			notify.Close()
			if startErr != nil {
				return fmt.Errorf("starting headless runner: %w", startErr)
			}
			worker = cmd
			if err := ready.SetReadDeadline(time.Now().Add(30 * time.Second)); err != nil {
				return err
			}
			var started [1]byte
			if _, err := io.ReadFull(ready, started[:]); err != nil {
				return fmt.Errorf("waiting for headless runner to start: %w", err)
			}
			table, err := s.snapshot()
			if err != nil {
				return err
			}
			runner, ok := table[cmd.Process.Pid]
			if !ok {
				return fmt.Errorf("headless runner pid %d is missing from the process table", cmd.Process.Pid)
			}
			round.RunnerPID, round.RunnerStart = runner.PID, runner.Start
			record.Rounds = []Round{round}
			rs.Agents = append(rs.Agents, record)
			return nil
		})
	})
	if err != nil {
		if worker != nil {
			_ = worker.Process.Kill()
			_ = worker.Wait()
		}
		if dir != "" {
			_ = os.RemoveAll(dir)
		}
		return "", err
	}
	go func() { _ = worker.Wait() }()
	return record.Name, nil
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

func (s Store) Wait(ctx context.Context, dock, bay, name string) (*Round, error) {
	r, err := s.Show(dock, bay, name)
	if err != nil {
		return nil, err
	}
	return s.wait(ctx, r)
}

func completionPath(dir string) string { return filepath.Join(dir, "completion") }

func (s Store) wait(ctx context.Context, r *Record) (*Round, error) {
	if !r.Latest().Active() {
		return r.Latest(), nil
	}
	// The kernel releases the completion lock even if the runner crashes.
	path := completionPath(filepath.Dir(r.Latest().Brief))
	done := make(chan error, 1)
	go func() { done <- manifest.WithLock(path, func() error { return nil }) }()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case err := <-done:
		if err != nil {
			return nil, err
		}
	}
	r, err := s.byNumber(r.Number)
	if err != nil {
		return nil, err
	}
	if r.Latest().Active() {
		r.Latest().State = BrokenOff
	}
	return r.Latest(), nil
}

func (s Store) Stop(ctx context.Context, dock, bay, name string) error {
	var record *Record
	if err := s.update(func(rs *records) error {
		var err error
		record, err = rs.find(dock, bay, name)
		if err != nil {
			return err
		}
		if err := s.refresh([]Record{*record}); err != nil {
			return err
		}
		if !record.Latest().Active() {
			return fmt.Errorf("agent %q has no round in progress (%s)", name, record.Latest().State)
		}
		record.Latest().StopRequested = true
		return nil
	}); err != nil {
		return err
	}
	round, err := s.wait(ctx, record)
	if err == nil && round.State != Stopped {
		err = fmt.Errorf("round %s while stopping agent %q", round.State, name)
	}
	return err
}

// Run holds the completion lock from before the starter publishes this round
// until after the final store write.
func (s Store) Run(number int, dir string, ready io.WriteCloser) error {
	defer ready.Close()
	return manifest.WithLock(completionPath(dir), func() error {
		if _, err := ready.Write([]byte{1}); err != nil {
			return err
		}
		if err := ready.Close(); err != nil {
			return err
		}
		return s.runRound(number, dir)
	})
}

func (s Store) runRound(number int, dir string) error {
	record, err := s.readRecord(func(rs *records) (*Record, error) { return rs.byNumber(number) })
	if err != nil {
		return err
	}
	round := record.Latest()
	if round.RunnerPID != os.Getpid() || !round.Active() || filepath.Dir(round.Brief) != dir {
		return fmt.Errorf("process does not own headless round %d", number)
	}

	worker := runner{store: s, record: record, known: make(map[int]time.Time)}
	runErr := worker.run()
	state := Done
	if runErr != nil {
		state = Failed
		if errors.Is(runErr, errStop) {
			state = Stopped
		} else {
			fmt.Fprintln(os.Stderr, runErr)
		}
	}
	finish := func(_ *Record, round *Round) error {
		if round.StopRequested && state != Stopped {
			return errStop
		}
		round.State, round.End = state, time.Now().UTC()
		return nil
	}
	err = s.updateRound(number, finish)
	if errors.Is(err, errStop) {
		if err := worker.killRemaining(); err != nil {
			return err
		}
		state = Stopped
		err = s.updateRound(number, finish)
	}
	return err
}

type runner struct {
	store  Store
	record *Record
	known  map[int]time.Time
}

func (w *runner) run() error {
	round := w.record.Latest()
	adapter, err := programAdapter(w.record.Program)
	if err != nil {
		return err
	}
	prompt, err := os.ReadFile(round.Brief)
	if err != nil {
		return err
	}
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
			if err := w.killRemaining(); err != nil {
				return err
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
	cmd := exec.Command(w.record.Program, adapter.startArgs(w.record, string(prompt))...)
	cmd.Env, cmd.Dir = programEnv(), w.record.Worktree
	cmd.Stdout, cmd.Stderr = out, os.Stderr
	// A nil Cmd.Stdin connects the process to os.DevNull.
	if err := w.supervise(cmd, readEvents, adapter.interrupt); err != nil {
		return fmt.Errorf("running %s: %w", w.record.Program, err)
	}

	result, err := os.OpenFile(round.Result, os.O_RDWR, 0)
	if err != nil {
		return fmt.Errorf("opening review result: %w", err)
	}
	defer result.Close()
	return syncResult(result)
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

func (w *runner) supervise(cmd *exec.Cmd, events func() error, interrupt func(int) error) error {
	if err := cmd.Start(); err != nil {
		return err
	}
	pid := cmd.Process.Pid
	// Keep the child unreaped until its initial identity has been read.
	table, err := w.store.snapshot()
	if err != nil {
		return errors.Join(err, cmd.Process.Kill(), cmd.Wait())
	}
	rootStart := table[pid].Start
	if !rootStart.IsZero() {
		w.known[pid] = rootStart
		table.collect(w.known)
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
		r, err := w.store.byNumber(w.record.Number)
		if err != nil {
			streamErr = errors.Join(streamErr, err)
		}
		if deadline.IsZero() && (streamErr != nil || r.Latest().StopRequested) {
			deadline = time.Now().Add(stopGrace)
			if !exited {
				now, err := w.store.snapshot()
				if err != nil {
					fmt.Fprintln(os.Stderr, err)
				} else {
					now.collect(w.known)
					if now.matches(pid, rootStart) {
						if err := interrupt(pid); err != nil && !errors.Is(err, syscall.ESRCH) {
							fmt.Fprintln(os.Stderr, err)
						}
					}
				}
			}
		}
		if !deadline.IsZero() && (exited || !time.Now().Before(deadline)) {
			if err := w.killRemaining(); err != nil {
				return errors.Join(streamErr, err)
			}
			if !exited {
				select {
				case <-done:
				case <-time.After(checkInterval):
					return errors.Join(streamErr, fmt.Errorf("pid %d did not exit after stop", pid))
				}
			}
			if streamErr != nil {
				return streamErr
			}
			return errStop
		}
		if exited {
			// The program can write the last event between the read and Wait.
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
				table.collect(w.known)
			}
		}
	}
}

func (w *runner) killRemaining() error {
	table, err := w.store.snapshot()
	if err != nil {
		return err
	}
	table.collect(w.known)
	var signalErr error
	for pid, start := range w.known {
		if table.matches(pid, start) {
			if err := syscall.Kill(pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
				signalErr = errors.Join(signalErr, fmt.Errorf("stopping pid %d: %w", pid, err))
			}
		}
	}
	return signalErr
}
