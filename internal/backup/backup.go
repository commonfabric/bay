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
	"time"

	"github.com/commonfabric/bay/internal/config"
	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/transcript"
)

// WorkDir is the folder, in bay's data folder, where a copy's record of
// each bay's work is written before restic reads it.
const WorkDir = "backup-work"

// IndexFile is the record, in WorkDir, of the docks and bays a copy holds.
const IndexFile = "index.json"

// Index is the record of the docks and bays a copy holds.
type Index struct {
	Version int    `json:"version"`
	Made    string `json:"made"`
	Host    string `json:"host"`
	// Home is the home folder of the machine the copy was made on. Paths
	// in bay's record and in the agents' conversations are under it, so a
	// copy is restored only where the home folder is the same.
	Home  string      `json:"home"`
	Docks []DockIndex `json:"docks"`
	Work  []Work      `json:"work"`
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
	Manifest  *manifest.Manifest
	ConfigDir string
	DataDir   string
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

	res, err := Stage(ctx, src)
	if err != nil {
		return res, err
	}
	parent := ""
	if snaps, err := r.Snapshots(ctx); err != nil {
		return res, err
	} else if len(snaps) > 0 {
		parent = snaps[len(snaps)-1].ID
	}
	res.Snapshot, err = r.Backup(ctx, res.Paths, Excludes(src.DataDir), parent)
	return res, err
}

// DryRun writes the record of each open bay's work, as Run does, and
// returns what a copy would hold, without copying it.
func DryRun(ctx context.Context, src Source) (Result, error) {
	unlock, err := lock(src.DataDir)
	if err != nil {
		return Result{}, err
	}
	defer unlock()
	return Stage(ctx, src)
}

// Stage writes the record of each open bay's work into the data folder's
// WorkDir, and returns the paths a copy reads. The caller holds the lock
// that Run and DryRun take.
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
	idx := Index{Version: 1, Made: time.Now().UTC().Format(time.RFC3339), Host: host, Home: src.Home}

	var conversations []string
	if src.Manifest != nil {
		for _, dock := range src.Manifest.Docks {
			di := DockIndex{Name: dock.Name, Path: config.ExpandPath(dock.Path)}
			if di.Path != "" {
				di.Origin, _ = gitOut(ctx, nil, di.Path, "remote", "get-url", "origin")
			}
			idx.Docks = append(idx.Docks, di)
			for _, bay := range dock.Bays {
				if !copiesWork(bay) {
					continue
				}
				pack := filepath.Join(dir, dock.Name+"-"+bay.ID+".pack")
				w, err := snapshotWork(ctx, bay.Path, pack)
				if err != nil {
					res.Warnings = append(res.Warnings, fmt.Sprintf("bay %s in dock %s: %v", bay.ID, dock.Name, err))
					_ = os.Remove(pack)
					continue
				}
				w.Dock, w.Bay, w.Kind = dock.Name, bay.ID, string(bay.Type)
				idx.Work = append(idx.Work, w)
				conversations = append(conversations, Conversations(src.Home, bay)...)
			}
		}
	}
	res.Work = idx.Work

	data, err := json.MarshalIndent(idx, "", "  ")
	if err != nil {
		return res, err
	}
	if err := os.WriteFile(filepath.Join(dir, IndexFile), append(data, '\n'), 0o600); err != nil {
		return res, err
	}

	paths := []string{src.ConfigDir, src.DataDir, src.DocketDir}
	paths = append(paths, src.Paths...)
	paths = append(paths, conversations...)
	res.Paths = existing(paths)
	return res, nil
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
// conversations of a bay: for Claude, the folder of the bay's
// conversations in each login that bay records; for any agent, the
// conversation file that bay records; for Codex, the newest conversation
// in the bay's folder.
func Conversations(home string, bay manifest.Bay) []string {
	var out []string
	codex := false
	for _, s := range bay.Surfaces {
		if s.Session == nil {
			continue
		}
		if s.Session.Transcript != "" {
			out = append(out, s.Session.Transcript)
		}
		switch s.Session.Program {
		case "claude":
			if s.Session.Login != "" {
				out = append(out, filepath.Join(s.Session.Login, "projects", transcript.ClaudeDir(bay.Path)))
			}
		case "codex":
			codex = true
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

// Excludes are the parts of bay's data folder a copy leaves out: logs,
// locks, and the monitor's own files, which mean nothing on another
// machine.
func Excludes(dataDir string) []string {
	return []string{
		filepath.Join(dataDir, "logs"),
		filepath.Join(dataDir, "locks"),
		filepath.Join(dataDir, "*.lock"),
		filepath.Join(dataDir, "monitor.pid"),
		filepath.Join(dataDir, "monitor.log"),
		filepath.Join(dataDir, "monitor-status.json"),
	}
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
