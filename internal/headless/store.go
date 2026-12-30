// Package headless stores and runs Codex rounds outside tmux.
package headless

import (
	"context"
	"crypto/sha256"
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
)

const (
	Review    = "review"
	Implement = "implement"

	Waiting   = "waiting"
	Running   = "running"
	Done      = "done"
	Failed    = "failed"
	Stopped   = "stopped"
	BrokenOff = "broken-off"

	checkInterval = 50 * time.Millisecond
	stopTimeout   = 15 * time.Second
	startupGrace  = 15 * time.Second
)

type Record struct {
	Number         int        `json:"number"`
	Program        string     `json:"program"`
	Role           string     `json:"role"`
	Model          string     `json:"model,omitempty"`
	Effort         string     `json:"effort,omitempty"`
	Agent          string     `json:"agent,omitempty"`
	Name           string     `json:"name,omitempty"`
	Dock           string     `json:"dock"`
	BayID          string     `json:"bay_id"`
	Item           string     `json:"item,omitempty"` // the docket item the bay worked on
	Lead           string     `json:"lead,omitempty"` // the agent of the bay that directs the round
	Worktree       string     `json:"worktree"`
	Folder         string     `json:"folder"`
	OwnerID        string     `json:"owner_session_id,omitempty"`
	ConversationID string     `json:"conversation_id,omitempty"`
	Login          string     `json:"login,omitempty"` // the program's login folder, which holds the conversation
	Continues      string     `json:"continues,omitempty"`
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
	*Implementation
}

type Implementation struct {
	BaseCommit     string      `json:"base_commit"`
	BaseBranch     string      `json:"base_branch"`
	BaseDirty      bool        `json:"base_dirty"`
	Repository     string      `json:"repository"`
	Settings       [][2]string `json:"settings,omitempty"`
	Clone          string      `json:"clone"`
	ResultCommit   string      `json:"result_commit,omitempty"`
	HeadOnBranch   *bool       `json:"head_on_branch,omitempty"`
	DirtyAfter     *bool       `json:"dirty_after,omitempty"`
	ResultBranch   string      `json:"result_branch,omitempty"`
	HeadAfter      string      `json:"head_after,omitempty"`
	Stray          string      `json:"stray_commits,omitempty"`
	Submodules     []string    `json:"submodule_commits,omitempty"`
	BringBackError string      `json:"bring_back_error,omitempty"`
	InspectError   string      `json:"inspect_error,omitempty"`
	RemovalBegun   bool        `json:"clone_removal_begun,omitempty"`
	CloneRemoved   *time.Time  `json:"clone_removed,omitempty"`
}

func (r Record) ID() string   { return "r" + strconv.Itoa(r.Number) }
func (r Record) active() bool { return r.State == Waiting || r.State == Running }

func (r Record) RoundRole() string {
	if r.Role == "" {
		return Review
	}
	return r.Role
}

func (r Record) ImplementBranch() string { return "implement/" + r.ID() }

type Store struct {
	root string
}

func NewStore(manifestPath string) Store {
	return Store{root: filepath.Join(filepath.Dir(manifestPath), "headless")}
}

// IsRoundID reports whether id is a round number such as r12.
func IsRoundID(id string) bool {
	_, ok := reviewNumber(id)
	return ok
}

// Named returns the latest round of the bay with the given ID and
// folder that has the name.
func (s Store) Named(bay, path, name string) (Record, error) {
	records, err := s.List(bay, path)
	if err != nil {
		return Record{}, err
	}
	for _, r := range slices.Backward(records) {
		if r.Name == name {
			return r, nil
		}
	}
	return Record{}, fmt.Errorf("no headless agent named %s in bay %s", name, bay)
}

// lockNames holds the lock under which a named round is checked against
// the bay's running rounds and saved.
func (s Store) lockNames() (*os.File, error) {
	if err := os.MkdirAll(s.root, 0o700); err != nil {
		return nil, err
	}
	return openLock(filepath.Join(s.root, "names.lock"), os.O_CREATE|os.O_RDWR, syscall.LOCK_EX, folderLockTimeout)
}

// lockConversation holds the lock under which a conversation is given to a
// round or to a pane.
func (s Store) lockConversation(id string) (*os.File, error) {
	dir := filepath.Join(s.root, "conversations")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	name := fmt.Sprintf("%x.lock", sha256.Sum256([]byte(id)))
	lock, err := openLock(filepath.Join(dir, name), os.O_CREATE|os.O_RDWR, syscall.LOCK_EX, folderLockTimeout)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return nil, errors.New("the conversation is being opened in a pane or given to a round; try again")
	}
	return lock, err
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
		err := os.Mkdir(dir, 0o700)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err == nil {
			err = syncFolder(parent)
		}
		return highest, dir, err
	}
	return 0, "", fmt.Errorf("out of review numbers")
}

func recordPath(dir string) string  { return filepath.Join(dir, "record.json") }
func startupPath(dir string) string { return filepath.Join(dir, "startup.json") }
func runnerLock(dir string) string  { return filepath.Join(dir, "runner.lock") }
func stopPath(dir string) string    { return filepath.Join(dir, "stop") }

