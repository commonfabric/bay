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

// keptLog is what a rollout said when it had the given size and time.
type keptLog struct {
	size    int64
	written time.Time
	log     codexLog
}

// rollouts lists the session files under root.
func rollouts(root string) ([]string, error) {
	var files []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p == root && errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if !d.IsDir() && strings.HasSuffix(p, ".jsonl") {
			files = append(files, p)
		}
		return nil
	})
	return files, err
}

// codexLogs reads every rollout of a session that began in the folder
// path or beneath it, those of subagents and of codex exec included. With
// a pass, the folders are listed once for it, and a file that has the size
// and time it had is not read again. Without one everything is read.
func (c *Cleaner) codexLogs(path string, procs []occupant.Process, p *pass) ([]codexLog, error) {
	homes, err := c.codexHomes(procs)
	if err != nil {
		return nil, err
	}
	if c.codexCwd == nil {
		c.codexCwd, c.codexLog = map[string]string{}, map[string]keptLog{}
	}
	var logs []codexLog
	for _, home := range homes {
		root := filepath.Join(home, "sessions")
		var files []string
		listed := false
		if p != nil {
			files, listed = p.files[root]
		}
		if !listed {
			if files, err = rollouts(root); err != nil {
				return nil, err
			}
			if p != nil {
				if p.files == nil {
					p.files = map[string][]string{}
				}
				p.files[root] = files
			}
		}
		for _, file := range files {
			cwd, known := c.codexCwd[file]
			if p == nil || !known {
				if cwd, err = rolloutCwd(file); err != nil {
					return nil, err
				}
				// A file that has no whole first line yet is read again.
				if cwd != "" {
					c.codexCwd[file] = cwd
				}
			}
			if !within(cwd, path) {
				continue
			}
			log, err := c.readLog(file, p != nil)
			if err != nil {
				return nil, err
			}
			logs = append(logs, log)
		}
	}
	return logs, nil
}

func (c *Cleaner) readLog(file string, mayKeep bool) (codexLog, error) {
	info, err := os.Stat(file)
	if err != nil {
		return codexLog{}, err
	}
	kept, ok := c.codexLog[file]
	if mayKeep && ok && kept.size == info.Size() && kept.written.Equal(info.ModTime()) {
		return kept.log, nil
	}
	log, err := readRollout(file)
	if err == nil {
		c.codexLog[file] = keptLog{info.Size(), info.ModTime(), log}
	}
	return log, err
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
