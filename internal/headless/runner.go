package headless

import (
	"bufio"
	"bytes"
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
	if err := ValidateRound(record.Program, record.Role); err != nil {
		return "", err
	}
	if _, err := exec.LookPath(record.Program); err != nil {
		return "", err
	}
	if record.Worktree == "" {
		return "", fmt.Errorf("the bay has no working folder")
	}
	if !filepath.IsAbs(record.Worktree) {
		if record.Role == Implement {
			return "", fmt.Errorf("headless implement rounds require an absolute worktree path (got %q)", record.Worktree)
		}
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
	if record.Role == Implement {
		// The round may use only this git folder, found now, before the
		// runner starts.
		if record.GitDir, record.GitDirKey, err = gitDirKey(record.Worktree); err != nil {
			return "", err
		}
	}
	record.Created = time.Now().UTC()
	reviewFiles(dir, &record)
	if err := os.WriteFile(record.BriefPath, brief, 0o600); err != nil {
		return "", fmt.Errorf("saving %s brief: %w", record.Role, err)
	}
	if err := writeReviewRecord(startupPath(dir), &record); err != nil {
		return "", fmt.Errorf("saving %s launch metadata: %w", record.Role, err)
	}
	if err := launchRunner(executable, dir, record.StderrPath); err != nil {
		return "", fmt.Errorf("starting %s %s: %w (see %s)", record.Role, record.ID(), err, record.StderrPath)
	}

	tick := time.NewTicker(checkInterval)
	defer tick.Stop()
	timeout := time.NewTimer(startTimeout)
	defer timeout.Stop()
	timedOut := false
	for {
		r, err := loadRecord(dir)
		if err == nil {
			switch r.Error {
			case errBayClosing.Error():
				return "", fmt.Errorf("%s %s: %w (see %s)", r.Role, r.ID(), errBayClosing, r.StderrPath)
			case errWriterBusy.Error():
				return "", fmt.Errorf("%s %s: %w (see %s)", r.Role, r.ID(), errWriterBusy, r.StderrPath)
			}
			return r.ID(), nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		if timedOut {
			timeoutErr := fmt.Errorf("%s %s did not start within %s (see %s)", record.Role, record.ID(), startTimeout, record.StderrPath)
			if err := requestStop(dir); err != nil {
				return "", errors.Join(timeoutErr, fmt.Errorf("requesting a stop: %w", err))
			}
			return "", timeoutErr
		}
		select {
		case <-tick.C:
		case <-timeout.C:
			timedOut = true
		}
	}
}

func launchRunner(executable, dir, stderrPath string) error {
	log, err := os.OpenFile(stderrPath, os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer log.Close()
	cmd := exec.Command(executable, "_headless-run", dir)
	cmd.Stderr = log
	if err := detach.Start(cmd); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

// Run owns the record and locks for a single round.
func Run(dir string) error {
	runErr := checkStop(dir)
	lock, err := openLock(runnerLock(dir), os.O_CREATE|os.O_RDWR, syscall.LOCK_EX, folderLockTimeout)
	if err != nil {
		return err
	}
	defer lock.Close()

	if _, err := os.Stat(recordPath(dir)); err == nil {
		return fmt.Errorf("review record already exists in %s", dir)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	r, err := readReviewRecord(startupPath(dir))
	if err != nil {
		return fmt.Errorf("reading review launch metadata: %w", err)
	}
	if runErr == nil {
		runErr = checkStop(dir)
	}
	var locks []*os.File
	var writer *os.File
	if runErr == nil {
		s := Store{root: filepath.Dir(filepath.Dir(dir))}
		var physical string
		physical, locks, runErr = s.lockWorktree(r.Worktree, r.Folder)
		if runErr == nil {
			r.Worktree = physical
			if r.Role == Implement {
				if runErr = checkGitDir(&r); runErr == nil {
					writer, runErr = s.lockWriter(r.GitDirKey, os.O_CREATE|os.O_RDWR, folderLockTimeout)
				}
			}
		}
	}
	if stopErr := checkStop(dir); stopErr != nil {
		runErr = stopErr
	}
	if runErr == nil {
		r.State = Waiting
		runErr = saveRecord(dir, &r)
		if runErr == nil {
			runErr = runRound(dir, &r)
		}
	}
	// Release the worktree locks before publishing the terminal record.
	closeFile(writer)
	closeLocks(locks)

	r.State = Done
	switch {
	case errors.Is(runErr, errStop):
		r.State = Stopped
	case runErr != nil:
		r.State, r.Error = Failed, runErr.Error()
		fmt.Fprintln(os.Stderr, runErr)
	}
	ended := time.Now().UTC()
	r.Ended = &ended
	return saveRecord(dir, &r)
}

// checkGitDir fails when the worktree's own git folder is no longer the
// one found when the round started, by path or by identity.
func checkGitDir(r *Record) error {
	gitDir, key, err := gitDirKey(r.Worktree)
	if err != nil {
		return err
	}
	if gitDir != r.GitDir || key != r.GitDirKey {
		return errGitDirChanged
	}
	return nil
}

func runRound(dir string, r *Record) error {
	poller := time.NewTicker(checkInterval)
	defer poller.Stop()
	if err := waitForGate(dir, r.Dock+"/"+r.BayID+": "+r.ID(), poller.C); err != nil {
		return err
	}
	if key, err := folderKey(r.Worktree); err != nil || key != r.Folder {
		return errBayClosing
	}
	if r.Role == Implement {
		var err error
		r.WritableRoots, err = ImplementRoots(r.Worktree)
		if err != nil {
			return err
		}
		// The writer lock is for the git folder found when the round
		// started.
		if err := checkGitDir(r); err != nil {
			return err
		}
		if own := r.WritableRoots[len(r.WritableRoots)-1]; !SameFolder(own, r.GitDir) {
			return errGitDirChanged
		}
	}
	adapter, err := programAdapter(r.Program)
	if err != nil {
		return err
	}
	prompt, err := os.Open(r.BriefPath)
	if err != nil {
		return err
	}
	defer prompt.Close()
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

	args, err := adapter.startArgs(r)
	if err != nil {
		return err
	}
	cmd := exec.Command(r.Program, args...)
	cmd.Dir, cmd.Env = r.Worktree, programEnv(r.Role)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = prompt, out, os.Stderr
	readEvents := eventReader(events, adapter, dir, r)
	publishRunning := func() error {
		started := time.Now().UTC()
		r.Started, r.State = &started, Running
		return saveRecord(dir, r)
	}
	if r.Role == Implement {
		r.HeadBefore = worktreeHead(r.Worktree)
	}
	if err := checkStop(dir); err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("starting %s: %w", r.Program, err)
	}
	waitErr := superviseCodex(dir, cmd, poller.C, publishRunning, readEvents)
	exitCode := cmd.ProcessState.ExitCode()
	r.ExitCode = &exitCode
	if r.Role == Implement {
		r.HeadAfter = worktreeHead(r.Worktree)
	}

	resultErr := syncResult(r.ResultPath, r.Role)
	return roundOutcome(r.Program, waitErr, exitCode, resultErr)
}

// roundOutcome reads a Codex that exited 0 with a result as done, even
// after a stop request, since it finished before the interrupt reached it.
func roundOutcome(program string, waitErr error, exitCode int, resultErr error) error {
	if errors.Is(waitErr, errStop) {
		if exitCode == 0 && resultErr == nil {
			return nil
		}
		return errStop
	}
	if waitErr != nil {
		return fmt.Errorf("running %s: %w", program, waitErr)
	}
	return resultErr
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
			cmd.Env, cmd.Stderr = programEnv(Review), os.Stderr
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

func superviseCodex(dir string, cmd *exec.Cmd, tick <-chan time.Time, publishRunning, readEvents func() error) error {
	var kill <-chan time.Time
	var stopTimer *time.Timer
	var eventErr, stopErr error
	var signalled bool
	checkStopRequest := func() {
		// Only a stop request ends the checks; a failed read is retried.
		if err := checkStop(dir); errors.Is(err, errStop) {
			stopErr = err
			signalled = cmd.Process.Signal(os.Interrupt) == nil
			stopTimer = time.NewTimer(stopGrace)
			kill = stopTimer.C
		}
	}
	checkStopRequest()
	recordErr := publishRunning()
	done := waitProcess(cmd)
	for {
		select {
		case err := <-done:
			if eventErr == nil {
				eventErr = readEvents()
			}
			if stopTimer != nil {
				stopTimer.Stop()
			}
			if signalled {
				return errStop
			}
			if errors.Is(stopErr, errStop) {
				stopErr = nil
			}
			return errors.Join(err, eventErr, stopErr, recordErr)
		case <-tick:
			if eventErr == nil {
				eventErr = readEvents()
			}
			if stopTimer == nil && stopErr == nil {
				checkStopRequest()
			}
		case <-kill:
			if cmd.Process.Kill() == nil {
				signalled = true
			}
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

func syncResult(path, role string) error {
	result, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return fmt.Errorf("opening %s result: %w", role, err)
	}
	defer result.Close()
	info, err := result.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s result is not a regular file", role)
	}
	if err := result.Sync(); err != nil {
		return err
	}
	if info.Size() == 0 {
		return fmt.Errorf("%s result is empty", role)
	}
	return nil
}
