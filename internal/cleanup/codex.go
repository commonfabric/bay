package cleanup

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/commonfabric/bay/internal/occupant"
)

// codexLog is what one Codex session file (a rollout) says.
type codexLog struct {
	unfinished bool      // its last turn started and has not ended
	written    time.Time // when the file was last written
}

// isCodex reports whether a process is Codex.
func isCodex(p occupant.Process) bool {
	return strings.HasPrefix(strings.ToLower(filepath.Base(p.Comm)), "codex")
}

// codexHomes lists the folders Codex keeps its sessions under: the usual
// one, and the one each Codex process is told to use.
func (c *Cleaner) codexHomes(procs []occupant.Process) ([]string, error) {
	home, err := c.System.HomeDir()
	if err != nil {
		return nil, err
	}
	homes := []string{filepath.Join(home, ".codex")}
	seen := map[string]bool{homes[0]: true}
	for _, p := range procs {
		if !isCodex(p) {
			continue
		}
		dir, err := c.System.Getenv(p.PID, "CODEX_HOME")
		if err == nil && dir != "" && !seen[dir] {
			seen[dir] = true
			homes = append(homes, dir)
		}
	}
	return homes, nil
}

// codexLogs reads every rollout of a session that began in the folder
// path or beneath it, those of subagents and of codex exec included.
func (c *Cleaner) codexLogs(path string, procs []occupant.Process) ([]codexLog, error) {
	homes, err := c.codexHomes(procs)
	if err != nil {
		return nil, err
	}
	if c.codexCwd == nil {
		c.codexCwd = map[string]string{}
	}
	var logs []codexLog
	for _, home := range homes {
		root := filepath.Join(home, "sessions")
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				if p == root && errors.Is(err, fs.ErrNotExist) {
					return nil
				}
				return err
			}
			if d.IsDir() || !strings.HasSuffix(p, ".jsonl") {
				return nil
			}
			cwd, ok := c.codexCwd[p]
			if !ok {
				if cwd, err = rolloutCwd(p); err != nil {
					return err
				}
				// A file that has no whole first line yet is read again.
				if cwd != "" {
					c.codexCwd[p] = cwd
				}
			}
			if !within(cwd, path) {
				return nil
			}
			log, err := readRollout(p)
			if err != nil {
				return err
			}
			logs = append(logs, log)
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return logs, nil
}

// within reports whether dir is path or beneath it.
func within(dir, path string) bool {
	if dir == "" || path == "" {
		return false
	}
	resolve := func(p string) string {
		if r, err := filepath.EvalSymlinks(p); err == nil {
			return r
		}
		return filepath.Clean(p)
	}
	under := func(d, p string) bool { return d == p || strings.HasPrefix(d, p+string(filepath.Separator)) }
	return under(filepath.Clean(dir), filepath.Clean(path)) || under(resolve(dir), resolve(path))
}

// rolloutCwd returns the folder a rollout's session began in, from its
// first line, or "" when the line is not a session's.
func rolloutCwd(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	line, err := bufio.NewReader(f).ReadBytes('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	var meta struct {
		Type    string `json:"type"`
		Payload struct {
			Cwd string `json:"cwd"`
		} `json:"payload"`
	}
	if json.Unmarshal(line, &meta) != nil || meta.Type != "session_meta" {
		return "", nil
	}
	return meta.Payload.Cwd, nil
}

// readRollout reads whether a rollout's last turn has ended.
func readRollout(path string) (codexLog, error) {
	f, err := os.Open(path)
	if err != nil {
		return codexLog{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return codexLog{}, err
	}
	log := codexLog{written: info.ModTime()}
	r := bufio.NewReader(f)
	for {
		line, err := r.ReadBytes('\n')
		if len(line) > 0 {
			var e struct {
				Type    string `json:"type"`
				Payload struct {
					Type string `json:"type"`
				} `json:"payload"`
			}
			if json.Unmarshal(line, &e) == nil && e.Type == "event_msg" {
				switch e.Payload.Type {
				case "task_started":
					log.unfinished = true
				case "task_complete", "turn_aborted":
					log.unfinished = false
				}
			}
		}
		if errors.Is(err, io.EOF) {
			return log, nil
		}
		if err != nil {
			return codexLog{}, fmt.Errorf("%s: %w", path, err)
		}
	}
}
