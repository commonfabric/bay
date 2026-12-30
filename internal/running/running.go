// Package running records what runs in each tmux pane: the agent program
// and the conversation it holds, found from each program's own files, and
// the bay that the pane belongs to. Bay's monitor saves such a list every
// few minutes, so that the setup can be started again after a crash or on
// another machine.
//
// The conversation of each program is found this way:
//
//   - Claude: the file Claude writes for each running process,
//     <login>/sessions/<pid>.json, which names the conversation, its
//     folder, its tmux pane and its status. The login is the folder the
//     file is in.
//   - Codex: the conversation file under <login>/sessions that the process
//     holds open, the newest if it holds several. A Codex that holds none
//     open has the newest conversation for the pane's folder.
//   - Antigravity (agy): the file conversations/<id>.db that the process
//     holds open, the newest if it holds several. agy holds it open only
//     while it works; otherwise the conversation is the newest one,
//     changed since the process started, whose workspace is the pane's
//     folder.
//
// None of these files is a documented interface of its program. Their
// layout was observed on Claude Code 2.1.345, Codex and agy 1.1.2.
package running

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/occupant"
	"github.com/commonfabric/bay/internal/panes"
	"github.com/commonfabric/bay/internal/transcript"
)

// Version is the version of the list's format.
const Version = 1

// The programs whose conversations a list records, by the base name of
// their executable.
const (
	Claude      = "claude"
	Codex       = "codex"
	Antigravity = "agy"
)

// Programs is the set of executable names that FindProgram looks for.
var Programs = map[string]bool{Claude: true, Codex: true, Antigravity: true}

// How an agent's conversation was found.
const (
	// FoundRecord: from Claude's file for the process.
	FoundRecord = "record"
	// FoundOpenFile: from the conversation file the process holds open.
	FoundOpenFile = "open-file"
	// FoundNewest: the newest conversation for the pane's folder.
	FoundNewest = "newest-in-folder"
	// FoundNone: the conversation is not known.
	FoundNone = "none"
)

// List is what ran in every pane of the tmux server at one moment.
type List struct {
	Version int `json:"version"`
	// Made is when the list was made, in RFC 3339, UTC.
	Made string `json:"made"`
	Host string `json:"host"`
	Home string `json:"home"`
	// ServerStarted is when the tmux server started, in RFC 3339, UTC.
	// Empty when it is not known.
	ServerStarted string `json:"server_started,omitempty"`
	// Panes are in the order tmux lists them: by session, then window,
	// then pane.
	Panes []Pane `json:"panes"`
}

// Pane is one tmux pane.
type Pane struct {
	Session    string `json:"session"`
	WindowID   string `json:"window_id"`
	WindowName string `json:"window_name"`
	// Layout is the window's layout string, as select-layout takes it.
	Layout string `json:"layout,omitempty"`
	PaneID string `json:"pane_id"`
	// AlsoIn names the other sessions that show the pane's window, such
	// as the docket view's session, which links bays' windows into it.
	AlsoIn []string `json:"also_in,omitempty"`
	// Folder is the current folder of the pane's foreground program.
	Folder string `json:"folder"`
	// Dock, Bay and Surface name the pane in bay's record, when it is a
	// pane of a bay. Item is the bay's docket item.
	Dock    string `json:"dock,omitempty"`
	Bay     string `json:"bay,omitempty"`
	Surface string `json:"surface,omitempty"`
	Item    string `json:"item,omitempty"`
	// Agent is the agent program that runs in the pane, if one does.
	Agent *Agent `json:"agent,omitempty"`
}

