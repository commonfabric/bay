// Package headless stores and runs review rounds outside tmux.
package headless

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/commonfabric/bay/internal/manifest"
)

const (
	Waiting   = "waiting"
	Running   = "running"
	Done      = "done"
	Failed    = "failed"
	Stopped   = "stopped"
	BrokenOff = "broken-off"

	checkInterval = 50 * time.Millisecond
	stopTimeout   = 15 * time.Second
)

type Record struct {
	Number         int        `json:"number"`
	Program        string     `json:"program"`
	Role           string     `json:"role"`
	Model          string     `json:"model,omitempty"`
	Dock           string     `json:"dock"`
	BayID          string     `json:"bay_id"`
	Worktree       string     `json:"worktree"`
	Folder         string     `json:"folder"`
	OwnerID        string     `json:"owner_session_id,omitempty"`
	ConversationID string     `json:"conversation_id,omitempty"`
	State          string     `json:"state"`
	Created        time.Time  `json:"created"`
	Started        *time.Time `json:"started,omitempty"`
	Ended          *time.Time `json:"ended,omitempty"`
	ExitCode       *int       `json:"exit_code,omitempty"`
	Error          string     `json:"error,omitempty"`
	BriefPath      string     `json:"brief_path"`
	EventsPath     string     `json:"events_path"`
	StderrPath     string     `json:"stderr_path"`
	ResultPath     string     `json:"result_path"`
}

func (r Record) ID() string   { return "r" + strconv.Itoa(r.Number) }
func (r Record) active() bool { return r.State == Waiting || r.State == Running }

type Store struct {
	root string
}

func NewStore(manifestPath string) Store {
	return Store{root: filepath.Join(filepath.Dir(manifestPath), "headless")}
}

func reviewNumber(id string) (int, bool) {
	n, err := strconv.Atoi(strings.TrimPrefix(id, "r"))
	return n, err == nil && n > 0 && id == "r"+strconv.Itoa(n)
}

func (s Store) reviewDir(id string) string {
	return filepath.Join(s.root, "reviews", id)
}

func (s Store) allocate() (int, string, error) {
	parent := filepath.Join(s.root, "reviews")
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return 0, "", err
	}
	entries, err := os.ReadDir(parent)
	if err != nil {
		return 0, "", err
	}
	highest := 0
	for _, entry := range entries {
		if n, ok := reviewNumber(entry.Name()); ok {
			highest = max(highest, n)
		}
	}
	for highest < math.MaxInt {
		highest++
		dir := s.reviewDir("r" + strconv.Itoa(highest))
		if err := os.Mkdir(dir, 0o700); !errors.Is(err, os.ErrExist) {
			return highest, dir, err
		}
	}
	return 0, "", fmt.Errorf("out of review numbers")
}

func recordPath(dir string) string { return filepath.Join(dir, "record.json") }
func runnerLock(dir string) string { return filepath.Join(dir, "runner.lock") }
func stopPath(dir string) string   { return filepath.Join(dir, "stop") }

// saveRecord is used only by the runner, while it holds runner.lock.
func saveRecord(dir string, r *Record) error {
	file, err := os.CreateTemp(dir, ".record-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	writeErr := json.NewEncoder(file).Encode(r)
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return err
	}
	return os.Rename(file.Name(), recordPath(dir))
}

func loadRecord(dir string) (Record, error) {
	var r Record
	data, err := os.ReadFile(recordPath(dir))
	if err != nil {
		return r, err
	}
	return r, json.Unmarshal(data, &r)
}

func runnerAlive(dir string) (bool, error) {
	file, err := os.Open(runnerLock(dir))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer file.Close()
	err = flock(file, syscall.LOCK_SH|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return true, nil
	}
	return false, err
}

func refresh(dir string, r Record) (Record, error) {
	if !r.active() {
		return r, nil
	}
	alive, err := runnerAlive(dir)
	if err != nil || alive {
		return r, err
	}
	// The runner may have published its last record since the first read.
	r, err = loadRecord(dir)
	if err == nil && r.active() {
		r.State = BrokenOff
	}
	return r, err
}

func (s Store) Show(id string) (Record, error) {
	if _, ok := reviewNumber(id); !ok {
		return Record{}, fmt.Errorf("invalid review number %q (expected r<N>)", id)
	}
	dir := s.reviewDir(id)
	r, err := loadRecord(dir)
	if errors.Is(err, os.ErrNotExist) {
		return r, fmt.Errorf("review %s not found", id)
	}
	if err != nil {
		return r, err
	}
	return refresh(dir, r)
}

// List returns reviews in number order. An empty bay ID includes all bays.
func (s Store) List(dock, bay, path string) ([]Record, error) {
	records := []Record{}
	entries, err := os.ReadDir(filepath.Join(s.root, "reviews"))
	if errors.Is(err, os.ErrNotExist) {
		return records, nil
	}
	if err != nil {
		return nil, err
	}
	var key string
	if bay != "" {
		key, err = folderKey(path)
		if errors.Is(err, os.ErrNotExist) {
			return records, nil
		}
		if err != nil {
			return nil, err
		}
	}
	_, globalBayID := manifest.BayNumber(bay)
	for _, entry := range entries {
		if _, ok := reviewNumber(entry.Name()); !ok || !entry.IsDir() {
			continue
		}
		dir := s.reviewDir(entry.Name())
		r, err := loadRecord(dir)
		if errors.Is(err, os.ErrNotExist) {
			continue // The runner has yet to publish a record.
		}
		if err != nil {
			return nil, err
		}
		if bay != "" && (r.BayID != bay || r.Folder != key || (!globalBayID && r.Dock != dock)) {
			continue
		}
		r, err = refresh(dir, r)
		if err != nil {
			return nil, err
		}
		records = append(records, r)
	}
	slices.SortFunc(records, func(a, b Record) int { return a.Number - b.Number })
	return records, nil
}

func (s Store) Wait(ctx context.Context, id string) (Record, error) {
	tick := time.NewTicker(checkInterval)
	defer tick.Stop()
	for {
		r, err := s.Show(id)
		if err != nil || !r.active() {
			return r, err
		}
		select {
		case <-ctx.Done():
			return r, ctx.Err()
		case <-tick.C:
		}
	}
}

func (s Store) Stop(ctx context.Context, id string) error {
	r, err := s.Show(id)
	if err != nil {
		return err
	}
	if !r.active() {
		return fmt.Errorf("review %s is not running", id)
	}
	file, err := os.OpenFile(stopPath(s.reviewDir(id)), os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, stopTimeout)
	defer cancel()
	r, err = s.Wait(ctx, id)
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("timed out waiting for review %s to stop", id)
	}
	if err == nil && r.State == BrokenOff {
		return fmt.Errorf("review %s broke off after the stop request", id)
	}
	return err
}
