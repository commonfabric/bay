package headless

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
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
	args := []string{"exec", "--json", "--skip-git-repo-check", "-s", sandbox, "-C", r.programDir(), "-c", "approval_policy=never"}
	if r.Role == Implement {
		var roots strings.Builder
		if err := toml.NewEncoder(&roots).Encode(map[string][]string{"writable_roots": {filepath.Join(r.Clone, ".git"), r.TempDir()}}); err != nil {
			return nil, fmt.Errorf("encoding writable roots: %w", err)
		}
		_, value, _ := strings.Cut(roots.String(), "=")
		// The system's temporary folders are not writable: another bay
		// can be in one. The round has its own, beside its clone.
		args = append(args, "-c", "sandbox_workspace_write.writable_roots="+strings.TrimSpace(value),
			"-c", "sandbox_workspace_write.network_access=false",
			"-c", "sandbox_workspace_write.exclude_tmpdir_env_var=true",
			"-c", "sandbox_workspace_write.exclude_slash_tmp=true")
	}
	args = append(args, "-o", r.ResultPath)
	if r.Model != "" {
		args = append(args, "-m", r.Model)
	}
	return append(args, "-"), nil
}

// TempDir is an implement round's temporary folder, given to Codex as
// TMPDIR.
func (r Record) TempDir() string { return filepath.Join(filepath.Dir(r.Clone), "tmp") }

func (r Record) programDir() string {
	if r.Role == Implement {
		return r.Clone
	}
	return r.Worktree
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
