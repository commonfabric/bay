package headless

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"github.com/commonfabric/bay/internal/detach"
)

const (
	startTimeout = 10 * time.Second
	stopGrace    = 10 * time.Second
	gateInterval = 15 * time.Second
)

var errStop = errors.New("stop requested")

// Start saves the brief, then waits for the detached runner to publish a record.
func (s Store) Start(record Record, brief []byte, executable string) (string, error) {
	if err := ValidateReview(record.Program, record.Role); err != nil {
		return "", err
	}
	if _, err := exec.LookPath(record.Program); err != nil {
		return "", err
	}
	if record.Worktree == "" {
		return "", fmt.Errorf("the bay has no working folder")
	}
	if !filepath.IsAbs(record.Worktree) {
		return "", fmt.Errorf("headless reviews require an absolute worktree path (got %q)", record.Worktree)
	}
	key, err := folderKey(record.Worktree)
	if err != nil {
		return "", fmt.Errorf("checking bay folder: %w", err)
	}
	number, dir, err := s.allocate()
	if err != nil {
		return "", err
	}
	dir, err = filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	record.Number, record.Folder = number, key
	record.Created = time.Now().UTC()
	record.BriefPath = filepath.Join(dir, "brief")
	record.EventsPath = filepath.Join(dir, "events.jsonl")
	record.StderrPath = filepath.Join(dir, "stderr.log")
	record.ResultPath = filepath.Join(dir, "result.md")
	if err := os.WriteFile(record.BriefPath, brief, 0o600); err != nil {
		return "", fmt.Errorf("saving review brief: %w", err)
	}
	if err := launchRunner(executable, dir, &record); err != nil {
		return "", fmt.Errorf("starting review %s: %w (see %s)", record.ID(), err, record.StderrPath)
	}

	tick := time.NewTicker(checkInterval)
	defer tick.Stop()
	timeout := time.NewTimer(startTimeout)
	defer timeout.Stop()
	for {
		r, err := loadRecord(dir)
		if err == nil {
			if r.Error == errBayClosing.Error() {
				return "", fmt.Errorf("review %s: %w (see %s)", r.ID(), errBayClosing, r.StderrPath)
			}
			return r.ID(), nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		select {
		case <-tick.C:
		case <-timeout.C:
			return "", fmt.Errorf("review %s did not start within %s (see %s)", record.ID(), startTimeout, record.StderrPath)
		}
	}
}

func launchRunner(executable, dir string, record *Record) error {
	input, send, err := os.Pipe()
	if err != nil {
		return err
	}
	defer send.Close()
	log, err := os.OpenFile(record.StderrPath, os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		input.Close()
		return err
	}
	defer log.Close()
	cmd := exec.Command(executable, "_headless-run", dir)
	cmd.Stdin, cmd.Stderr = input, log
	err = detach.Start(cmd)
	input.Close()
	if err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return json.NewEncoder(send).Encode(record)
}

// Run owns the record and locks for a single review.
func Run(dir string, input io.Reader) error {
	lock, err := openLock(runnerLock(dir), syscall.LOCK_EX)
	if err != nil {
		return err
	}
	defer lock.Close()

	if _, err := os.Stat(recordPath(dir)); err == nil {
		return fmt.Errorf("review record already exists in %s", dir)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	var r Record
	if err := json.NewDecoder(input).Decode(&r); err != nil {
		return fmt.Errorf("reading review metadata: %w", err)
	}
	s := Store{root: filepath.Dir(filepath.Dir(dir))}
	physical, locks, err := s.lockWorktree(r.Worktree, r.Folder)
	if err == nil {
		r.Worktree = physical
		err = runReview(dir, &r)
		// The folder locks are released before the terminal record is
		// saved, so a caller woken by that record can close the worktree.
		closeLocks(locks)
	}
	r.State = Done
	switch {
	case errors.Is(err, errStop):
		r.State = Stopped
	case err != nil:
		r.State, r.Error = Failed, err.Error()
		fmt.Fprintln(os.Stderr, err)
	}
	ended := time.Now().UTC()
	r.Ended = &ended
	return saveRecord(dir, &r)
}

func runReview(dir string, r *Record) error {
	r.State = Waiting
	if err := saveRecord(dir, r); err != nil {
		return err
	}

	poller := time.NewTicker(checkInterval)
	defer poller.Stop()
	if err := waitForGate(dir, r.Dock+"/"+r.BayID+": "+r.ID(), poller.C); err != nil {
		return err
	}
	if err := checkStop(dir); err != nil {
		return err
	}

	adapter, err := programAdapter(r.Program)
	if err != nil {
		return err
	}
	prompt, err := os.ReadFile(r.BriefPath)
	if err != nil {
		return err
	}
	out, err := os.OpenFile(r.EventsPath, os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer out.Close()
	events, err := os.Open(r.EventsPath)
	if err != nil {
		return err
	}
	defer events.Close()

	cmd := exec.Command(r.Program, adapter.startArgs(r, string(prompt))...)
	cmd.Dir, cmd.Env = r.Worktree, programEnv()
	cmd.Stdout, cmd.Stderr = out, os.Stderr
	// A nil Stdin connects the command to the null device.
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("starting %s: %w", r.Program, err)
	}
	started := time.Now().UTC()
	r.Started, r.State = &started, Running
	recordErr := saveRecord(dir, r)
	waitErr := superviseCodex(dir, cmd, poller.C, eventReader(events, adapter, dir, r))
	exitCode := cmd.ProcessState.ExitCode()
	r.ExitCode = &exitCode

	resultErr := syncResult(r.ResultPath)
	if errors.Is(waitErr, errStop) || errors.Is(checkStop(dir), errStop) {
		return errStop
	}
	if waitErr != nil {
		return errors.Join(recordErr, fmt.Errorf("running %s: %w", r.Program, waitErr))
	}
	return errors.Join(recordErr, resultErr)
}

func checkStop(dir string) error {
	_, err := os.Stat(stopPath(dir))
	switch {
	case errors.Is(err, os.ErrNotExist):
		return nil
	case err == nil:
		return errStop
	default:
		return err
	}
}

func waitForGate(dir, label string, tick <-chan time.Time) error {
	gate, err := exec.LookPath("load-gate")
	if errors.Is(err, exec.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := checkStop(dir); err != nil {
		return err
	}

	var finished <-chan error
	retry := time.NewTimer(0)
	defer retry.Stop()
	for {
		select {
		case <-retry.C:
			cmd := exec.Command(gate, "--check", "--label", label)
			cmd.Env, cmd.Stderr = programEnv(), os.Stderr
			if err := cmd.Start(); err != nil {
				return fmt.Errorf("starting load-gate: %w", err)
			}
			finished = waitProcess(cmd)
		case err := <-finished:
			if err == nil {
				return nil
			}
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != 75 {
				return fmt.Errorf("checking load-gate: %w", err)
			}
			finished = nil
			retry.Reset(gateInterval)
		case <-tick:
			if err := checkStop(dir); err != nil {
				return err
			}
		}
	}
}

func waitProcess(cmd *exec.Cmd) <-chan error {
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	return done
}

func superviseCodex(dir string, cmd *exec.Cmd, tick <-chan time.Time, readEvents func() error) error {
	done := waitProcess(cmd)
	var kill <-chan time.Time
	var stopTimer *time.Timer
	var eventErr, stopErr error
	for {
		select {
		case err := <-done:
			if eventErr == nil {
				eventErr = readEvents()
			}
			if stopTimer != nil {
				stopTimer.Stop()
				return errStop
			}
			return errors.Join(err, eventErr, stopErr)
		case <-tick:
			if eventErr == nil {
				eventErr = readEvents()
			}
			if stopTimer == nil && stopErr == nil {
				stopErr = checkStop(dir)
				if errors.Is(stopErr, errStop) {
					_ = cmd.Process.Signal(os.Interrupt)
					stopTimer = time.NewTimer(stopGrace)
					kill = stopTimer.C
				}
			}
		case <-kill:
			_ = cmd.Process.Kill()
			kill = nil
		}
	}
}

// Read from a separate descriptor so Codex's writes go directly to disk.
func eventReader(file *os.File, adapter adapter, dir string, r *Record) func() error {
	events := bufio.NewReader(file)
	var partial []byte
	return func() error {
		for r.ConversationID == "" {
			line, err := events.ReadBytes('\n')
			partial = append(partial, line...)
			if id := adapter.conversationID(bytes.TrimSpace(partial)); id != "" {
				r.ConversationID = id
				return saveRecord(dir, r)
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

func syncResult(path string) error {
	result, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return fmt.Errorf("opening review result: %w", err)
	}
	defer result.Close()
	info, err := result.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("review result is not a regular file")
	}
	if err := result.Sync(); err != nil {
		return err
	}
	if info.Size() == 0 {
		return fmt.Errorf("review result is empty")
	}
	return nil
}