// Agent is an agent program that runs in a pane, and its conversation.
type Agent struct {
	// Program is the base name of its executable: claude, codex or agy.
	Program string `json:"program"`
	PID     int    `json:"pid"`
	// Login is the folder of the login it runs under: Claude's
	// CLAUDE_CONFIG_DIR, or Codex's CODEX_HOME. Empty for agy, and when
	// it is not known. For a Claude with no per-process file it is read
	// from the process's environment.
	Login string `json:"login,omitempty"`
	// Conversation is the conversation's ID, as the program's resume
	// option takes it. Empty when it is not known.
	Conversation string `json:"conversation,omitempty"`
	// File is the file that holds the conversation.
	File string `json:"file,omitempty"`
	// Folder is the folder the conversation works in, when the program
	// records it.
	Folder string `json:"folder,omitempty"`
	// Status is Claude's word for what the session is doing, such as
	// busy, idle or waiting. Empty for other programs.
	Status string `json:"status,omitempty"`
	// StatusAt is when Status last changed; zero when it is not known.
	StatusAt time.Time `json:"status_at,omitzero"`
	// Working reports that the agent was working on a turn.
	Working bool `json:"working"`
	// Found says how the conversation was found: FoundRecord,
	// FoundOpenFile, FoundNewest or FoundNone.
	Found string `json:"found"`
}

// System is what Build reads from the machine. The real one is
// RealSystem; tests supply fakes.
type System interface {
	Processes() ([]occupant.Process, error)
	// OpenFilesOf lists the paths of the files each process has open.
	OpenFilesOf(pids []int) (map[int][]string, error)
	ReadFile(path string) ([]byte, error)
	// Getenv reads a variable from a process's environment; "" when unset.
	Getenv(pid int, key string) (string, error)
	// Glob is filepath.Glob.
	Glob(pattern string) ([]string, error)
	// ModTime is the file's modification time; zero when it cannot be read.
	ModTime(path string) time.Time
	// NewestCodex is the newest Codex conversation file under root whose
	// folder is cwd, or "".
	NewestCodex(root, cwd string) string
}

// RealSystem reads the live machine.
type RealSystem struct {
	occupant.RealSystem
}

func (RealSystem) Glob(pattern string) ([]string, error) { return filepath.Glob(pattern) }

func (RealSystem) ModTime(path string) time.Time {
	info, err := os.Stat(path)
	if err != nil {
		return time.Time{}
	}
	return info.ModTime()
}

func (RealSystem) NewestCodex(root, cwd string) string {
	return transcript.NewestCodexSession(root, cwd)
}

// Inputs is what a list is made from.
type Inputs struct {
	Sys   System
	Panes []panes.PaneRow
	// Manifest is bay's record, which names the bay of each pane. Nil
	// leaves the panes without a bay.
	Manifest *manifest.Manifest
	Home     string
	Host     string
	Now      time.Time
	// ServerStarted is when the tmux server started; zero when it is not
	// known.
	ServerStarted time.Time
}

// Build makes the list. A pane whose agent's conversation cannot be found
// is still listed, with Found set to FoundNone.
func Build(in Inputs) (*List, error) {
	procs, err := in.Sys.Processes()
	if err != nil {
		return nil, err
	}
	list := &List{Version: Version, Made: in.Now.UTC().Format(time.RFC3339), Host: in.Host, Home: in.Home, Panes: []Pane{}}
	if !in.ServerStarted.IsZero() {
		list.ServerStarted = in.ServerStarted.UTC().Format(time.RFC3339)
	}
	where := panesOfBays(in.Manifest)
	records := claudeRecords(in.Sys, in.Home, procs)

	var withAgent []int // indices into list.Panes
	var opened []int
	started := map[int]time.Time{}
	for _, row := range shownOnce(in.Panes, where) {
		p := Pane{
			Session: row.Group, WindowID: row.TabID, WindowName: row.TabName,
			Layout: row.Arrangement, PaneID: row.PaneID, AlsoIn: row.alsoIn, Folder: row.Folder,
		}
		if w, ok := where[row.PaneID]; ok && w.in(row.PaneRow) {
			p.Dock, p.Bay, p.Surface, p.Item = w.dock, w.bay, w.surface, w.item
		}
		if !row.Dead {
			if proc := occupant.FindProgram(procs, row.PID, Programs); proc != nil {
				a := &Agent{Program: filepath.Base(proc.Comm), PID: proc.PID, Found: FoundNone}
				if a.Program == Claude {
					fromRecord(a, records[proc.PID])
					if a.Login == "" {
						a.Login = claudeLogin(in.Sys, in.Home, proc.PID)
					}
				} else {
					opened = append(opened, proc.PID)
					started[proc.PID] = proc.Start
				}
				p.Agent = a
				withAgent = append(withAgent, len(list.Panes))
			}
		}
		list.Panes = append(list.Panes, p)
	}

	files := map[int][]string{}
	if len(opened) > 0 {
		if files, err = in.Sys.OpenFilesOf(opened); err != nil {
			files = map[int][]string{}
		}
	}
	for _, i := range withAgent {
		p := &list.Panes[i]
		switch p.Agent.Program {
		case Codex:
			fromCodex(in.Sys, p.Agent, files[p.Agent.PID], in.Home, p.Folder, started[p.Agent.PID])
		case Antigravity:
			fromAntigravity(in.Sys, p.Agent, files[p.Agent.PID], in.Home, p.Folder, started[p.Agent.PID])
		}
	}
	return list, nil
}

