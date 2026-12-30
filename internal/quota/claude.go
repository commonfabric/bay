package quota

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// statusLineInput is the part of Claude's status line input that holds
// the usage figures.
type statusLineInput struct {
	TranscriptPath string `json:"transcript_path"`
	RateLimits     struct {
		SevenDay *struct {
			UsedPercentage float64 `json:"used_percentage"`
			ResetsAt       int64   `json:"resets_at"`
		} `json:"seven_day"`
	} `json:"rate_limits"`
}

// ErrNoReading means the input holds no weekly usage figures.
var ErrNoReading = errors.New("no weekly usage reading")

// ParseStatusLine reads the weekly usage of login from Claude's status
// line input. The figures are the last ones the session received, which
// is when it last wrote its conversation file; an idle session passes
// figures from its last message. The reading is dated by that file's
// last change, or now when the file cannot be read.
func ParseStatusLine(data []byte, login string, now time.Time) (Reading, error) {
	var in statusLineInput
	if err := json.Unmarshal(data, &in); err != nil {
		return Reading{}, err
	}
	w := in.RateLimits.SevenDay
	if w == nil || w.ResetsAt == 0 {
		return Reading{}, ErrNoReading
	}
	readAt := now
	if in.TranscriptPath != "" {
		if info, err := os.Stat(in.TranscriptPath); err == nil && info.ModTime().Before(now) {
			readAt = info.ModTime()
		}
	}
	return Reading{
		Program: "claude", Login: login, UsedPercent: w.UsedPercentage,
		ResetsAt: time.Unix(w.ResetsAt, 0), ReadAt: readAt, Source: "statusline",
	}, nil
}

// rateLimitEvent is the line of `claude -p --output-format stream-json`
// output that reports usage.
type rateLimitEvent struct {
	Type          string `json:"type"`
	RateLimitInfo struct {
		Status         string `json:"status"`
		UnifiedWindows map[string]struct {
			Utilization float64 `json:"utilization"`
			ResetsAt    int64   `json:"resetsAt"`
		} `json:"unifiedWindows"`
	} `json:"rate_limit_info"`
}

// ParseRequestOutput reads the weekly usage of login from the output of a
// one-message `claude -p --output-format stream-json --verbose` request.
func ParseRequestOutput(out []byte, login string, now time.Time) (Reading, error) {
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	for sc.Scan() {
		var ev rateLimitEvent
		if json.Unmarshal(sc.Bytes(), &ev) != nil || ev.Type != "rate_limit_event" {
			continue
		}
		w, ok := ev.RateLimitInfo.UnifiedWindows["seven_day"]
		if !ok || w.ResetsAt == 0 {
			continue
		}
		used := w.Utilization * 100
		if ev.RateLimitInfo.Status == "rejected" {
			used = 100
		}
		return Reading{
			Program: "claude", Login: login, UsedPercent: used,
			ResetsAt: time.Unix(w.ResetsAt, 0), ReadAt: now, Source: "request",
		}, nil
	}
	return Reading{}, ErrNoReading
}

// RequestTimeout bounds a one-message request.
const RequestTimeout = 45 * time.Second

// RequestClaude makes a one-message request under the Claude login in the
// folder login, and reads its weekly usage from the reply. defaultLogin
// is the folder Claude uses when CLAUDE_CONFIG_DIR is unset; for it the
// variable is removed, because Claude started with it set to its default
// folder does not find the login kept there. The request is not saved as
// a conversation, and runs in the temporary folder with no hooks or
// project settings.
func RequestClaude(ctx context.Context, login, defaultLogin string) (Reading, error) {
	ctx, cancel := context.WithTimeout(ctx, RequestTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "claude", "-p", "Reply with the word ok.",
		"--model", "haiku", "--output-format", "stream-json", "--verbose",
		"--max-turns", "1", "--no-session-persistence", "--setting-sources", "user")
	cmd.Dir = os.TempDir()
	cmd.WaitDelay = time.Second
	cmd.Env = loginEnv(os.Environ(), login, defaultLogin)
	out, err := cmd.Output()
	r, perr := ParseRequestOutput(out, login, time.Now())
	if perr == nil {
		return r, nil
	}
	if err != nil {
		return Reading{}, fmt.Errorf("asking login %s for its usage: %w", login, err)
	}
	return Reading{}, fmt.Errorf("asking login %s for its usage: %w", login, perr)
}

// loginEnv is env with CLAUDE_CONFIG_DIR naming login, or removed when
// login is the default folder.
func loginEnv(env []string, login, defaultLogin string) []string {
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if strings.HasPrefix(kv, "CLAUDE_CONFIG_DIR=") {
			continue
		}
		out = append(out, kv)
	}
	if login != defaultLogin {
		out = append(out, "CLAUDE_CONFIG_DIR="+login)
	}
	return out
}
