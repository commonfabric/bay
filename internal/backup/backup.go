// Package backup copies bay's state to an encrypted restic repository,
// and puts it back on another machine. See
// docs/design/recover-on-another-host.md.
//
// A copy holds bay's config and data folders, docket's state folder, the
// agent conversations of open bays, and, for each open bay, the work in
// its checkout that no remote holds: its commits on no remote and the
// changes to its files.
package backup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/commonfabric/bay/internal/config"
	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/running"
	"github.com/commonfabric/bay/internal/transcript"
)

// WorkDir is the folder, in bay's data folder, where a copy's files are
// written before restic reads them: the record of each bay's work, and
// copies of the state folders taken under their locks. It is removed once
// the copy is made.
const WorkDir = "backup-work"

// StateDir is the folder, in WorkDir, of the copies of the state folders.
const StateDir = "state"

// IndexFile is the record, in WorkDir, of the docks and bays a copy holds.
const IndexFile = "index.json"

// Index is the record of what a copy holds.
type Index struct {
	Version int    `json:"version"`
	Made    string `json:"made"`
	Host    string `json:"host"`
	// Home is the home folder of the machine the copy was made on. Paths
	// in bay's record and in the agents' conversations are under it, so a
	// copy is restored only where the home folder is the same.
	Home string `json:"home"`
	// State are the folders copied into WorkDir under their locks.
	State []StateCopy `json:"state"`
	// Paths are the files and folders copied where they are: the agents'
	// conversations and the further paths the config names.
	Paths []string    `json:"paths"`
	Docks []DockIndex `json:"docks"`
	Work  []Work      `json:"work"`
}

// StateCopy is a folder of state that a copy holds, copied into
// WorkDir/StateDir/Name under the lock that its owner takes.
type StateCopy struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

// DockIndex records where a dock's checkout is, and where it was cloned
// from.
type DockIndex struct {
	Name   string `json:"name"`
	Path   string `json:"path"`
	Origin string `json:"origin,omitempty"`
}

// Source says what a copy holds.
type Source struct {
	Manifest *manifest.Manifest
	// ManifestFile is bay's record, whose lock is held while bay's data
	// folder is copied.
	ManifestFile string
	ConfigDir    string
	DataDir      string
	// DocketDir is docket's state folder; empty when there is none.
	DocketDir string
	// Paths are further files and folders to copy.
	Paths []string
	// Home is the home folder; Claude logins and conversations are
	// found under it.
	Home string
}

// Result reports what a copy held.
type Result struct {
	Snapshot string
	Work     []Work
	Paths    []string
	// Warnings name what could not be copied. The copy is made without
	// it.
	Warnings []string
}

// ErrBusy reports that another copy is being made.
var ErrBusy = errors.New("another backup is running")

// Run makes a copy in the repository that r names.
func Run(ctx context.Context, r Restic, src Source) (Result, error) {
	unlock, err := lock(src.DataDir)
	if err != nil {
		return Result{}, err
	}
	defer unlock()
	defer os.RemoveAll(filepath.Join(src.DataDir, WorkDir))

	res, err := Stage(ctx, src)
	if err != nil {
		return res, err
	}
	if afterStage != nil {
		afterStage()
	}
	parent := ""
	if snaps, err := r.Snapshots(ctx); err != nil {
		return res, err
	} else if len(snaps) > 0 {
		parent = snaps[len(snaps)-1].ID
	}
	var unread []string
	res.Snapshot, unread, err = r.Backup(ctx, res.Paths, Excludes(), parent)
	res.Warnings = append(res.Warnings, unread...)
	return res, err
}

// afterStage, when not nil, is called between Stage and restic. Tests
// use it to change files in that window.
var afterStage func()

// DryRun records each open bay's work, as Run does, and returns what a
// copy would hold, without copying it.
func DryRun(ctx context.Context, src Source) (Result, error) {
	unlock, err := lock(src.DataDir)
	if err != nil {
		return Result{}, err
	}
	defer unlock()
	defer os.RemoveAll(filepath.Join(src.DataDir, WorkDir))
	return Stage(ctx, src)
}

// stateLockWait bounds the wait for docket's or bay's lock.
const stateLockWait = 30 * time.Second

