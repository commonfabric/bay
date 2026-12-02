package headless

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/BurntSushi/toml"
)

type adapter interface {
	startArgs(r *Record) ([]string, error)
	conversationID(event []byte) string
}

func programAdapter(program string) (adapter, error) {
	if program == "codex" {
		return codexAdapter{}, nil
	}
	return nil, fmt.Errorf("--headless supports Codex only (got %q)", program)
}

// ValidateRound checks the program and role supported for headless rounds.
func ValidateRound(program, role string) error {
	if _, err := programAdapter(program); err != nil {
		return err
	}
	if role != Review && role != Implement {
		return fmt.Errorf("--headless supports --role review or implement (got %q)", role)
	}
	return nil
}

type codexAdapter struct{}

func (codexAdapter) startArgs(r *Record) ([]string, error) {
	sandbox := "read-only"
	if r.Role == Implement {
		sandbox = "workspace-write"
	}
	args := []string{"exec", "--json", "--skip-git-repo-check", "-s", sandbox, "-C", r.Worktree, "-c", "approval_policy=never"}
	if r.Role == Implement {
		var roots strings.Builder
		if err := toml.NewEncoder(&roots).Encode(map[string][]string{"writable_roots": r.WritableRoots}); err != nil {
			return nil, fmt.Errorf("encoding writable roots: %w", err)
		}
		_, value, _ := strings.Cut(roots.String(), "=")
		args = append(args, "-c", "sandbox_workspace_write.writable_roots="+strings.TrimSpace(value))
	}
	args = append(args, "-o", r.ResultPath)
	if r.Model != "" {
		args = append(args, "-m", r.Model)
	}
	return append(args, "-"), nil
}

func (codexAdapter) conversationID(line []byte) string {
	var event struct {
		Type     string `json:"type"`
		ThreadID string `json:"thread_id"`
	}
	if json.Unmarshal(line, &event) == nil && event.Type == "thread.started" {
		return event.ThreadID
	}
	return ""
}

// programEnv is the program's environment: bay's own without tmux's
// variables, and for an implement round also without the variables that
// point git at another repository, so its commits land in its worktree.
func programEnv(role string) []string {
	base := os.Environ()
	if role == Implement {
		base = withoutRepositoryEnv(base)
	}
	var env []string
	for _, item := range base {
		if strings.HasPrefix(item, "TMUX=") || strings.HasPrefix(item, "TMUX_PANE=") {
			continue
		}
		env = append(env, item)
	}
	return env
}
