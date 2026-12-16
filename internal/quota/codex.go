package quota

import (
	"bufio"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type codexRolloutLine struct {
	Timestamp string `json:"timestamp"`
	Type      string `json:"type"`
	Payload   struct {
		RateLimits *codexRateLimits `json:"rate_limits"`
	} `json:"payload"`
}

type codexRateLimits struct {
	Primary              *codexWindow `json:"primary"`
	Secondary            *codexWindow `json:"secondary"`
	RateLimitReachedType *string      `json:"rate_limit_reached_type"`
}

type codexWindow struct {
	UsedPercent   float64 `json:"used_percent"`
	WindowMinutes int     `json:"window_minutes"`
	ResetsAt      int64   `json:"resets_at"`
}

// maxCodexRolloutScan bounds how many newest rollout files ReadCodex
// inspects when looking for a rate_limits entry.
const maxCodexRolloutScan = 25

// ReadCodex reads the latest usage figures for the Codex login in folder
// login (such as ~/.codex) from the newest rollout file under
// <login>/sessions that carries a rate_limits record.
func ReadCodex(login string, now time.Time) (Reading, error) {
	sessionsDir := filepath.Join(login, "sessions")
	files, err := newestCodexRollouts(sessionsDir, maxCodexRolloutScan)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Reading{}, ErrNoReading
		}
		return Reading{}, err
	}
	for _, path := range files {
		r, err := parseCodexRollout(path, login, now)
		if err == nil {
			return r, nil
		}
		if !errors.Is(err, ErrNoReading) {
			return Reading{}, err
		}
	}
	return Reading{}, ErrNoReading
}

// newestCodexRollouts returns up to limit rollout .jsonl paths under root,
// newest modification time first.
func newestCodexRollouts(root string, limit int) ([]string, error) {
	type fileEntry struct {
		path    string
		modTime time.Time
	}
	var all []fileEntry
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if path == root {
				return err
			}
			return nil
		}
		if d.IsDir() || !strings.HasSuffix(d.Name(), ".jsonl") {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		all = append(all, fileEntry{path: path, modTime: info.ModTime()})
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(all, func(i, j int) bool {
		if !all[i].modTime.Equal(all[j].modTime) {
			return all[i].modTime.After(all[j].modTime)
		}
		return all[i].path > all[j].path
	})
	if len(all) > limit {
		all = all[:limit]
	}
	out := make([]string, len(all))
	for i, e := range all {
		out[i] = e.path
	}
	return out, nil
}

// parseCodexRollout returns the last rate_limits reading in one Codex
// rollout JSONL file.
func parseCodexRollout(path, login string, now time.Time) (Reading, error) {
	f, err := os.Open(path)
	if err != nil {
		return Reading{}, err
	}
	defer f.Close()

	var last *codexRateLimits
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	for sc.Scan() {
		line := sc.Bytes()
		if !containsRateLimits(line) {
			continue
		}
		var entry codexRolloutLine
		if json.Unmarshal(line, &entry) != nil || entry.Payload.RateLimits == nil {
			continue
		}
		if entry.Payload.RateLimits.Primary != nil || entry.Payload.RateLimits.Secondary != nil {
			last = entry.Payload.RateLimits
		}
	}
	if last == nil {
		return Reading{}, ErrNoReading
	}
	return readingFromCodexLimits(last, login, now)
}

func containsRateLimits(line []byte) bool {
	return strings.Contains(string(line), `"rate_limits"`)
}

// readingFromCodexLimits picks the weekly window (largest WindowMinutes),
// or a shorter active window if it is already at or above FullAt.
func readingFromCodexLimits(rl *codexRateLimits, login string, now time.Time) (Reading, error) {
	var windows []*codexWindow
	if rl.Primary != nil && rl.Primary.ResetsAt > 0 {
		windows = append(windows, rl.Primary)
	}
	if rl.Secondary != nil && rl.Secondary.ResetsAt > 0 {
		windows = append(windows, rl.Secondary)
	}
	if len(windows) == 0 {
		return Reading{}, ErrNoReading
	}
	chosen := windows[0]
	for _, w := range windows[1:] {
		if w.WindowMinutes > chosen.WindowMinutes {
			chosen = w
		}
	}
	reached := rl.RateLimitReachedType != nil && *rl.RateLimitReachedType != ""
	for _, w := range windows {
		resets := time.Unix(w.ResetsAt, 0)
		if now.Before(resets) && (w.UsedPercent >= FullAt || reached) && w.UsedPercent > chosen.UsedPercent {
			chosen = w
		}
	}
	used := clampPercent(chosen.UsedPercent)
	resets := time.Unix(chosen.ResetsAt, 0)
	if reached && now.Before(resets) {
		used = 100
	}
	return Reading{
		Program:     "codex",
		Login:       login,
		UsedPercent: used,
		ResetsAt:    resets,
		ReadAt:      now,
		Source:      "session",
	}, nil
}

func clampPercent(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}