// shownRow is a pane's row, and the other sessions that show its window.
type shownRow struct {
	panes.PaneRow
	alsoIn []string
}

// shownOnce returns one row for each pane, in the order tmux first lists
// them. tmux lists a window linked into several sessions once for each
// session. A bay's pane keeps the row of its dock's session; another pane
// keeps the first.
func shownOnce(rows []panes.PaneRow, where map[string]bayPane) []shownRow {
	var out []shownRow
	at := map[string]int{}
	for _, r := range rows {
		i, seen := at[r.PaneID]
		if !seen {
			at[r.PaneID] = len(out)
			out = append(out, shownRow{PaneRow: r})
			continue
		}
		if w, ok := where[r.PaneID]; ok && w.in(r) && !w.in(out[i].PaneRow) {
			out[i].alsoIn = append(out[i].alsoIn, out[i].Group)
			out[i].PaneRow = r
			continue
		}
		out[i].alsoIn = append(out[i].alsoIn, r.Group)
	}
	return out
}

// claudeLogin reads the login a Claude process runs under from its
// environment: its CLAUDE_CONFIG_DIR, or ~/.claude when that is unset.
// It is "" when the environment cannot be read.
func claudeLogin(sys System, home string, pid int) string {
	dir, err := sys.Getenv(pid, "CLAUDE_CONFIG_DIR")
	if err != nil {
		return ""
	}
	if dir == "" {
		return filepath.Join(home, ".claude")
	}
	return dir
}

// bayPane names a pane in bay's record. sessionID is the dock's session ID
// in the record.
type bayPane struct{ dock, bay, surface, item, sessionID string }

// in reports whether r is in the tmux session that bay recorded for the
// pane's dock: one with the dock's name and session ID. A new tmux server
// gives its panes the IDs that an earlier server gave, and can have a
// session with the dock's name. A dock with no session ID in the record
// is matched by name.
func (w bayPane) in(r panes.PaneRow) bool {
	return r.Group == w.dock && (w.sessionID == "" || r.GroupID == w.sessionID)
}

// panesOfBays maps each tmux pane ID in bay's record to its bay.
func panesOfBays(m *manifest.Manifest) map[string]bayPane {
	where := map[string]bayPane{}
	if m == nil {
		return where
	}
	for _, d := range m.Docks {
		for _, b := range d.Bays {
			for _, s := range b.Surfaces {
				if s.Tmux != nil && s.Tmux.PaneID != "" {
					where[s.Tmux.PaneID] = bayPane{d.Name, b.ID, s.Name, b.Item, d.SessionID}
				}
			}
		}
	}
	return where
}

// claudeRecord is the part of <login>/sessions/<pid>.json that a list
// uses.
type claudeRecord struct {
	PID       int    `json:"pid"`
	SessionID string `json:"sessionId"`
	Cwd       string `json:"cwd"`
	ProcStart string `json:"procStart"`
	Status    string `json:"status"`
	Kind      string `json:"kind"`
	StatusAt  int64  `json:"statusUpdatedAt"` // in milliseconds

	login string
}

