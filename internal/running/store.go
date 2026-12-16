package running

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Dir is the folder, in bay's data folder, that holds the saved lists.
const Dir = "running"

// Keep is how many saved lists are kept. The oldest are removed.
const Keep = 12

// Interval is how often bay's monitor saves a list.
const Interval = 5 * time.Minute

// fileTime is the layout of a saved list's file name, without ".json".
const fileTime = "20060102T150405Z"

// Saved is one saved list's file.
type Saved struct {
	Path string
	Made time.Time
}

// Save writes the list into dataDir/running, named by the time it was
// made, then removes the oldest lists beyond keep. The file is written
// whole or not at all.
func Save(dataDir string, l *List, keep int) (string, error) {
	made, err := time.Parse(time.RFC3339, l.Made)
	if err != nil {
		return "", fmt.Errorf("the list's time %q: %w", l.Made, err)
	}
	dir := filepath.Join(dataDir, Dir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	data, err := json.MarshalIndent(l, "", "  ")
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, made.UTC().Format(fileTime)+".json")
	tmp, err := os.CreateTemp(dir, ".save-*")
	if err != nil {
		return "", err
	}
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return "", err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return "", err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		os.Remove(tmp.Name())
		return "", err
	}
	saved, err := SavedLists(dataDir)
	if err != nil {
		return path, err
	}
	for len(saved) > keep {
		if err := os.Remove(saved[0].Path); err != nil && !os.IsNotExist(err) {
			return path, err
		}
		saved = saved[1:]
	}
	return path, nil
}

// SavedLists returns the saved lists in dataDir, oldest first. A folder that
// does not exist holds none.
func SavedLists(dataDir string) ([]Saved, error) {
	entries, err := os.ReadDir(filepath.Join(dataDir, Dir))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Saved
	for _, e := range entries {
		name, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok || e.IsDir() {
			continue
		}
		made, err := time.Parse(fileTime, name)
		if err != nil {
			continue
		}
		out = append(out, Saved{Path: filepath.Join(dataDir, Dir, e.Name()), Made: made})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Made.Before(out[j].Made) })
	return out, nil
}

// Due reports whether a list is due: none is saved, or the newest was
// made interval or more before now.
func Due(dataDir string, now time.Time, interval time.Duration) bool {
	saved, err := SavedLists(dataDir)
	if err != nil {
		return false
	}
	return len(saved) == 0 || now.Sub(saved[len(saved)-1].Made) >= interval
}

// Load reads a saved list.
func Load(path string) (*List, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var l List
	if err := json.Unmarshal(data, &l); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if l.Version > Version {
		return nil, fmt.Errorf("%s: made by a newer bay (format %d; this bay reads %d)", path, l.Version, Version)
	}
	return &l, nil
}

// Newest reads the newest saved list in dataDir. It returns nil and no
// error when none is saved.
func Newest(dataDir string) (*List, error) {
	saved, err := SavedLists(dataDir)
	if err != nil || len(saved) == 0 {
		return nil, err
	}
	return Load(saved[len(saved)-1].Path)
}
