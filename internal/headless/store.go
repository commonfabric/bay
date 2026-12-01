// Package headless stores and runs agent rounds outside tmux.
package headless

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/commonfabric/bay/internal/config"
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
	ProcessGroups map[int]time.Time `json:"process_groups"`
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
	Agents  []Record     `json:"agents"`
	Closing []closingBay `json:"closing_bays"`
	extra   fields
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
}

func NewStore(manifestPath string) Store {
	return Store{
		manifestPath: manifestPath,
		path:         filepath.Join(filepath.Dir(manifestPath), "headless.json"),
		processes:    occupant.RealSystem{}.Processes,
		syncFile:     (*os.File).Sync,
	}
}

func (s Store) load() (*records, error) {
	data, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		// A dangling symlink is a read error.
		if _, statErr := os.Lstat(s.path); errors.Is(statErr, os.ErrNotExist) {
			return &records{}, nil
		}
	}
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", s.path, err)
	}
	var store records
	if err := json.Unmarshal(data, &store); err != nil {
		return nil, fmt.Errorf("reading %s: %w", s.path, err)
	}
	for _, r := range store.Agents {
		if r.Number <= 0 || len(r.Rounds) == 0 {
			return nil, fmt.Errorf("reading %s: invalid headless agent record for %q", s.path, r.Name)
		}
	}
	return &store, nil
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
	return manifest.WithLock(s.path, func() error {
		store, err := s.load()
		if err != nil {
			return err
		}
		return fn(store)
	})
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
	return config.ExpandPath(r.Worktree) == worktree && r.BayID == bay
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
	return rs.openNames(config.ExpandPath(worktree), bay), nil
}

// Surface writers recheck CheckName under the manifest lock before saving.
// Operations that acquire both locks take the manifest lock first.
func (s Store) CheckName(worktree, bay, name string) error {
	rs, err := s.load()
	if err != nil {
		return err
	}
	return rs.checkName(config.ExpandPath(worktree), bay, name)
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

func (s Store) refresh(agents []Record) error {
	var table processTable
	for i := range agents {
		for j := range agents[i].Rounds {
			round := &agents[i].Rounds[j]
			round.Live = false
			if !round.inProgress() && (round.State != Failed && round.State != BrokenOff) {
				continue
			}
			if !round.inProgress() && round.ProgramPID == 0 && len(round.Descendants) == 0 && len(round.ProcessGroups) == 0 {
				continue
			}
			if table == nil {
				var err error
				table, err = s.snapshot()
				if err != nil {
					return err
				}
			}
			round.checkProcesses(table)
		}
	}
	return nil
}

func (r *Round) checkProcesses(table processTable) {
	if r.inProgress() {
		if table.matches(r.RunnerPID, r.RunnerStart) {
			return
		}
		r.State = BrokenOff
	}
	r.Live = table.matches(r.ProgramPID, r.ProgramStart)
	for pid, start := range r.Descendants {
		if table.matches(pid, start) {
			r.Live = true
			break
		}
	}
	if !r.Live && len(r.ProcessGroups) > 0 {
		for _, p := range table {
			start, ok := r.ProcessGroups[p.PGID]
			leader, hasLeader := table[p.PGID]
			if ok && !p.Zombie && !p.Start.Before(start) &&
				(!hasLeader || (leader.PGID == p.PGID && leader.Start.Equal(start))) {
				r.Live = true
				break
			}
		}
	}
}

// Hold the store lock while checking the runner. The runner writes the
// terminal state under this lock before it exits.
func (s Store) List(worktree, bay string) ([]Record, error) {
	worktree = config.ExpandPath(worktree)
	agents := []Record{}
	err := s.locked(func(rs *records) error {
		for _, r := range rs.Agents {
			if sameBay(r, worktree, bay) {
				agents = append(agents, r)
			}
		}
		return s.refresh(agents)
	})
	return agents, err
}

func (s Store) readRecord(find func(*records) (*Record, error)) (*Record, error) {
	var r *Record
	err := s.locked(func(rs *records) error {
		var err error
		r, err = find(rs)
		if err != nil {
			return err
		}
		return s.refresh([]Record{*r})
	})
	return r, err
}

func (s Store) Show(worktree, bay, name string) (*Record, error) {
	return s.readRecord(func(rs *records) (*Record, error) { return rs.find(config.ExpandPath(worktree), bay, name) })
}

func (s Store) End(worktree, bay, name string) error {
	return s.update(func(rs *records) error {
		r, err := rs.find(config.ExpandPath(worktree), bay, name)
		if err != nil {
			return err
		}
		if err := s.refresh([]Record{*r}); err != nil {
			return err
		}
		if r.Latest().Active() {
			return fmt.Errorf("agent %q has a round in progress; stop it first", name)
		}
		r.State = Ended
		return nil
	})
}

func (s Store) Reopen(dock, bay, name string) error {
	return s.withManifest(func(m *manifest.Manifest) error {
		target, err := checkSurface(m, dock, bay, name)
		if err != nil {
			return err
		}
		worktree := config.ExpandPath(target.Path)
		return s.update(func(rs *records) error {
			if err := s.checkClosing(rs, worktree, bay); err != nil {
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
