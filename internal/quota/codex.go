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

	"github.com/commonfabric/bay/internal/transcript"
)

type codexRolloutLine struct {
	Timestamp string `json:"timestamp"`
	Type      string `json:"type"`
	Payload   struct {
		RateLimits *codexRateLimits `json:"rate_limits"`
	} `json:"payload"`
}

// codexRateLimits is Codex's record of one limit. A session file can hold
// records of several, told apart by limit_id.
type codexRateLimits struct {
	LimitID              string       `json:"limit_id"`
	Primary              *codexWindow `json:"primary"`
	Secondary            *codexWindow `json:"secondary"`
	RateLimitReachedType *string      `json:"rate_limit_reached_type"`
}

type codexWindow struct {
	UsedPercent   float64 `json:"used_percent"`
	WindowMinutes int     `json:"window_minutes"`
	ResetsAt      int64   `json:"resets_at"`
}

// weekMinutes is the length of a weekly window.
const weekMinutes = 7 * 24 * 60

// ofLogin reports whether the record is of the limit that all of the
// login's work counts against, "codex". The others are of one model or of
// a reserve. Older records name no limit.
func (rl *codexRateLimits) ofLogin() bool {
	return rl.LimitID == "" || rl.LimitID == "codex"
}

// reached is the kind of limit that stopped the login, or "". Codex writes
// rate_limit_reached when a window is full, and one of these when the
// login's workspace has nothing left to spend:
// workspace_owner_credits_depleted, workspace_member_credits_depleted,
// workspace_owner_usage_limit_reached, workspace_member_usage_limit_reached.
func (rl *codexRateLimits) reached() string {
	if rl.RateLimitReachedType == nil {
		return ""
	}
	return strings.TrimSpace(*rl.RateLimitReachedType)
}

// workspaceStop says why the login is stopped by its workspace's credits or
// usage limit, which no window's reset ends. It is empty when it is not.
func (rl *codexRateLimits) workspaceStop() string {
	kind := rl.reached()
	switch {
	case !strings.HasPrefix(kind, "workspace_"):
		return ""
	case strings.HasSuffix(kind, "_credits_depleted"):
		return "the workspace has no credits left"
	case strings.HasSuffix(kind, "_usage_limit_reached"):
		return "the workspace is at its usage limit"
	}
	return "the workspace is stopped (" + kind + ")"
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

// parseCodexRollout returns the last reading of the login's limit in one Codex
// rollout JSONL file, dated by that entry's timestamp (or the file's
// modification time when the entry carries no timestamp).
func parseCodexRollout(path, login string, now time.Time) (Reading, error) {
	f, err := os.Open(path)
	if err != nil {
		return Reading{}, err
	}
	defer f.Close()

	var modTime time.Time
	if info, err := f.Stat(); err == nil {
		modTime = info.ModTime()
	}

	var last *codexRateLimits
	var lastTS time.Time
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
		rl := entry.Payload.RateLimits
		if rl.ofLogin() && (rl.Primary != nil || rl.Secondary != nil || rl.workspaceStop() != "") {
			last = rl
			lastTS = parseCodexTimestamp(entry.Timestamp)
		}
	}
	if last == nil {
		return Reading{}, ErrNoReading
	}
	readAt := lastTS
	if readAt.IsZero() {
		readAt = modTime
	}
	if readAt.IsZero() {
		readAt = now
	}
	return readingFromCodexLimits(last, login, readAt, now)
}

func parseCodexTimestamp(s string) time.Time {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t
	}
	return time.Time{}
}

func containsRateLimits(line []byte) bool {
	return strings.Contains(string(line), `"rate_limits"`)
}

// readingFromCodexLimits returns the reading of the weekly window (the
// longest one), or of a shorter active window when only that one is full.
// A full shorter window never hides a full week. A login that its workspace
// stops is full until transcript.UnknownEnd after Codex wrote the record.
func readingFromCodexLimits(rl *codexRateLimits, login string, readAt, now time.Time) (Reading, error) {
	r := Reading{Program: "codex", Login: login, ReadAt: readAt, Source: "session"}
	if reason := rl.workspaceStop(); reason != "" {
		r.UsedPercent = 100
		r.Stop = &Stop{Reason: reason, Until: readAt.Add(transcript.UnknownEnd)}
		return r, nil
	}
	var windows []*codexWindow
	for _, w := range []*codexWindow{rl.Primary, rl.Secondary} {
		if w != nil && w.ResetsAt > 0 {
			windows = append(windows, w)
		}
	}
	if len(windows) == 0 {
		return Reading{}, ErrNoReading
	}
	longest := windows[0]
	for _, w := range windows[1:] {
		if w.WindowMinutes > longest.WindowMinutes {
			longest = w
		}
	}
	r.UsedPercent = clampPercent(longest.UsedPercent)
	r.ResetsAt = time.Unix(longest.ResetsAt, 0)
	if longest.WindowMinutes > 0 && longest.WindowMinutes < weekMinutes {
		r.Weekly = &Window{}
	}
	reached := rl.reached() != ""
	if len(windows) == 1 {
		if reached {
			r.UsedPercent = 100
		}
		return r, nil
	}
	if r.UsedAt(now) >= FullAt {
		return r, nil
	}
	for _, w := range windows {
		resets := time.Unix(w.ResetsAt, 0)
		if w == longest || !now.Before(resets) || (!reached && w.UsedPercent < FullAt) {
			continue
		}
		r.Weekly = &Window{UsedPercent: r.UsedPercent, ResetsAt: r.ResetsAt}
		r.UsedPercent, r.ResetsAt = clampPercent(w.UsedPercent), resets
		if reached {
			r.UsedPercent = 100
		}
		break
	}
	return r, nil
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
