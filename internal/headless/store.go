// Package headless stores and runs agent rounds outside tmux.
package headless

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/occupant"
)

const (
	Open  = "open"
	Ended = "ended"

	Waiting   = "waiting"
	Running   = "running"
	Done      = "done"
	Failed    = "failed"
	Stopped   = "stopped"
	BrokenOff = "broken-off"
)

type Record struct {
	Number         int     `json:"number"`
	Name           string  `json:"name"`
	Program        string  `json:"program"`
	Account        string  `json:"account"`
	Dock           string  `json:"dock"`
	BayID          string  `json:"bay_id"`
	OwnerID        string  `json:"owner_conversation_id"`
	Worktree       string  `json:"worktree"`
	Role           string  `json:"role"`
	Model          string  `json:"model"`
	ConversationID string  `json:"conversation_id"`
	State          string  `json:"state"`
	Rounds         []Round `json:"rounds"`
	extra          fields
}

type Round struct {
	State         string            `json:"state"`
	Start         time.Time         `json:"start"`
	End           time.Time         `json:"end"`
	RunnerPID     int               `json:"runner_pid"`
	RunnerStart   time.Time         `json:"runner_start"`
	Brief         string            `json:"brief_path"`
	Output        string            `json:"output_path"`
	Error         string            `json:"error_path"`
	Result        string            `json:"result_path"`
	StopRequested bool              `json:"stop_requested"`
	ProgramPID    int               `json:"program_pid"`
	ProgramStart  time.Time         `json:"program_start"`
	Descendants   map[int]time.Time `json:"descendants"`
	EndedPIDs     []int             `json:"ended_pids"`
	Failure       string            `json:"failure"`
	Live          bool              `json:"processes_alive"`
	extra         fields
}

func (r Round) inProgress() bool { return r.State == Waiting || r.State == Running }

func (r Round) Active() bool { return r.inProgress() || r.Live }

func (r *Record) Latest() *Round { return &r.Rounds[len(r.Rounds)-1] }

var ErrAgentNotFound = errors.New("headless agent not found")

type records struct {
	Agents []Record `json:"agents"`
	extra  fields
}

type fields map[string]json.RawMessage

// Keep fields written by newer versions at each level of the store.
func decode(data []byte, dst any, extra *fields) error {
	if err := json.Unmarshal(data, extra); err != nil {
		return err
	}
	if *extra == nil {
		return fmt.Errorf("expected a JSON object")
	}
	return json.Unmarshal(data, dst)
}

func encode(src any, extra fields) ([]byte, error) {
	data, err := json.Marshal(src)
	if err != nil || len(extra) == 0 {
		return data, err
	}
	all := make(fields, len(extra))
	for name, value := range extra {
		all[name] = value
	}
	if err := json.Unmarshal(data, &all); err != nil {
		return nil, err
	}
	return json.Marshal(all)
}

type recordsJSON records
type recordJSON Record
type roundJSON Round

func (r *records) UnmarshalJSON(b []byte) error { return decode(b, (*recordsJSON)(r), &r.extra) }
func (r *Record) UnmarshalJSON(b []byte) error  { return decode(b, (*recordJSON)(r), &r.extra) }
func (r *Round) UnmarshalJSON(b []byte) error   { return decode(b, (*roundJSON)(r), &r.extra) }
func (r records) MarshalJSON() ([]byte, error)  { return encode(recordsJSON(r), r.extra) }
func (r Record) MarshalJSON() ([]byte, error)   { return encode(recordJSON(r), r.extra) }
func (r Round) MarshalJSON() ([]byte, error)    { return encode(roundJSON(r), r.extra) }

type Store struct {
	manifestPath string
	path         string
	processes    func() ([]occupant.Process, error)
	syncFile     func(*os.File) error
	readRetry    time.Duration
}

func NewStore(manifestPath string) Store {
	return Store{
		manifestPath: manifestPath,
		path:         filepath.Join(filepath.Dir(manifestPath), "headless.json"),
		processes:    occupant.RealSystem{}.Processes,
		syncFile:     (*os.File).Sync,
		readRetry:    5 * time.Second,
	}
}

func (s Store) load() (*records, error) {
	rs, _, err := s.readWithRetry()
	return rs, err
}

func (s Store) readWithRetry() (*records, os.FileInfo, error) {
	deadline := time.Now().Add(s.readRetry)
	for {
		rs, version, err := s.read()
		if err == nil || !time.Now().Before(deadline) {
			return rs, version, err
		}
		time.Sleep(checkInterval)
	}
}

