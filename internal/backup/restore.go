package backup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/commonfabric/bay/internal/manifest"
)

// RestoreDir is the folder, in bay's data folder, where restic writes a
// copy's files before they are moved into place.
const RestoreDir = "backup-restore"

// RestoreTarget says where a copy is restored.
type RestoreTarget struct {
	DataDir string
	Home    string
	// Snapshot names the snapshot to restore, by its ID or a prefix of
	// it; empty is the latest.
	Snapshot string
	// Force writes the copy over files on this machine that changed after
	// the copy was made.
	Force bool
	// Clone makes a dock's checkout from its origin. Nil uses git clone.
	Clone func(ctx context.Context, origin, path string) error
}

// RestoreResult reports what a restore put back.
type RestoreResult struct {
	Snapshot Snapshot
	Index    Index
	// Restored are the bays whose checkouts were made again.
	Restored []Work
	// Present are the bays whose checkouts were already there and were
	// left as they are.
	Present []Work
	// Cloned are the docks whose checkouts were cloned.
	Cloned []string
	// Failed counts the bays whose checkouts could not be made again.
	Failed int
	// Warnings name what could not be put back.
	Warnings []string
}

// ErrNewer reports that files on this machine changed after the copy was
// made, and would be written over.
type ErrNewer struct {
	Files []string
}

func (e *ErrNewer) Error() string {
	var b strings.Builder
	b.WriteString("these files on this machine changed after the copy was made, and restoring would write over them (use --force to do it anyway):")
	for _, f := range e.Files {
		b.WriteString("\n  " + f)
	}
	return b.String()
}