// claudeRecords reads the record of each running Claude process, from
// every login in the home folder, by process ID. A record whose process
// has exited, or whose process ID now belongs to a later process, is left
// out.
func claudeRecords(sys System, home string, procs []occupant.Process) map[int]*claudeRecord {
	starts := make(map[int]time.Time, len(procs))
	for _, p := range procs {
		starts[p.PID] = p.Start
	}
	out := map[int]*claudeRecord{}
	for _, path := range ClaudeRecordPaths(sys, home) {
		rec, err := ReadClaudeRecord(sys, path)
		if err != nil {
			continue
		}
		start, alive := starts[rec.PID]
		if !alive {
			continue
		}
		if rec.ProcStart != "" && !start.IsZero() {
			if t, err := occupant.ParseStart(rec.ProcStart); err == nil && !t.Equal(start) {
				continue
			}
		}
		out[rec.PID] = rec
	}
	return out
}

// ClaudeOf returns the Claude that runs as process pid, as its per-process
// file names it, or nil when there is none.
func ClaudeOf(sys System, home string, pid int) (*Agent, error) {
	procs, err := sys.Processes()
	if err != nil {
		return nil, err
	}
	rec := claudeRecords(sys, home, procs)[pid]
	if rec == nil {
		return nil, nil
	}
	a := &Agent{Program: Claude, PID: pid}
	fromRecord(a, rec)
	return a, nil
}

// ReadClaudeRecord reads one of Claude's per-process files. It is an
// error when the file does not parse, or lacks the process ID or the
// conversation ID.
func ReadClaudeRecord(sys System, path string) (*claudeRecord, error) {
	data, err := sys.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var rec claudeRecord
	if err := json.Unmarshal(data, &rec); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if rec.PID == 0 || rec.SessionID == "" {
		return nil, fmt.Errorf("%s: has no pid or sessionId", path)
	}
	rec.login = filepath.Dir(filepath.Dir(path))
	return &rec, nil
}

// ClaudeRecordPaths lists Claude's per-process files in every login in
// the home folder.
func ClaudeRecordPaths(sys System, home string) []string {
	paths, _ := sys.Glob(filepath.Join(home, ".claude*", "sessions", "*.json"))
	return paths
}

func fromRecord(a *Agent, rec *claudeRecord) {
	if rec == nil {
		return
	}
	a.Login = rec.login
	a.Conversation = rec.SessionID
	a.Folder = rec.Cwd
	a.Status = rec.Status
	if rec.StatusAt > 0 {
		a.StatusAt = time.UnixMilli(rec.StatusAt).UTC()
	}
	a.Working = rec.Status == "busy"
	if rec.Cwd != "" {
		a.File = filepath.Join(rec.login, "projects", transcript.ClaudeDir(rec.Cwd), rec.SessionID+".jsonl")
	}
	a.Found = FoundRecord
}

// uuidAtEnd matches the conversation ID at the end of a Codex
// conversation file's name, rollout-<time>-<id>.jsonl.
var uuidAtEnd = regexp.MustCompile(`([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})\.jsonl$`)

// fromCodex finds a Codex's conversation: the newest conversation file it
// holds open, else the newest conversation for folder under its login,
// changed since the process started. Its login is its CODEX_HOME, else
// ~/.codex.
func fromCodex(sys System, a *Agent, open []string, home, folder string, started time.Time) {
	var candidates []string
	for _, f := range open {
		if strings.Contains(f, string(filepath.Separator)+"sessions"+string(filepath.Separator)) && uuidAtEnd.MatchString(f) {
			candidates = append(candidates, f)
		}
	}
	found := FoundOpenFile
	file := newest(sys, candidates)
	if file == "" && folder != "" {
		found = FoundNewest
		login, _ := sys.Getenv(a.PID, "CODEX_HOME")
		if login == "" {
			login = filepath.Join(home, ".codex")
		}
		file = sys.NewestCodex(filepath.Join(login, "sessions"), folder)
		if file != "" && sys.ModTime(file).Before(started.Truncate(time.Second)) {
			file = ""
		}
	}
	if file == "" {
		return
	}
	a.Found = found
	a.File = file
	a.Conversation = uuidAtEnd.FindStringSubmatch(file)[1]
	if login, _, ok := strings.Cut(file, string(filepath.Separator)+"sessions"+string(filepath.Separator)); ok {
		a.Login = login
	}
}