func (s Store) read() (*records, os.FileInfo, error) {
	f, err := os.OpenFile(s.path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		if _, err := os.Lstat(s.path); errors.Is(err, os.ErrNotExist) {
			return &records{}, nil, nil
		}
	}
	if err != nil {
		return nil, nil, fmt.Errorf("reading %s: %w", s.path, err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, nil, fmt.Errorf("reading %s: %w", s.path, err)
	}
	if !info.Mode().IsRegular() {
		return nil, nil, fmt.Errorf("reading %s: expected a regular file", s.path)
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return nil, nil, fmt.Errorf("reading %s: %w", s.path, err)
	}
	var store records
	if err := json.Unmarshal(data, &store); err != nil {
		return nil, nil, fmt.Errorf("reading %s: %w", s.path, err)
	}
	for _, r := range store.Agents {
		if r.Number <= 0 || len(r.Rounds) == 0 {
			return nil, nil, fmt.Errorf("reading %s: invalid headless agent record for %q", s.path, r.Name)
		}
	}
	return &store, info, nil
}

func (s Store) save(store *records) (err error) {
	defer func() {
		if err != nil {
			err = fmt.Errorf("writing %s: %w", s.path, err)
		}
	}()

	data, err := json.MarshalIndent(store, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(s.path), ".headless-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	dir, err := os.Open(filepath.Dir(s.path))
	if err != nil {
		return err
	}
	defer dir.Close()
	_, writeErr := f.Write(data)
	if err := errors.Join(writeErr, s.syncFile(f)); err != nil {
		return err
	}
	if err := s.syncFile(dir); err != nil {
		return err
	}
	if err := os.Rename(f.Name(), s.path); err != nil {
		return err
	}
	return errors.Join(s.syncFile(f), s.syncFile(dir))
}

func (s Store) locked(fn func(*records) error) error {
	return s.withStore(false, func(rs *records, _ processTable) error { return fn(rs) })
}

// inspect reads the process table outside both store locks. A replacement
// between the read and the lock requires a new process snapshot.
func (s Store) inspect(fn func(*records, processTable) error) error {
	return s.withStore(true, fn)
}

func (s Store) withStore(probe bool, fn func(*records, processTable) error) error {
	for {
		rs, version, err := s.readWithRetry()
		if err != nil {
			return err
		}
		var table processTable
		if probe && rs.needsSnapshot() {
			table, err = s.snapshot()
			if err != nil {
				return err
			}
		}
		current := false
		err = manifest.WithLock(s.path, func() error {
			live, err := os.Stat(s.path)
			switch {
			case errors.Is(err, os.ErrNotExist):
				current = version == nil
			case err != nil:
				return err
			case version != nil:
				current = os.SameFile(version, live) && version.Size() == live.Size() && version.ModTime().Equal(live.ModTime())
			}
			if current {
				return fn(rs, table)
			}
			return nil
		})
		if current || err != nil {
			return err
		}
	}
}

func (s Store) update(fn func(*records) error) error {
	return s.locked(func(rs *records) error {
		if err := fn(rs); err != nil {
			return err
		}
		return s.save(rs)
	})
}

func sameBay(r Record, worktree, bay string) bool {
	return WorktreePath(r.Worktree) == worktree && r.BayID == bay
}

func (rs *records) find(worktree, bay, name string) (*Record, error) {
	var newest *Record
	for i := range rs.Agents {
		r := &rs.Agents[i]
		if !sameBay(*r, worktree, bay) || r.Name != name {
			continue
		}
		if r.State == Open {
			return r, nil
		}
		if newest == nil || r.Number > newest.Number {
			newest = r
		}
	}
	if newest == nil {
		return nil, fmt.Errorf("%w: %q in bay %q", ErrAgentNotFound, name, bay)
	}
	return newest, nil
}

func (rs *records) checkName(worktree, bay, name string) error {
	for _, r := range rs.Agents {
		if sameBay(r, worktree, bay) && r.Name == name && r.State == Open {
			return fmt.Errorf("name %q is in use by an open headless agent in bay %q", name, bay)
		}
	}
	return nil
}

func (rs *records) openNames(worktree, bay string) map[string]bool {
	names := make(map[string]bool)
	for _, r := range rs.Agents {
		if sameBay(r, worktree, bay) && r.State == Open {
			names[r.Name] = true
		}
	}
	return names
}

// OpenNames returns the names reserved by open agents in a bay.
// Surface writers hold the manifest lock while deciding on a name.
func (s Store) OpenNames(worktree, bay string) (map[string]bool, error) {
	rs, err := s.load()
	if err != nil {
		return nil, err
	}
	return rs.openNames(WorktreePath(worktree), bay), nil
}

// BestEffortOpenNames lets a replacement shell keep its dock alive
// during a store read failure.
func (s Store) BestEffortOpenNames(worktree, bay string) (map[string]bool, error) {
	rs, _, err := s.read()
	if err != nil {
		return nil, nil
	}
	return rs.openNames(WorktreePath(worktree), bay), nil
}

// Surface writers recheck CheckName under the manifest lock before saving.
// Operations that acquire both locks take the manifest lock first.
func (s Store) CheckName(worktree, bay, name string) error {
	rs, err := s.load()
	if err != nil {
		return err
	}
	return rs.checkName(WorktreePath(worktree), bay, name)
}

func checkSurface(m *manifest.Manifest, dockName, bayID, name string) (*manifest.Bay, error) {
	bay, _, err := m.ResolveBay(dockName + ":" + bayID)
	if err != nil {
		return nil, err
	}
	if name != "" && bay.FindSurface(name) != nil {
		return nil, fmt.Errorf("name %q is in use by a surface in bay %q", name, bayID)
	}
	return bay, nil
}

func (s Store) withManifest(fn func(*manifest.Manifest) error) error {
	return manifest.WithLock(s.manifestPath, func() error {
		m, err := manifest.Load(s.manifestPath)
		if err != nil {
			return err
		}
		return fn(m)
	})
}

func (r Round) needsSnapshot() bool {
	return r.inProgress() || r.ProgramPID > 0 || len(r.Descendants) > 0
}

func (rs *records) needsSnapshot() bool {
	for _, r := range rs.Agents {
		for _, round := range r.Rounds {
			if round.needsSnapshot() {
				return true
			}
		}
	}
	return false
}

func (r *Round) checkProcesses(table processTable) {
	r.Live = false
	if !r.needsSnapshot() {
		return
	}
	oldBoot := table.earlierBoot(r.Start)
	if r.inProgress() {
		if !oldBoot && table.matches(r.RunnerPID, r.RunnerStart) {
			return
		}
		r.State = BrokenOff
	}
	if oldBoot {
		return
	}
	r.Live = table.matches(r.ProgramPID, r.ProgramStart)
	for pid, start := range r.Descendants {
		if table.matches(pid, start) {
			r.Live = true
			break
		}
	}
	if r.Live && (r.State == Done || r.State == Stopped) {
		r.State, r.Failure = Failed, "the round still has recorded live processes"
	}
}

func (r *Record) refresh(table processTable) {
	for i := range r.Rounds {
		r.Rounds[i].checkProcesses(table)
	}
}

func (s Store) List(worktree, bay string) ([]Record, error) {
	worktree = WorktreePath(worktree)
	agents := []Record{}
	err := s.inspect(func(rs *records, table processTable) error {
		for _, r := range rs.Agents {
			if sameBay(r, worktree, bay) {
				r.refresh(table)
				agents = append(agents, r)
			}
		}
		return nil
	})
	return agents, err
}

// SavedBay resolves an explicit selector for results from a closed bay.
// A display dock name is only a hint when no live or archived bay exists.
func (s Store) SavedBay(dock, bay, path string) (string, string, error) {
	rs, err := s.load()
	if err != nil {
		return "", "", err
	}
	path = WorktreePath(path)
	var worktree, id string
	for _, r := range rs.Agents {
		actual := WorktreePath(r.Worktree)
		if (bay != "" && r.BayID != bay) || (path != "" && actual != path) ||
			(path == "" && r.Dock != dock) {
			continue
		}
		if id != "" && (worktree != actual || id != r.BayID) {
			return "", "", fmt.Errorf("saved bay is ambiguous; specify --worktree and --bay")
		}
		worktree, id = actual, r.BayID
	}
	if id == "" {
		return "", "", ErrAgentNotFound
	}
	return worktree, id, nil
}

func (s Store) readRecord(find func(*records) (*Record, error)) (*Record, error) {
	var r *Record
	err := s.inspect(func(rs *records, table processTable) error {
		var err error
		r, err = find(rs)
		if err == nil {
			r.refresh(table)
		}
		return err
	})
	return r, err
}

func (s Store) Show(worktree, bay, name string) (*Record, error) {
	return s.readRecord(func(rs *records) (*Record, error) { return rs.find(WorktreePath(worktree), bay, name) })
}

func (s Store) End(worktree, bay, name string) error {
	return s.inspect(func(rs *records, table processTable) error {
		r, err := rs.find(WorktreePath(worktree), bay, name)
		if err != nil {
			return err
		}
		r.refresh(table)
		if r.Latest().Active() {
			return fmt.Errorf("agent %q has a round in progress; stop it first", name)
		}
		r.State = Ended
		return s.save(rs)
	})
}

func (s Store) Reopen(dock, bay, name string) error {
	return s.withManifest(func(m *manifest.Manifest) error {
		target, err := checkSurface(m, dock, bay, name)
		if err != nil {
			return err
		}
		worktree := WorktreePath(target.Path)
		return s.update(func(rs *records) error {
			if err := s.checkClosing(dock, worktree); err != nil {
				return err
			}
			r, err := rs.find(worktree, bay, name)
			if err != nil {
				return err
			}
			r.State = Open
			return nil
		})
	})
}
