// Package quota keeps the latest weekly usage reading of each agent login
// and chooses the login an agent starts under.
//
// A reading comes from Claude's status line input, which carries
// rate_limits.seven_day on every turn of a running session, or from a
// one-message request made under the login when no recent reading exists.
package quota

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/commonfabric/bay/internal/manifest"
)

// Reading is one login's weekly usage at one moment.
type Reading struct {
	// Program is the agent program of the login, such as "claude".
	Program string `json:"program"`
	// Login is the login's folder, an absolute path.
	Login string `json:"login"`
	// UsedPercent is the share of the quota used, from 0 to 100: of the
	// weekly quota, unless Weekly is set.
	UsedPercent float64 `json:"used_percent"`
	// ResetsAt is when that quota resets. It is zero when it is not known.
	ResetsAt time.Time `json:"resets_at"`
	// ReadAt is when the reading was taken.
	ReadAt time.Time `json:"read_at"`
	// Source is where the reading came from: "statusline" or "request".
	Source string `json:"source"`
	// Weekly is set when UsedPercent and ResetsAt are those of a shorter
	// window, such as 5 hours, that is full while the week is not. It holds
	// the weekly figures, which apply once the shorter window has reset. It
	// is empty when they are not known.
	Weekly *Window `json:"weekly,omitempty"`
	// Stop is set when the login is stopped by something other than a quota
	// window, so that nothing says when it ends. UsedPercent is then 100.
	Stop *Stop `json:"stop,omitempty"`
}

// Stop is why a login counts as full, and until when bay takes it to be so.
type Stop struct {
	Reason string    `json:"reason"`
	Until  time.Time `json:"until"`
}

// Window is the share of one quota window used, and when it resets.
type Window struct {
	UsedPercent float64   `json:"used_percent"`
	ResetsAt    time.Time `json:"resets_at,omitzero"`
}

// at is the window that applies at now: the shorter window until it
// resets, then the weekly one. Once the week has reset, nothing is used,
// and the next reset counts on from the last one by weeks.
func (r Reading) at(now time.Time) Window {
	if !r.Known(now) {
		return Window{}
	}
	passed := func(t time.Time) bool { return !t.IsZero() && !now.Before(t) }
	w := Window{UsedPercent: r.UsedPercent, ResetsAt: r.ResetsAt}
	if r.Weekly != nil && passed(w.ResetsAt) {
		w = *r.Weekly
	}
	for passed(w.ResetsAt) {
		w.UsedPercent = 0
		w.ResetsAt = w.ResetsAt.Add(7 * 24 * time.Hour)
	}
	return w
}

// Known reports whether the reading still says how much is used at now. It
// does not once its Stop has ended.
func (r Reading) Known(now time.Time) bool {
	return r.Stop == nil || now.Before(r.Stop.Until)
}

// HasRoom reports whether the login is known to be below FullAt at now.
func (r Reading) HasRoom(now time.Time) bool {
	return r.Known(now) && r.UsedAt(now) < FullAt
}

// UsedAt is the share used at now. It is 0 when that is not Known.
func (r Reading) UsedAt(now time.Time) float64 { return r.at(now).UsedPercent }

// NextReset is the first reset after now. It is zero when it is not known.
func (r Reading) NextReset(now time.Time) time.Time { return r.at(now).ResetsAt }

// file is the stored form of the readings.
type file struct {
	Logins []Reading `json:"logins"`
}

// Store is the file of readings in bay's data folder.
type Store struct {
	Path string
}

// DefaultStore is the store in the data folder dataDir.
func DefaultStore(dataDir string) Store {
	return Store{Path: filepath.Join(dataDir, "quota.json")}
}

// Load returns the stored readings, keyed by login folder. A missing file
// holds none.
func (s Store) Load() (map[string]Reading, error) {
	data, err := os.ReadFile(s.Path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]Reading{}, nil
	}
	if err != nil {
		return nil, err
	}
	var f file
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("reading %s: %w", s.Path, err)
	}
	out := make(map[string]Reading, len(f.Logins))
	for _, r := range f.Logins {
		out[r.Login] = r
	}
	return out, nil
}

// unchangedWrite is how long a reading equal to the stored one is not
// written again. The status line reports on every turn, often several
// times a second, and a reading needs to be fresh only to the hour.
const unchangedWrite = time.Minute

// Save stores r in place of the login's earlier reading, unless the
// stored reading is newer. Within one weekly window usage only grows, so
// a reading with a lower share than the stored one for the same window,
// or one for an earlier window, is older than the stored one, whatever
// its date: it comes from a session that has been idle since. It does not
// write when the stored reading has the same figures and is less than a
// minute old.
func (s Store) Save(r Reading) error {
	if err := os.MkdirAll(filepath.Dir(s.Path), 0o755); err != nil {
		return err
	}
	return manifest.WithLock(s.Path, func() error {
		all, err := s.Load()
		if err != nil {
			all = map[string]Reading{}
		}
		if old, ok := all[r.Login]; ok {
			if r.Source == "statusline" && newer(old, r) {
				return nil
			}
			if old.UsedPercent == r.UsedPercent && old.ResetsAt.Equal(r.ResetsAt) && (old.Stop == nil) == (r.Stop == nil) && r.ReadAt.Sub(old.ReadAt) < unchangedWrite {
				return nil
			}
		}
		all[r.Login] = r
		f := file{Logins: make([]Reading, 0, len(all))}
		for _, v := range all {
			f.Logins = append(f.Logins, v)
		}
		sort.Slice(f.Logins, func(i, j int) bool { return f.Logins[i].Login < f.Logins[j].Login })
		data, err := json.MarshalIndent(f, "", "  ")
		if err != nil {
			return err
		}
		tmp := s.Path + ".tmp"
		if err := os.WriteFile(tmp, append(data, '\n'), 0o644); err != nil {
			return err
		}
		return os.Rename(tmp, s.Path)
	})
}

// newer reports whether reading a of a login is newer than reading b: it
// is for a later weekly window, has a higher share used in the same
// window, or has the same share and a later date.
func newer(a, b Reading) bool {
	if !a.ResetsAt.Equal(b.ResetsAt) {
		return a.ResetsAt.After(b.ResetsAt)
	}
	if a.UsedPercent != b.UsedPercent {
		return a.UsedPercent > b.UsedPercent
	}
	return a.ReadAt.After(b.ReadAt)
}
