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
}

func (r Restic) command(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, r.Program, args...)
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
		return fmt.Errorf("restic %s: %s: %w", sub, msg, err)
	}
	return fmt.Errorf("restic %s: %w", sub, err)
}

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
// files that changed since.
func (r Restic) Backup(ctx context.Context, paths, excludes []string, parent string) (string, error) {
	args := []string{"backup", "--tag", Tag, "--json", "--quiet"}
	for _, e := range excludes {
		args = append(args, "--exclude", e)
	}
	if parent != "" {
		args = append(args, "--parent", parent)
	}
	args = append(args, "--")
	args = append(args, paths...)
	out, err := r.output(ctx, args...)
	if err != nil {
		return "", err
	}
	// The last line is the summary, which names the snapshot.
	var summary struct {
		MessageType string `json:"message_type"`
		SnapshotID  string `json:"snapshot_id"`
	}
	for _, line := range bytes.Split(bytes.TrimSpace(out), []byte("\n")) {
		if json.Unmarshal(line, &summary) == nil && summary.MessageType == "summary" {
			return summary.SnapshotID, nil
		}
	}
	return "", nil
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

// Restore writes a snapshot's files back at the paths they were copied
// from.
func (r Restic) Restore(ctx context.Context, snapshot string) error {
	return r.run(ctx, "restore", snapshot, "--target", "/")
}