func reviewFiles(dir string, r *Record) {
	r.BriefPath = filepath.Join(dir, "brief")
	r.EventsPath = filepath.Join(dir, "events.jsonl")
	r.StderrPath = filepath.Join(dir, "stderr.log")
	r.ResultPath = filepath.Join(dir, "result.md")
	if r.Implementation != nil {
		r.Clone = filepath.Join(dir, "clone")
	}
}

// saveRecord is used only by the runner, while it holds runner.lock.
func saveRecord(dir string, r *Record) error {
	return writeReviewRecord(recordPath(dir), r)
}

func writeReviewRecord(path string, r *Record) error {
	dir := filepath.Dir(path)
	file, err := os.CreateTemp(dir, ".record-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	writeErr := json.NewEncoder(file).Encode(r)
	if writeErr == nil {
		writeErr = file.Sync()
	}
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return err
	}
	if err := os.Rename(file.Name(), path); err != nil {
		return err
	}
	return syncFolder(dir)
}

func syncFolder(dir string) error {
	folder, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer folder.Close()
	return folder.Sync()
}

func loadRecord(dir string) (Record, error) {
	return readReviewRecord(recordPath(dir))
}

func readReviewRecord(path string) (Record, error) {
	var r Record
	data, err := os.ReadFile(path)
	if err != nil {
		return r, err
	}
	return r, json.Unmarshal(data, &r)
}

func requestStop(dir string) error {
	file, err := os.OpenFile(stopPath(dir), os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	return file.Close()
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
	r, err = loadWithLater(dir)
	if err == nil && r.active() {
		r.State = BrokenOff
	}
	return r, err
}

// loadWithLater reads the runner's record, with what a later bring-back
// recorded in place of its implementation.
func loadWithLater(dir string) (Record, error) {
	r, err := loadRecord(dir)
	if err == nil && r.Implementation != nil {
		if later, err := readReviewRecord(laterPath(dir)); err == nil && later.Implementation != nil {
			r.Implementation = later.Implementation
		}
	}
	return r, err
}

func readReview(dir string, number int) (Record, error) {
	r, err := loadWithLater(dir)
	if err == nil {
		return refresh(dir, r)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return r, err
	}

	info, err := os.Stat(dir)
	if err != nil {
		return r, err
	}
	if !info.IsDir() {
		return r, os.ErrNotExist
	}
	r, err = readReviewRecord(startupPath(dir))
	if errors.Is(err, os.ErrNotExist) {
		r = Record{Number: number, Created: info.ModTime().UTC()}
		reviewFiles(dir, &r)
	} else if err != nil {
		return r, err
	}
	alive, err := runnerAlive(dir)
	if err != nil {
		return r, err
	}
	// The runner may have published its first record while we probed the lock.
	if published, err := loadRecord(dir); err == nil {
		return refresh(dir, published)
	} else if !errors.Is(err, os.ErrNotExist) {
		return r, err
	}
	r.State = Waiting
	if !alive && time.Since(r.Created) >= startupGrace {
		r.State, r.Error = BrokenOff, "the runner did not start"
	}
	return r, nil
}

func (s Store) Show(id string) (Record, error) {
	number, ok := reviewNumber(id)
	if !ok {
		return Record{}, fmt.Errorf("invalid review number %q (expected r<N>)", id)
	}
	dir, err := filepath.Abs(s.reviewDir(id))
	if err != nil {
		return Record{}, err
	}
	r, err := readReview(dir, number)
	if errors.Is(err, os.ErrNotExist) {
		return r, fmt.Errorf("round %s not found", id)
	}
	return r, err
}

// List returns reviews in number order. An empty bay ID includes all bays.
func (s Store) List(bay, path string) ([]Record, error) {
	records := []Record{}
	reviews, err := filepath.Abs(filepath.Join(s.root, "reviews"))
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(reviews)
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
	for _, entry := range entries {
		number, ok := reviewNumber(entry.Name())
		if !ok || !entry.IsDir() {
			continue
		}
		r, err := readReview(filepath.Join(reviews, entry.Name()), number)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if bay != "" && (r.BayID != bay || r.Folder != key) {
			continue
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
		if err != nil || r.State == BrokenOff {
			return r, err
		}
		if !r.active() {
			// The terminal record becomes visible before its directory sync.
			alive, err := runnerAlive(s.reviewDir(id))
			if err != nil || !alive {
				return r, err
			}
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
		return fmt.Errorf("%s %s is not running", r.RoundRole(), id)
	}
	dir := s.reviewDir(id)
	alive, err := runnerAlive(dir)
	if err != nil {
		return err
	}
	if !alive {
		// A review whose runner has yet to publish a record still
		// reads the stop request before it starts Codex.
		if _, err := os.Stat(recordPath(dir)); !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%s %s is not running", r.RoundRole(), id)
		}
	}
	if err := requestStop(dir); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, stopTimeout)
	defer cancel()
	r, err = s.Wait(ctx, id)
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("timed out waiting for %s %s to stop", r.RoundRole(), id)
	}
	if err == nil && r.State == BrokenOff {
		return fmt.Errorf("%s %s broke off after the stop request", r.RoundRole(), id)
	}
	return err
}