// Stage writes into the data folder's WorkDir the record of each open
// bay's work and copies of the state folders, and returns the paths a
// copy reads. The caller holds the lock that Run and DryRun take.
func Stage(ctx context.Context, src Source) (Result, error) {
	var res Result
	dir := filepath.Join(src.DataDir, WorkDir)
	if err := os.RemoveAll(dir); err != nil {
		return res, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return res, err
	}
	host, _ := os.Hostname()
	idx := Index{Version: 2, Made: time.Now().UTC().Format(time.RFC3339), Host: host, Home: src.Home}

	stateDir := filepath.Join(dir, StateDir)
	manifestLock := ""
	if src.ManifestFile != "" {
		manifestLock = manifest.WholeLockPath(src.ManifestFile)
	}
	copies := []struct {
		name, path, lock string
		skip             func(rel string) bool
	}{
		{"config", src.ConfigDir, "", nil},
		{"bay", src.DataDir, manifestLock, skipData},
		{"docket", src.DocketDir, filepath.Join(src.DocketDir, ".lock"), func(rel string) bool { return filepath.Base(rel) == ".lock" }},
	}
	warn := func(w string) { res.Warnings = append(res.Warnings, w) }
	// Bay's record can have files in docket's folder, which only bay writes,
	// so bay's lock is held until docket's folder is copied too. Docket's
	// lock is held for docket's folder alone, since a docket command waits
	// for it only a few seconds.
	if err := func() error {
		for _, c := range copies {
			if c.path == "" || !exists(c.path) {
				continue
			}
			if c.lock != "" {
				unlock, err := flockWait(c.lock, stateLockWait)
				if err != nil {
					return fmt.Errorf("copying %s: %w", c.path, err)
				}
				defer unlock()
			}
			if err := copyTree(c.path, filepath.Join(stateDir, c.name), c.skip, warn); err != nil {
				return fmt.Errorf("copying %s: %w", c.path, err)
			}
			idx.State = append(idx.State, StateCopy{Name: c.name, Path: c.path})
		}
		return nil
	}(); err != nil {
		return res, err
	}

	list, err := running.Newest(src.DataDir)
	if err != nil {
		warn(fmt.Sprintf("reading the list of what runs in each pane: %v", err))
	}
	var conversations []string
	if src.Manifest != nil {
		for _, dock := range src.Manifest.Docks {
			di := DockIndex{Name: dock.Name, Path: config.ExpandPath(dock.Path)}
			if di.Path != "" {
				di.Origin, _ = gitOut(ctx, quietConfig, di.Path, "remote", "get-url", "origin")
			}
			idx.Docks = append(idx.Docks, di)
			base, baseErr := "", error(nil)
			baseKnown := false
			for _, bay := range dock.Bays {
				if !copiesWork(bay) {
					continue
				}
				if !baseKnown {
					base, baseErr = remoteBase(ctx, bay.Path)
					baseKnown = true
				}
				if baseErr != nil {
					res.Warnings = append(res.Warnings, fmt.Sprintf("bay %s in dock %s: its work is not copied: %v", bay.ID, dock.Name, baseErr))
					continue
				}
				pack := filepath.Join(dir, dock.Name+"-"+bay.ID+".pack")
				w, err := snapshotWork(ctx, bay.Path, base, pack)
				if err != nil {
					res.Warnings = append(res.Warnings, fmt.Sprintf("bay %s in dock %s: %v", bay.ID, dock.Name, err))
					_ = os.Remove(pack)
					continue
				}
				w.Dock, w.Bay, w.Kind = dock.Name, bay.ID, string(bay.Type)
				idx.Work = append(idx.Work, w)
				conversations = append(conversations, Conversations(src.Home, dock.Name, bay, list)...)
			}
		}
	}
	res.Work = idx.Work
	if list != nil {
		conversations = append(conversations, list.ConversationFiles(exists)...)
	}

	for _, p := range src.Paths {
		if !exists(p) {
			res.Warnings = append(res.Warnings, fmt.Sprintf("%s, named under [backup] paths, does not exist", p))
		}
	}
	idx.Paths = existing(append(append([]string{}, src.Paths...), conversations...))

	data, err := json.MarshalIndent(idx, "", "  ")
	if err != nil {
		return res, err
	}
	if err := os.WriteFile(filepath.Join(dir, IndexFile), append(data, '\n'), 0o600); err != nil {
		return res, err
	}
	res.Paths = existing(append([]string{dir}, idx.Paths...))
	return res, nil
}

// skipData reports whether a file of bay's data folder, by its path
// within the folder, is left out of a copy: the copy's own folders, and
// the files of the running monitor and of locks and logs, which mean
// nothing on another machine.
func skipData(rel string) bool {
	first := strings.Split(rel, string(filepath.Separator))[0]
	switch first {
	case WorkDir, RestoreDir, "logs", "locks", "monitor.pid", "monitor.log", "monitor-status.json", StatusFile, "backup.lock":
		return true
	}
	if strings.HasPrefix(first, manifest.RecordDir+".before-restore-") || strings.HasPrefix(first, manifest.RecordDir+".tmp-") {
		return true
	}
	return strings.HasSuffix(rel, ".lock")
}

// copiesWork reports whether a copy records a bay's work: a bay with a
// checkout of its own that is open and still there.
func copiesWork(bay manifest.Bay) bool {
	if bay.Type != manifest.BayTypeWorktree && bay.Type != manifest.BayTypeHome {
		return false
	}
	if bay.Path == "" || bay.ClosingSince != 0 || bay.RemovingSince != 0 {
		return false
	}
	_, err := os.Stat(bay.Path)
	return err == nil
}

// Conversations returns the files and folders that hold the agent
// conversations of a bay of the dock: for Claude, the folder of the bay's
// conversations in each login under home and in each login that the list
// names for the bay's panes; for any agent, the conversation file that the
// list names; for a Codex whose file the list does not name, the newest
// conversation in the bay's folder. list can be nil.
func Conversations(home, dock string, bay manifest.Bay, list *running.List) []string {
	var out []string
	codex := false
	if list != nil {
		for _, p := range list.Panes {
			a := p.Agent
			if a == nil || p.Dock != dock || p.Bay != bay.ID {
				continue
			}
			out = append(out, a.File)
			switch {
			case a.Program == running.Claude && a.Login != "":
				out = append(out, filepath.Join(a.Login, "projects", transcript.ClaudeDir(bay.Path)))
			case a.Program == running.Codex && a.File == "":
				codex = true
			}
		}
	}
	for _, root := range transcript.ClaudeLoginRootsIn(home) {
		out = append(out, filepath.Join(root, transcript.ClaudeDir(bay.Path)))
	}
	if codex {
		if p := transcript.NewestCodexSession(filepath.Join(home, ".codex", "sessions"), bay.Path); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// Excludes are what restic leaves out of the paths a copy reads: lock
// files, which mean nothing on another machine.
func Excludes() []string {
	return []string{"*.lock"}
}

// existing returns the paths that exist, each once, in order.
func existing(paths []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, p := range paths {
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		if _, err := os.Stat(p); err == nil {
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out
}