// FindSnapshot returns the snapshot of bay's that id names, by its ID or
// a prefix of it; an empty id names the latest.
func FindSnapshot(ctx context.Context, r Restic, id string) (Snapshot, error) {
	snaps, err := r.Snapshots(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	if len(snaps) == 0 {
		return Snapshot{}, errors.New("the repository holds no copy made by bay backup")
	}
	if id == "" {
		return snaps[len(snaps)-1], nil
	}
	var found []Snapshot
	for _, s := range snaps {
		if strings.HasPrefix(s.ID, id) {
			found = append(found, s)
		}
	}
	switch len(found) {
	case 0:
		return Snapshot{}, fmt.Errorf("no copy made by bay backup has the ID %s", id)
	case 1:
		return found[0], nil
	}
	return Snapshot{}, fmt.Errorf("%d copies have IDs that begin %s", len(found), id)
}

// ReadIndex reads the record of a copy from a snapshot, and checks that
// it can be restored here.
func ReadIndex(ctx context.Context, r Restic, snap Snapshot, t RestoreTarget) (Index, error) {
	path := filepath.Join(t.DataDir, WorkDir, IndexFile)
	data, err := r.Dump(ctx, snap.ID, path)
	if err != nil {
		return Index{}, fmt.Errorf("reading the copy's record at %s: %w (a copy is restored only where bay's data folder is at the same path)", path, err)
	}
	var idx Index
	if err := json.Unmarshal(data, &idx); err != nil {
		return idx, fmt.Errorf("reading the copy's record: %w", err)
	}
	if idx.Version < 2 {
		return idx, fmt.Errorf("the copy was made by an older bay, whose copies this bay cannot restore")
	}
	if idx.Home != t.Home {
		return idx, fmt.Errorf("the copy was made with home folder %s, and this machine's is %s; bay's record and the agents' conversations name paths under the first", idx.Home, t.Home)
	}
	return idx, nil
}

// placements returns, for each file and folder of the copy, where restic
// writes it under staging and where it goes.
func placements(idx Index, dataDir, staging string) (from, to []string) {
	for _, c := range idx.State {
		from = append(from, filepath.Join(staging, dataDir, WorkDir, StateDir, c.Name))
		to = append(to, c.Path)
	}
	for _, p := range idx.Paths {
		from = append(from, filepath.Join(staging, p))
		to = append(to, p)
	}
	return from, to
}

// stateLocks returns, for each state folder of the copy, the locks that
// its owner takes while it writes there, in the order to take them. For
// bay's data folder they are the locks of manifest.json and archive.json,
// and the record's all.lock, which counts from when the copy's record is in
// place.
func stateLocks(idx Index, dataDir string) map[string][]string {
	locks := map[string][]string{}
	for _, c := range idx.State {
		switch c.Name {
		case "bay":
			manifestPath := filepath.Join(dataDir, "manifest.json")
			locks[c.Path] = []string{
				manifestPath + ".lock",
				filepath.Join(dataDir, "archive.json.lock"),
				manifest.RecordLockPath(manifestPath),
			}
		case "docket":
			locks[c.Path] = []string{filepath.Join(c.Path, ".lock")}
		}
	}
	return locks
}

// place moves the copy's files at from into place at to, holding the
// flocks on lockPaths, taken in order. It first runs before, when that is
// not nil.
func place(from, to string, lockPaths []string, before func() error) error {
	for _, p := range lockPaths {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		unlock, err := flockWait(p, stateLockWait)
		if err != nil {
			return err
		}
		defer unlock()
	}
	if before != nil {
		if err := before(); err != nil {
			return err
		}
	}
	return moveTree(from, to)
}

// setAsideRecord moves the files of bay's record folder in dataDir, if
// there is one, to record.before-restore-<time>, so that the copy's record
// replaces them whole: the copy's own record files, or, in a copy made
// before the record moved, its manifest.json and archive.json. The
// record's locks stay where they are, so that a lock held on one still
// holds. It returns where the files went, or "".
func setAsideRecord(dataDir string, now time.Time) (string, error) {
	root := filepath.Join(dataDir, manifest.RecordDir)
	entries, err := os.ReadDir(root)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	// The schema goes first: without it, the folder is not read as a
	// record.
	slices.SortStableFunc(entries, func(a, b fs.DirEntry) int {
		switch {
		case a.Name() == manifest.SchemaFile:
			return -1
		case b.Name() == manifest.SchemaFile:
			return 1
		}
		return 0
	})
	aside := root + ".before-restore-" + now.UTC().Format("20060102T150405Z")
	moved := false
	for _, e := range entries {
		if e.Name() == manifest.RecordLocksDir {
			continue
		}
		if !moved {
			if err := os.Mkdir(aside, 0o755); err != nil {
				return "", fmt.Errorf("setting aside %s: %w", root, err)
			}
			moved = true
		}
		if err := os.Rename(filepath.Join(root, e.Name()), filepath.Join(aside, e.Name())); err != nil {
			return aside, fmt.Errorf("setting aside %s: %w", root, err)
		}
	}
	if !moved {
		return "", nil
	}
	return aside, nil
}

// setAsideTabs moves the files of bay's record that are in the folders of
// docket's items into the folder aside, as items/<item>/tabs/<name>.
func setAsideTabs(tabs []string, aside string) error {
	if aside == "" {
		return nil
	}
	for _, tab := range tabs {
		item := filepath.Base(filepath.Dir(filepath.Dir(tab)))
		to := filepath.Join(aside, "items", item, "tabs")
		if err := os.MkdirAll(to, 0o755); err != nil {
			return fmt.Errorf("setting aside %s: %w", tab, err)
		}
		if err := moveTree(tab, filepath.Join(to, filepath.Base(tab))); err != nil {
			return fmt.Errorf("setting aside %s: %w", tab, err)
		}
	}
	return nil
}

// isTab reports whether rel, in docket's folder, is a bay's file in an
// item's folder.
func isTab(rel string) bool {
	parts := strings.Split(rel, string(filepath.Separator))
	return len(parts) == 4 && parts[0] == "items" && parts[2] == "tabs"
}

// newerHere returns the files on this machine, at the places the copy's
// files go, that changed after the copy was made.
func newerHere(idx Index, dataDir string, made time.Time) ([]string, error) {
	const limit = 20
	var out []string
	_, to := placements(idx, dataDir, "")
	for _, p := range to {
		if !exists(p) {
			continue
		}
		// Lock files hold nothing, and the restore takes some itself.
		// A bay's file in an item's folder is part of bay's record.
		skip := func(rel string) bool { return strings.HasSuffix(rel, ".lock") || isTab(rel) }
		if p == dataDir {
			// Bay's record is guarded by the refusal to restore over open
			// bays, and is written by every bay command, including the
			// restore itself.
			skip = func(rel string) bool {
				return skipData(rel) || rel == "manifest.json" || strings.HasPrefix(rel, manifest.RecordDir+string(filepath.Separator))
			}
		}
		files, err := newerFiles(p, made, skip, limit-len(out))
		if err != nil {
			return out, err
		}
		out = append(out, files...)
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

// Restore puts a copy's files back where they were, then makes each bay's
// checkout again. A checkout that is already there is left as it is.
// It refuses, unless t.Force, when files on this machine at the places
// the copy's files go changed after the copy was made.
func Restore(ctx context.Context, r Restic, t RestoreTarget) (RestoreResult, error) {
	var res RestoreResult
	// No copy is made while the restore runs: one made now would leave
	// out the bays not yet made again, and become the latest.
	if err := os.MkdirAll(t.DataDir, 0o755); err != nil {
		return res, err
	}
	unlock, err := lock(t.DataDir)
	if err != nil {
		return res, err
	}
	defer unlock()
	snap, err := FindSnapshot(ctx, r, t.Snapshot)
	if err != nil {
		return res, err
	}
	res.Snapshot = snap
	idx, err := ReadIndex(ctx, r, snap, t)
	if err != nil {
		return res, err
	}
	res.Index = idx
	if !t.Force {
		// The copy's record is written before the state is copied, and
		// the snapshot's own time is when restic began, later.
		made, err := time.Parse(time.RFC3339, idx.Made)
		if err != nil {
			return res, fmt.Errorf("reading the time of copy %s: %w", snap.ShortID, err)
		}
		newer, err := newerHere(idx, t.DataDir, made)
		if err != nil {
			return res, err
		}
		if len(newer) > 0 {
			return res, &ErrNewer{Files: newer}
		}
	}

	staging := filepath.Join(t.DataDir, RestoreDir)
	if err := os.RemoveAll(staging); err != nil {
		return res, err
	}
	if err := os.MkdirAll(staging, 0o700); err != nil {
		return res, err
	}
	defer os.RemoveAll(staging)
	if err := r.Restore(ctx, snap.ID, staging); err != nil {
		return res, err
	}
	from, to := placements(idx, t.DataDir, staging)
	if err := placeAll(idx, t.DataDir, from, to, &res); err != nil {
		return res, err
	}
	RestoreWork(ctx, idx, filepath.Join(staging, t.DataDir, WorkDir), t.Clone, &res)
	return res, nil
}

// placeAll moves the copy's files at from into place at to. Bay's record
// spans its own folder and docket's, so it holds the locks of both until
// all are in place. The making of the checkouts, which can take minutes,
// comes after.
func placeAll(idx Index, dataDir string, from, to []string, res *RestoreResult) error {
	locks := stateLocks(idx, dataDir)
	for _, c := range idx.State {
		for _, p := range locks[c.Path] {
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				return err
			}
			unlock, err := flockWait(p, stateLockWait)
			if err != nil {
				return err
			}
			defer unlock()
		}
	}
	for i := range from {
		if !exists(from[i]) {
			res.Warnings = append(res.Warnings, fmt.Sprintf("%s is not in the copy", to[i]))
			continue
		}
		var before func() error
		var aside string
		if filepath.Clean(to[i]) == filepath.Clean(dataDir) {
			before = func() error {
				tabs, err := manifest.TabFiles(filepath.Join(dataDir, "manifest.json"))
				if err != nil {
					res.Warnings = append(res.Warnings, fmt.Sprintf("finding the bays' files from before the restore: %v", err))
				}
				aside, err = setAsideRecord(dataDir, time.Now())
				if err == nil {
					err = setAsideTabs(tabs, aside)
				}
				if aside != "" {
					res.Warnings = append(res.Warnings, fmt.Sprintf("bay's record from before the restore is kept at %s", aside))
				}
				return err
			}
		}
		if err := place(from[i], to[i], nil, before); err != nil {
			if aside != "" {
				return fmt.Errorf("putting back %s: %w (what was set aside of bay's record from before the restore is at %s)", to[i], err, aside)
			}
			return fmt.Errorf("putting back %s: %w", to[i], err)
		}
	}
	return nil
}

// RestoreWork makes each bay's checkout in idx again, from the packs in
// dir.
func RestoreWork(ctx context.Context, idx Index, dir string, clone func(ctx context.Context, origin, path string) error, res *RestoreResult) {
	if clone == nil {
		clone = gitClone
	}
	docks := map[string]DockIndex{}
	for _, d := range idx.Docks {
		docks[d.Name] = d
	}
	type dockState struct {
		cloned bool
		err    error
	}
	states := map[string]dockState{}
	for _, w := range idx.Work {
		dock, ok := docks[w.Dock]
		if !ok || dock.Path == "" {
			res.Warnings = append(res.Warnings, fmt.Sprintf("bay %s: dock %s has no checkout in the copy's record", w.Bay, w.Dock))
			res.Failed++
			continue
		}
		if w.Kind != "home" && exists(w.Path) {
			res.Present = append(res.Present, w)
			continue
		}
		st, seen := states[dock.Name]
		if !seen {
			st.cloned, st.err = ensureCheckout(ctx, dock, clone)
			states[dock.Name] = st
			if st.err != nil {
				res.Warnings = append(res.Warnings, fmt.Sprintf("dock %s: %v", dock.Name, st.err))
			}
			if st.cloned {
				res.Cloned = append(res.Cloned, dock.Name)
			}
		}
		if st.err != nil {
			res.Failed++
			continue
		}
		if w.Kind == "home" && !st.cloned {
			// The dock's own checkout was there before the restore, and
			// holds the work it holds now.
			res.Present = append(res.Present, w)
			continue
		}
		note, err := restoreWork(ctx, w, dock.Path, filepath.Join(dir, w.Pack))
		if err != nil {
			res.Warnings = append(res.Warnings, fmt.Sprintf("bay %s in dock %s: %v", w.Bay, w.Dock, err))
			res.Failed++
			continue
		}
		if note != "" {
			res.Warnings = append(res.Warnings, fmt.Sprintf("bay %s in dock %s: %s", w.Bay, w.Dock, note))
		}
		res.Restored = append(res.Restored, w)
	}
}

// ensureCheckout makes the dock's checkout by cloning its origin when it
// is missing, and fetches its origin when it is there. It reports whether
// it cloned.
func ensureCheckout(ctx context.Context, dock DockIndex, clone func(ctx context.Context, origin, path string) error) (bool, error) {
	if exists(dock.Path) {
		if dock.Origin != "" {
			if _, err := gitOut(ctx, nil, dock.Path, "fetch", "-q", "origin"); err != nil {
				return false, err
			}
		}
		return false, nil
	}
	if dock.Origin == "" {
		return false, fmt.Errorf("checkout %s is missing and the copy records no origin to clone it from", dock.Path)
	}
	if err := os.MkdirAll(filepath.Dir(dock.Path), 0o755); err != nil {
		return false, err
	}
	if err := clone(ctx, dock.Origin, dock.Path); err != nil {
		return false, err
	}
	return true, nil
}

func gitClone(ctx context.Context, origin, path string) error {
	_, err := gitOut(ctx, nil, filepath.Dir(path), "clone", "-q", origin, path)
	return err
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
