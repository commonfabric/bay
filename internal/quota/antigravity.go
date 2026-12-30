package quota

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

type agyUsageOutput struct {
	Status  string `json:"status"`
	Command struct {
		Name string `json:"name"`
		Data struct {
			Groups []agyUsageGroup `json:"groups"`
		} `json:"data"`
	} `json:"command"`
}

type agyUsageGroup struct {
	Name    string           `json:"name"`
	Buckets []agyUsageBucket `json:"buckets"`
}

type agyUsageBucket struct {
	ID                string  `json:"id"`
	Name              string  `json:"name"`
	Window            string  `json:"window"`
	RemainingFraction float64 `json:"remaining_fraction"`
	ResetTime         string  `json:"reset_time"`
}

// ParseAntigravityUsage reads Antigravity's quota from the output of
// `agy usage --json`. It uses the Gemini Models group's weekly bucket, or
// its 5-hour bucket when that shorter window is active and at or above
// FullAt while the weekly bucket is not.
func ParseAntigravityUsage(out []byte, login string, now time.Time) (Reading, error) {
	var parsed agyUsageOutput
	if err := json.Unmarshal(out, &parsed); err != nil {
		return Reading{}, err
	}
	groups := parsed.Command.Data.Groups
	if len(groups) == 0 {
		return Reading{}, ErrNoReading
	}
	group := groups[0]
	for _, g := range groups {
		if strings.Contains(strings.ToLower(g.Name), "gemini") {
			group = g
			break
		}
	}
	var weekly, short *agyUsageBucket
	for i := range group.Buckets {
		b := &group.Buckets[i]
		switch {
		case b.Window == "weekly" || strings.HasSuffix(b.ID, "-weekly"):
			weekly = b
		case b.Window == "5h" || strings.HasSuffix(b.ID, "-5h"):
			short = b
		}
	}
	chosen := weekly
	var weeklyWindow *Window
	if chosen == nil {
		chosen = short
		weeklyWindow = &Window{}
	}
	if chosen == nil {
		return Reading{}, ErrNoReading
	}
	used := clampPercent((1 - chosen.RemainingFraction) * 100)
	resets := parseRFC3339(chosen.ResetTime)
	if short != nil && short != chosen {
		shortUsed := clampPercent((1 - short.RemainingFraction) * 100)
		shortResets := parseRFC3339(short.ResetTime)
		if shortUsed >= FullAt && (shortResets.IsZero() || now.Before(shortResets)) && used < FullAt {
			weeklyWindow = &Window{UsedPercent: used, ResetsAt: resets}
			used = shortUsed
			resets = shortResets
		}
	}
	return Reading{
		Program:     "antigravity",
		Login:       login,
		UsedPercent: used,
		ResetsAt:    resets,
		ReadAt:      now,
		Source:      "agy-usage",
		Weekly:      weeklyWindow,
	}, nil
}

func parseRFC3339(s string) time.Time {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}
	}
	return t
}

// RequestAntigravity runs `agy usage --json` and parses the returned
// quota figures for login.
func RequestAntigravity(ctx context.Context, login string) (Reading, error) {
	ctx, cancel := context.WithTimeout(ctx, RequestTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "agy", "usage", "--json")
	cmd.Dir = os.TempDir()
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	r, perr := ParseAntigravityUsage(out, login, time.Now())
	if perr == nil {
		return r, nil
	}
	if err != nil {
		return Reading{}, fmt.Errorf("asking antigravity for its usage: %w", err)
	}
	return Reading{}, fmt.Errorf("asking antigravity for its usage: %w", perr)
}