func fromAntigravity(sys System, a *Agent, open []string, home, folder string, started time.Time) {
	var candidates []string
	for _, f := range open {
		if filepath.Base(filepath.Dir(f)) == "conversations" && strings.HasSuffix(f, ".db") {
			candidates = append(candidates, f)
		}
	}
	found := FoundOpenFile
	file := newest(sys, candidates)
	if file == "" && folder != "" {
		found = FoundNewest
		file = newestAntigravityIn(sys, filepath.Join(home, ".gemini", "antigravity-cli", "conversations"), folder, started)
	}
	if file == "" {
		return
	}
	a.File = file
	a.Conversation = strings.TrimSuffix(filepath.Base(file), ".db")
	a.Found = found
}

// newestAntigravityIn returns the newest agy conversation in dir, changed
// at or after since, whose workspace is folder: its file, or its
// write-ahead file, holds "file://<folder>" followed by a byte that cannot
// continue a path.
func newestAntigravityIn(sys System, dir, folder string, since time.Time) string {
	paths, _ := sys.Glob(filepath.Join(dir, "*.db"))
	changed := func(p string) time.Time {
		t := sys.ModTime(p)
		if w := sys.ModTime(p + "-wal"); w.After(t) {
			t = w
		}
		return t
	}
	var recent []string
	for _, p := range paths {
		if !changed(p).Before(since.Truncate(time.Second)) {
			recent = append(recent, p)
		}
	}
	sort.Slice(recent, func(i, j int) bool { return changed(recent[i]).After(changed(recent[j])) })
	want := []byte("file://" + folder)
	for _, p := range recent {
		for _, f := range []string{p, p + "-wal"} {
			if data, err := sys.ReadFile(f); err == nil && holdsPath(data, want) {
				return p
			}
		}
	}
	return ""
}

// holdsPath reports whether data holds path followed by a byte that cannot
// continue it, or by the end of data.
func holdsPath(data, path []byte) bool {
	for i := 0; ; {
		at := bytes.Index(data[i:], path)
		if at < 0 {
			return false
		}
		end := i + at + len(path)
		if end == len(data) || !continuesPath(data[end]) {
			return true
		}
		i = end
	}
}

func continuesPath(b byte) bool {
	return b == '/' || b == '.' || b == '-' || b == '_' || b == ' ' ||
		('0' <= b && b <= '9') || ('a' <= b && b <= 'z') || ('A' <= b && b <= 'Z') || b >= 0x80
}

// newest returns the most recently modified of paths, or "".
func newest(sys System, paths []string) string {
	best, bestTime := "", time.Time{}
	for _, p := range paths {
		if t := sys.ModTime(p); best == "" || t.After(bestTime) {
			best, bestTime = p, t
		}
	}
	return best
}

// ConversationFiles returns the files that hold the conversations the list
// names, for the programs whose conversations are not kept in a bay's own
// folder: Codex and agy. An agy conversation's write-ahead file, which
// holds its newest steps, is included when it exists.
func (l *List) ConversationFiles(exists func(string) bool) []string {
	var out []string
	for _, p := range l.Panes {
		a := p.Agent
		if a == nil || a.File == "" {
			continue
		}
		switch a.Program {
		case Codex:
			out = append(out, a.File)
		case Antigravity:
			out = append(out, a.File)
			if wal := a.File + "-wal"; exists(wal) {
				out = append(out, wal)
			}
		}
	}
	sort.Strings(out)
	return out
}
