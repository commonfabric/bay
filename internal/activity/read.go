package activity

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/commonfabric/bay/internal/transcript"
)

// codexWalk is how often the folder of Codex sessions is listed again.
const codexWalk = time.Minute

// files returns the transcripts of the bays, each with its bay.
func (s *Scanner) files(bays []Bay, now time.Time) map[string]string {
	out := map[string]string{}
	roots := transcript.ClaudeLoginRootsIn(s.Home)
	byPath := map[string]string{}
	for _, bay := range bays {
		byPath[bay.Path] = bay.Ref
		for _, root := range roots {
			found, _ := filepath.Glob(filepath.Join(root, transcript.ClaudeDir(bay.Path), "*.jsonl"))
			for _, path := range found {
				out[path] = bay.Ref
			}
		}
	}
	s.listCodex(now)
	for path, cwd := range s.codex {
		if ref := byPath[cwd]; ref != "" {
			out[path] = ref
		}
	}
	return out
}

// listCodex keeps the worktree of each Codex session the person talks to.
func (s *Scanner) listCodex(now time.Time) {
	if s.codex != nil && now.Sub(s.walked) < codexWalk {
		return
	}
	if s.codex == nil {
		s.codex = map[string]string{}
	}
	s.walked = now
	roots, _ := filepath.Glob(filepath.Join(s.Home, ".codex*", "sessions"))
	for _, root := range roots {
		_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".jsonl") {
				return nil
			}
			if _, ok := s.codex[path]; !ok {
				// A file with no line yet is tried again at the next list.
				if cwd, read := transcript.CodexWorktree(path); read {
					s.codex[path] = cwd
				}
			}
			return nil
		})
	}
}

// maxLine is the longest line that is read. A longer one is a tool's
// output.
const maxLine = 1 << 20

// read reads the file from where the last read stopped. The last line is
// left for the next read while it has no end.
func (s *Scanner) read(path string, f *fileState) {
	file, err := os.Open(path)
	if err != nil {
		return
	}
	defer file.Close()
	if _, err := file.Seek(f.Offset, io.SeekStart); err != nil {
		return
	}
	codex := strings.Contains(path, string(filepath.Separator)+"sessions"+string(filepath.Separator))
	r := bufio.NewReaderSize(file, maxLine)
	var long int64 // bytes read of a line longer than maxLine
	for {
		line, err := r.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			long += int64(len(line))
			continue
		}
		if err != nil {
			return
		}
		size := long + int64(len(line))
		if long > 0 {
			long = 0
			f.Offset += size
			continue
		}
		read := true
		if codex {
			read = s.codexLine(line, f)
		} else {
			read = s.claudeLine(line, f)
		}
		if !read {
			return
		}
		f.Offset += size
	}
}

// settle is how long after a prompt it is judged. By then the terminals'
// activity around it has been sampled.
const settle = 10 * time.Second

// unsettled reports whether it is too soon to judge a prompt sent at a time.
func (s *Scanner) unsettled(at time.Time) bool {
	return s.Typed != nil && s.now.Sub(at) < settle
}

// claudeLine reads one line. It returns false, having changed nothing,
// when the line is to be read again at a later scan.
func (s *Scanner) claudeLine(line []byte, f *fileState) bool {
	switch {
	case bytes.Contains(line, []byte(`"isSidechain":true`)):
	case bytes.Contains(line, []byte(`"type":"assistant"`)):
		at := lastStamp(line)
		f.worked(at)
		if bytes.Contains(line, []byte(`"stop_reason":"end_turn"`)) {
			f.Ended = later(f.Ended, at)
		}
	case bytes.Contains(line, []byte(`"tool_use_id"`)):
	case bytes.Contains(line, []byte(`"type":"user"`)), bytes.Contains(line, []byte(`"queued_command"`)):
		m, source, ok := transcript.ClaudePrompt(line)
		if !ok {
			return true
		}
		judged := f.Offset < f.Judged
		if m.From == "person" && !judged && s.unsettled(m.Timestamp) {
			return false
		}
		f.Turn = m.Timestamp
		if m.From != "person" || judged {
			return true
		}
		// Text typed into the terminal can have been sent by a program,
		// and so can a queued prompt or an accepted suggestion. Only text
		// typed into the terminal is left out when nobody typed it; any
		// prompt counts as seen only when keys were pressed as it was sent.
		counts, seen := s.typed(f.Ref, m.Timestamp)
		if source != "typed" {
			counts = true
		}
		if counts {
			f.prompted(m.Timestamp, m.Text, seen)
		}
	}
	return true
}

// codexLine reads one line as claudeLine does.
func (s *Scanner) codexLine(line []byte, f *fileState) bool {
	var e struct {
		Timestamp time.Time `json:"timestamp"`
		Payload   struct {
			Type string `json:"type"`
		} `json:"payload"`
	}
	if json.Unmarshal(line, &e) != nil {
		return true
	}
	if text, ok := transcript.CodexPrompt(line); ok {
		judged := f.Offset < f.Judged
		if !judged && s.unsettled(e.Timestamp) {
			return false
		}
		f.Turn = e.Timestamp
		if counts, seen := s.typed(f.Ref, e.Timestamp); counts && !judged {
			f.prompted(e.Timestamp, text, seen)
		}
		return true
	}
	switch e.Payload.Type {
	case "task_started":
		f.Turn = e.Timestamp
	case "task_complete":
		f.Ended = later(f.Ended, e.Timestamp)
	}
	f.worked(e.Timestamp)
	return true
}

// typed reports whether a prompt counts as the person's, as far as is
// known, and whether the person was seen typing it. A prompt sent while
// nobody watched the window counts, and was not seen.
func (s *Scanner) typed(ref string, at time.Time) (counts, seen bool) {
	if s.Typed == nil {
		return true, false
	}
	typed, known := s.Typed(ref, at)
	return typed || !known, typed && known
}

func (f *fileState) prompted(at time.Time, text string, seen bool) {
	f.Prompts = append(f.Prompts, prompt{At: at, Hash: hash(text), Typed: seen})
	if n := len(f.Prompts); n > keptPrompts {
		f.Prompts = append([]prompt(nil), f.Prompts[n-keptPrompts:]...)
	}
}

// worked records that the agent did something.
func (f *fileState) worked(at time.Time) {
	if !f.Turn.IsZero() && at.Sub(f.Turn) >= MinTurn && at.After(f.Agent) {
		f.Agent = at
	}
}

// lastStamp is the time in the line's last "timestamp" field.
func lastStamp(line []byte) time.Time {
	const field = `"timestamp":"`
	k := bytes.LastIndex(line, []byte(field))
	if k < 0 {
		return time.Time{}
	}
	text, _, _ := strings.Cut(string(line[k+len(field):min(len(line), k+len(field)+40)]), `"`)
	at, _ := time.Parse(time.RFC3339Nano, text)
	return at
}
