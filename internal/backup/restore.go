package backup

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// RestoreTarget says where a copy is restored.
type RestoreTarget struct {
	DataDir string
	Home    string
	// Snapshot names the snapshot to restore; empty is the latest.
	Snapshot string
	// Clone makes a dock's checkout from its origin. Nil uses git clone.
	Clone func(ctx context.Context, origin, path string) error
}

// RestoreResult reports what a restore put back.
type RestoreResult struct {
	Index Index
	// Restored are the bays whose checkouts were made again.
	Restored []Work
	// Present are the bays whose checkouts were already there and were
	// left as they are.
	Present []Work
	// Cloned are the docks whose checkouts were cloned.
	Cloned []string
	// Warnings name what could not be put back.
	Warnings []string
}

// ReadIndex reads the record of a copy from a snapshot, and checks that
// it can be restored here.
func ReadIndex(ctx context.Context, r Restic, t RestoreTarget) (Index, error) {
	snapshot := t.Snapshot
	if snapshot == "" {
		snapshot = "latest"
	}
	data, err := r.Dump(ctx, snapshot, filepath.Join(t.DataDir, WorkDir, IndexFile))
	if err != nil {
		return Index{}, fmt.Errorf("reading the copy's record at %s: %w (a copy is restored only where bay's data folder is at the same path)", filepath.Join(t.DataDir, WorkDir, IndexFile), err)
	}
	var idx Index
	if err := json.Unmarshal(data, &idx); err != nil {
		return idx, fmt.Errorf("reading the copy's record: %w", err)
	}
	if idx.Home != t.Home {
		return idx, fmt.Errorf("the copy was made with home folder %s, and this machine's is %s; bay's record and the agents' conversations name paths under the first", idx.Home, t.Home)
	}
	return idx, nil
}

// Restore writes a copy's files back where they were, then makes each
// bay's checkout again. A checkout that is already there is left as it
// is.
func Restore(ctx context.Context, r Restic, t RestoreTarget) (RestoreResult, error) {
	var res RestoreResult
	idx, err := ReadIndex(ctx, r, t)
	if err != nil {
		return res, err
	}
	res.Index = idx
	snapshot := t.Snapshot
	if snapshot == "" {
		snapshot = "latest"
	}
	if err := r.Restore(ctx, snapshot); err != nil {
		return res, err
	}
	RestoreWork(ctx, idx, filepath.Join(t.DataDir, WorkDir), t.Clone, &res)
	return res, nil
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
