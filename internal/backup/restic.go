package backup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"sort"
	"strings"
)

// Tag marks the snapshots that bay makes in a repository.
const Tag = "bay"

// Restic runs restic against one repository.
type Restic struct {
	Program         string
	Repository      string
	PasswordCommand string
	Env             map[string]string
	// Stdout and Stderr receive the output of the commands that are not
	// read by bay, such as init and restore. Nil discards it.
	Stdout, Stderr io.Writer
	// Background runs restic with the disk priority of background work,
	// on macOS, so that its reads and writes give way to those of the
	// programs in use.
	Background bool
}

func (r Restic) command(ctx context.Context, args ...string) *exec.Cmd {
	program := r.Program
	if r.Background && runtime.GOOS == "darwin" {
		if taskpolicy, err := exec.LookPath("taskpolicy"); err == nil {
			if resolved, err := exec.LookPath(program); err == nil {
				args = append([]string{"-d", "throttle", resolved}, args...)
				program = taskpolicy
			}
		}
	}
	cmd := exec.CommandContext(ctx, program, args...)
	env := append(os.Environ(), "RESTIC_REPOSITORY="+r.Repository)
	if r.PasswordCommand != "" {
		env = append(env, "RESTIC_PASSWORD_COMMAND="+r.PasswordCommand)
	}
	keys := make([]string, 0, len(r.Env))
	for k := range r.Env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		env = append(env, k+"="+r.Env[k])
	}
	cmd.Env = env
	return cmd
}

// run runs restic, passing its output to r.Stdout and r.Stderr.
func (r Restic) run(ctx context.Context, args ...string) error {
	cmd := r.command(ctx, args...)
	var stderr bytes.Buffer
	cmd.Stdout = r.Stdout
	cmd.Stderr = &stderr
	if r.Stderr != nil {
		cmd.Stderr = io.MultiWriter(&stderr, r.Stderr)
	}
	if err := cmd.Run(); err != nil {
		return resticError(args[0], stderr.String(), err)
	}
	return nil
}

// output runs restic and returns what it prints.
func (r Restic) output(ctx context.Context, args ...string) ([]byte, error) {
	cmd := r.command(ctx, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, resticError(args[0], stderr.String(), err)
	}
	return stdout.Bytes(), nil
}

func resticError(sub, stderr string, err error) error {
	if errors.Is(err, exec.ErrNotFound) {
		return fmt.Errorf("restic is not installed (brew install restic): %w", err)
	}
	if msg := lastLine(stderr); msg != "" {
		// With --json, restic writes its last error as a JSON line.
		var exit struct {
			Message string `json:"message"`
		}
		if json.Unmarshal([]byte(msg), &exit) == nil && exit.Message != "" {
			msg = strings.Join(strings.Fields(exit.Message), " ")
		}
		return fmt.Errorf("restic %s: %s: %w", sub, msg, err)
	}
	return fmt.Errorf("restic %s: %w", sub, err)
}

// exitUnread is restic backup's exit code when it made the snapshot but
// could not read some of the files.
const exitUnread = 3

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

// Init makes the repository.
func (r Restic) Init(ctx context.Context) error {
	return r.run(ctx, "init")
}

// Snapshot is a snapshot as restic lists it.
type Snapshot struct {
	ID       string   `json:"id"`
	ShortID  string   `json:"short_id"`
	Time     string   `json:"time"`
	Hostname string   `json:"hostname"`
	Paths    []string `json:"paths"`
}

// Snapshots lists bay's snapshots, oldest first.
func (r Restic) Snapshots(ctx context.Context) ([]Snapshot, error) {
	out, err := r.output(ctx, "snapshots", "--tag", Tag, "--json")
	if err != nil {
		return nil, err
	}
	var snaps []Snapshot
	if err := json.Unmarshal(out, &snaps); err != nil {
		return nil, fmt.Errorf("reading restic's list of snapshots: %w", err)
	}
	return snaps, nil
}

// Backup copies paths into a new snapshot, leaving out what excludes
// match, and returns the snapshot's ID. A parent, when given, is the
// snapshot that restic compares files with, so that it reads only the
// files that changed since. unread names the files that restic could not
// read; the snapshot is made without them.
func (r Restic) Backup(ctx context.Context, paths, excludes []string, parent string) (id string, unread []string, err error) {
	args := []string{"backup", "--tag", Tag, "--json", "--quiet"}
	for _, e := range excludes {
		args = append(args, "--exclude", e)
	}
	if parent != "" {
		args = append(args, "--parent", parent)
	}
	args = append(args, "--")
	args = append(args, paths...)
	cmd := r.command(ctx, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	runErr := cmd.Run()
	var exitErr *exec.ExitError
	if runErr != nil && !(errors.As(runErr, &exitErr) && exitErr.ExitCode() == exitUnread) {
		return "", nil, resticError("backup", stderr.String(), runErr)
	}
	for _, line := range bytes.Split(stderr.Bytes(), []byte("\n")) {
		var msg struct {
			MessageType string `json:"message_type"`
			Error       struct {
				Message string `json:"message"`
			} `json:"error"`
			Item string `json:"item"`
		}
		if json.Unmarshal(line, &msg) == nil && msg.MessageType == "error" {
			unread = append(unread, "not copied: "+msg.Error.Message)
		}
	}
	if runErr != nil && len(unread) == 0 {
		unread = append(unread, "restic could not read some files")
	}
	// The last line is the summary, which names the snapshot.
	var summary struct {
		MessageType string `json:"message_type"`
		SnapshotID  string `json:"snapshot_id"`
	}
	for _, line := range bytes.Split(bytes.TrimSpace(stdout.Bytes()), []byte("\n")) {
		if json.Unmarshal(line, &summary) == nil && summary.MessageType == "summary" {
			return summary.SnapshotID, unread, nil
		}
	}
	return "", unread, errors.New("restic backup printed no summary naming the snapshot")
}

// Forget drops the snapshots that the keep policy does not keep, and
// removes the data no snapshot uses. Bay's snapshots are grouped by tag,
// not by host and paths, since the paths change as bays open and close.
func (r Restic) Forget(ctx context.Context) error {
	return r.run(ctx, "forget", "--tag", Tag, "--group-by", "tags",
		"--keep-hourly", "48", "--keep-daily", "30", "--keep-weekly", "12",
		"--prune", "--quiet")
}

// Dump returns one file of a snapshot.
func (r Restic) Dump(ctx context.Context, snapshot, path string) ([]byte, error) {
	return r.output(ctx, "dump", snapshot, path)
}

// Restore writes a snapshot's files under the folder target, each at its
// path there: a file copied from /a/b is written to target/a/b.
func (r Restic) Restore(ctx context.Context, snapshot, target string) error {
	return r.run(ctx, "restore", snapshot, "--target", target)
}
