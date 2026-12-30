package running

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/occupant"
	"github.com/commonfabric/bay/internal/panes"
)

const home = "/home/u"

var t0 = time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)

type fakeSys struct {
	procs   []occupant.Process
	files   map[string]string
	mtimes  map[string]time.Time
	open    map[int][]string
	openErr error
	codex   map[string]string // cwd, or root and cwd joined by "|", -> newest conversation file
	env     map[int]map[string]string
}

func (f *fakeSys) Getenv(pid int, key string) (string, error) {
	vars, ok := f.env[pid]
	if !ok {
		return "", errors.New("no such process")
	}
	return vars[key], nil
}

func (f *fakeSys) Processes() ([]occupant.Process, error) { return f.procs, nil }

func (f *fakeSys) OpenFilesOf(pids []int) (map[int][]string, error) {
	if f.openErr != nil {
		return nil, f.openErr
	}
	out := map[int][]string{}
	for _, p := range pids {
		if files, ok := f.open[p]; ok {
			out[p] = files
		}
	}
	return out, nil
}

func (f *fakeSys) ReadFile(path string) ([]byte, error) {
	s, ok := f.files[path]
	if !ok {
		return nil, os.ErrNotExist
	}
	return []byte(s), nil
}

func (f *fakeSys) Glob(pattern string) ([]string, error) {
	var out []string
	for p := range f.files {
		if ok, _ := filepath.Match(pattern, p); ok {
			out = append(out, p)
		}
	}
	return out, nil
}

func (f *fakeSys) ModTime(path string) time.Time { return f.mtimes[path] }

func (f *fakeSys) NewestCodex(root, cwd string) string {
	if file, ok := f.codex[root+"|"+cwd]; ok {
		return file
	}
	if root != filepath.Join(home, ".codex", "sessions") {
		return ""
	}
	return f.codex[cwd]
}

func proc(pid, ppid int, comm string, start time.Time) occupant.Process {
	return occupant.Process{PID: pid, PPID: ppid, Comm: comm, Start: start}
}

// claudeFile is Claude's per-process file for a process started at start.
func claudeFile(pid int, id, cwd, status string, start time.Time) string {
	return fmt.Sprintf(`{"pid":%d,"sessionId":%q,"cwd":%q,"procStart":%q,"status":%q,"statusUpdatedAt":%d,"kind":"interactive"}`,
		pid, id, cwd, start.Format("Mon Jan 2 15:04:05 2006"), status, start.Add(time.Minute).UnixMilli())
}

func row(session, window, pane string, pid int, folder string) panes.PaneRow {
	return panes.PaneRow{Group: session, TabID: window, TabName: "w" + window, Arrangement: "L" + window, PaneID: pane, PID: pid, Folder: folder}
}

func TestBuild(t *testing.T) {
	codexOld := home + "/.codex/sessions/2026/10/15/rollout-2026-10-15T22-48-05-01a14340-d743-72d0-b9c5-6c89d138d079.jsonl"
	codexNew := home + "/.codex/sessions/2026/12/11/rollout-2026-12-11T11-18-04-01a2668a-87e1-70c1-a9f6-c86060800838.jsonl"
	codexIdle := home + "/.codex/sessions/2026/12/01/rollout-2026-12-01T09-00-00-11111111-2222-3333-4444-555555555555.jsonl"
	agyDB := home + "/.gemini/antigravity-cli/conversations/1fab985b-a3d9-4df5-a791-8582a97cc804.db"
	sys := &fakeSys{
		procs: []occupant.Process{
			// %1: Claude started by bay in an agent pane.
			proc(100, 1, "claude", t0),
			// %2: a shell running Claude under the second login.
			proc(200, 1, "-zsh", t0), proc(201, 200, "claude", t0.Add(time.Minute)),
			// %3: a Claude whose per-process file is an earlier process's.
			proc(300, 1, "claude", t0.Add(2*time.Minute)),
			// %4: Codex holding two conversation files open.
			proc(400, 1, "zsh", t0), proc(401, 400, "codex", t0),
			// %5: Codex holding none open.
			proc(500, 1, "codex", t0),
			// %6: agy.
			proc(600, 1, "agy", t0),
			// %7: a shell, no agent.
			proc(700, 1, "zsh", t0),
			// %8: Claude running claude -p for a tool.
			proc(800, 1, "claude", t0), proc(801, 800, "zsh", t0), proc(802, 801, "claude", t0.Add(time.Hour)),
		},
		files: map[string]string{
			home + "/.claude/sessions/100.json":  claudeFile(100, "aaaa", "/w/b1", "busy", t0),
			home + "/.claude2/sessions/201.json": claudeFile(201, "bbbb", "/w/b2", "idle", t0.Add(time.Minute)),
			home + "/.claude/sessions/300.json":  claudeFile(300, "stale", "/w/b3", "idle", t0),
			home + "/.claude/sessions/800.json":  claudeFile(800, "hhhh", "/w/b8", "idle", t0),
			home + "/.claude/sessions/802.json":  claudeFile(802, "inner", "/w/b8", "busy", t0.Add(time.Hour)),
			home + "/.claude/sessions/999.json":  claudeFile(999, "gone", "/w/gone", "idle", t0),
		},
		mtimes: map[string]time.Time{codexOld: t0.Add(-time.Hour), codexNew: t0, agyDB: t0, codexIdle: t0.Add(time.Hour)},
		open: map[int][]string{
			401: {"/usr/lib/libc.dylib", codexOld, codexNew},
			500: {"/usr/lib/libc.dylib"},
			600: {agyDB, agyDB + "-shm", agyDB + "-wal", home + "/.gemini/antigravity-cli/conversation_summaries.db"},
		},
		codex: map[string]string{"/w/b5": codexIdle},
		env:   map[int]map[string]string{300: {"CLAUDE_CONFIG_DIR": home + "/.claude-trial"}},
	}
	m := manifest.New()
	m.Docks = []manifest.Dock{{Name: "loom", Bays: []manifest.Bay{
		{ID: "b1", Item: "item-one", Surfaces: []manifest.Surface{{Name: "agent", Tmux: &manifest.TmuxAttrs{PaneID: "%1"}}}},
		{ID: "b2", Surfaces: []manifest.Surface{{Name: "shell", Tmux: &manifest.TmuxAttrs{PaneID: "%2"}}}},
	}}}
	dead := row("loom", "@9", "%9", 900, "/w/b9")
	dead.Dead = true
	list, err := Build(Inputs{
		Sys: sys, Manifest: m, Home: home, Host: "h", Now: t0,
		Panes: []panes.PaneRow{
			row("loom", "@1", "%1", 100, "/w/b1"), row("loom", "@2", "%2", 200, "/w/b2"),
			row("loom", "@3", "%3", 300, "/w/b3"), row("loom", "@4", "%4", 400, "/w/b4"),
			row("loom", "@5", "%5", 500, "/w/b5"), row("labs", "@6", "%6", 600, "/w/b6"),
			row("labs", "@7", "%7", 700, "/w/b7"), row("labs", "@8", "%8", 800, "/w/b8"), dead,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if list.Version != Version || list.Made != "2026-12-16T10:00:00Z" || list.Home != home || len(list.Panes) != 9 {
		t.Fatalf("list header or length: %+v", list)
	}
	byPane := map[string]Pane{}
	for _, p := range list.Panes {
		byPane[p.PaneID] = p
	}

	p1 := byPane["%1"]
	if p1.Dock != "loom" || p1.Bay != "b1" || p1.Surface != "agent" || p1.Item != "item-one" || p1.Layout != "L@1" {
		t.Errorf("%%1's place: %+v", p1)
	}
	want1 := Agent{Program: "claude", PID: 100, Login: home + "/.claude", Conversation: "aaaa", Folder: "/w/b1",
		File: home + "/.claude/projects/-w-b1/aaaa.jsonl", Status: "busy", StatusAt: t0.Add(time.Minute), Working: true, Found: FoundRecord}
	if *p1.Agent != want1 {
		t.Errorf("%%1's agent:\n got %+v\nwant %+v", *p1.Agent, want1)
	}

	if a := byPane["%2"].Agent; a == nil || a.PID != 201 || a.Login != home+"/.claude2" || a.Conversation != "bbbb" || a.Working {
		t.Errorf("%%2's agent, Claude from a shell under the second login: %+v", a)
	}
	if a := byPane["%3"].Agent; a == nil || a.Conversation != "" || a.Found != FoundNone || a.Login != home+"/.claude-trial" {
		t.Errorf("%%3's agent, whose file is an earlier process's: %+v", a)
	}
	if a := byPane["%4"].Agent; a == nil || a.Program != "codex" || a.File != codexNew ||
		a.Conversation != "01a2668a-87e1-70c1-a9f6-c86060800838" || a.Login != home+"/.codex" || a.Found != FoundOpenFile {
		t.Errorf("%%4's agent, Codex with two files open: %+v", a)
	}
	if a := byPane["%5"].Agent; a == nil || a.File != codexIdle || a.Conversation != "11111111-2222-3333-4444-555555555555" || a.Found != FoundNewest {
		t.Errorf("%%5's agent, Codex with none open: %+v", a)
	}
	if a := byPane["%6"].Agent; a == nil || a.Program != "agy" || a.File != agyDB ||
		a.Conversation != "1fab985b-a3d9-4df5-a791-8582a97cc804" || a.Login != "" || a.Found != FoundOpenFile {
		t.Errorf("%%6's agent, agy: %+v", a)
	}
	if a := byPane["%7"].Agent; a != nil {
		t.Errorf("%%7 runs no agent, got %+v", a)
	}
	if a := byPane["%8"].Agent; a == nil || a.PID != 800 || a.Conversation != "hhhh" {
		t.Errorf("%%8's agent is the outer Claude, not its claude -p: %+v", a)
	}
	if a := byPane["%9"].Agent; a != nil {
		t.Errorf("a dead pane runs no agent, got %+v", a)
	}

	exists := func(p string) bool { return strings.HasSuffix(p, "-wal") }
	files := list.ConversationFiles(exists)
	want := []string{codexIdle, codexNew, agyDB, agyDB + "-wal"}
	slices.Sort(want)
	if !slices.Equal(files, want) {
		t.Errorf("ConversationFiles:\n got %v\nwant %v", files, want)
	}
}

// TestBuild_OpenFilesFail lists the agents even when their open files
// cannot be read.
func TestBuild_OpenFilesFail(t *testing.T) {
	sys := &fakeSys{procs: []occupant.Process{proc(600, 1, "agy", t0)}, openErr: errors.New("lsof failed")}
	list, err := Build(Inputs{Sys: sys, Home: home, Now: t0, Panes: []panes.PaneRow{row("s", "@1", "%1", 600, "/w")}})
	if err != nil {
		t.Fatal(err)
	}
	if a := list.Panes[0].Agent; a == nil || a.Program != "agy" || a.Found != FoundNone {
		t.Errorf("agent: %+v", a)
	}
}

func TestReadClaudeRecord(t *testing.T) {
	sys := &fakeSys{files: map[string]string{
		"/h/.claude/sessions/1.json": `{"pid":1,"sessionId":"x"}`,
		"/h/.claude/sessions/2.json": `{"pid":2}`,
		"/h/.claude/sessions/3.json": `not json`,
	}}
	if rec, err := ReadClaudeRecord(sys, "/h/.claude/sessions/1.json"); err != nil || rec.login != "/h/.claude" {
		t.Errorf("a whole record: %+v, %v", rec, err)
	}
	for _, p := range []string{"/h/.claude/sessions/2.json", "/h/.claude/sessions/3.json", "/h/.claude/sessions/4.json"} {
		if _, err := ReadClaudeRecord(sys, p); err == nil {
			t.Errorf("%s: want an error", p)
		}
	}
}

// TestBuild_LinkedWindow lists a pane once when its window is linked into
// several sessions, under its dock's session.
func TestBuild_LinkedWindow(t *testing.T) {
	sys := &fakeSys{procs: []occupant.Process{proc(100, 1, "zsh", t0), proc(200, 1, "zsh", t0)}}
	m := manifest.New()
	m.Docks = []manifest.Dock{{Name: "bay", Bays: []manifest.Bay{
		{ID: "b9", Surfaces: []manifest.Surface{{Name: "agent", Tmux: &manifest.TmuxAttrs{PaneID: "%9"}}}},
	}}}
	list, err := Build(Inputs{Sys: sys, Manifest: m, Home: home, Now: t0, Panes: []panes.PaneRow{
		row("_docket-item", "@9", "%9", 100, "/w/b9"),
		row("_view", "@2", "%2", 200, "/w"),
		row("bay", "@9", "%9", 100, "/w/b9"),
		row("_other", "@2", "%2", 200, "/w"),
	}})
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Panes) != 2 {
		t.Fatalf("panes: %+v", list.Panes)
	}
	if p := list.Panes[0]; p.PaneID != "%9" || p.Session != "bay" || !slices.Equal(p.AlsoIn, []string{"_docket-item"}) || p.Bay != "b9" {
		t.Errorf("the bay's pane: %+v", p)
	}
	if p := list.Panes[1]; p.PaneID != "%2" || p.Session != "_view" || !slices.Equal(p.AlsoIn, []string{"_other"}) {
		t.Errorf("another pane: %+v", p)
	}
}

// A pane of a new tmux server that has the ID of a bay's pane, but is
// not in the bay's dock session, is not the bay's.
func TestBuild_PaneIDOfAnEarlierServer(t *testing.T) {
	sys := &fakeSys{procs: []occupant.Process{proc(100, 1, "zsh", t0)}}
	m := manifest.New()
	m.Docks = []manifest.Dock{{Name: "bay", Bays: []manifest.Bay{
		{ID: "b9", Surfaces: []manifest.Surface{{Name: "agent", Tmux: &manifest.TmuxAttrs{PaneID: "%1"}}}},
	}}}
	list, err := Build(Inputs{Sys: sys, Manifest: m, Home: home, Now: t0, Panes: []panes.PaneRow{
		row("0", "@1", "%1", 100, "/w"),
	}})
	if err != nil {
		t.Fatal(err)
	}
	if p := list.Panes[0]; p.Bay != "" || list.NamesBays() {
		t.Errorf("the new server's pane is named as the bay's: %+v", p)
	}
}

// TestBuild_SessionOfAnEarlierServer: a session with the dock's name holds
// the bay's pane only when it has the session ID that bay recorded.
func TestBuild_SessionOfAnEarlierServer(t *testing.T) {
	for _, c := range []struct {
		name, recorded, live string
		want                 bool
	}{
		{"the same session", "id-1", "id-1", true},
		{"a session bay tagged again", "id-1", "id-2", false},
		{"a session bay did not make", "id-1", "", false},
		{"a dock with no recorded ID", "", "id-2", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			sys := &fakeSys{procs: []occupant.Process{proc(100, 1, "zsh", t0)}}
			m := manifest.New()
			m.Docks = []manifest.Dock{{Name: "bay", SessionID: c.recorded, Bays: []manifest.Bay{
				{ID: "b9", Surfaces: []manifest.Surface{{Name: "agent", Tmux: &manifest.TmuxAttrs{PaneID: "%1"}}}},
			}}}
			r := row("bay", "@1", "%1", 100, "/w")
			r.GroupID = c.live
			list, err := Build(Inputs{Sys: sys, Manifest: m, Home: home, Now: t0, Panes: []panes.PaneRow{r}})
			if err != nil {
				t.Fatal(err)
			}
			if got := list.NamesBays(); got != c.want {
				t.Errorf("named as the bay's: %v, want %v: %+v", got, c.want, list.Panes[0])
			}
		})
	}
}

// TestBuild_AntigravityIdle finds an agy conversation that the process
// does not hold open by its workspace folder, among the conversations
// changed since the process started.
func TestBuild_AntigravityIdle(t *testing.T) {
	dir := home + "/.gemini/antigravity-cli/conversations/"
	mine, other, older, prefix := dir+"aaaa.db", dir+"bbbb.db", dir+"cccc.db", dir+"dddd.db"
	sys := &fakeSys{
		procs: []occupant.Process{proc(600, 1, "agy", t0)},
		files: map[string]string{
			mine:            "x\x12/file:///w/b1150\x1a\x02main",
			other:           "x\x12/file:///w/b11\x1a",
			older:           "x\x12/file:///w/b1150\x1a",
			prefix + "-wal": "x\x12/file:///w/b1150/sub\x1a",
			prefix:          "",
		},
		mtimes: map[string]time.Time{
			mine: t0.Add(time.Minute), other: t0.Add(2 * time.Minute),
			older: t0.Add(-time.Hour), prefix: t0, prefix + "-wal": t0.Add(3 * time.Minute),
		},
		open: map[int][]string{600: {dir}},
	}
	list, err := Build(Inputs{Sys: sys, Home: home, Now: t0, Panes: []panes.PaneRow{row("s", "@1", "%1", 600, "/w/b1150")}})
	if err != nil {
		t.Fatal(err)
	}
	if a := list.Panes[0].Agent; a == nil || a.File != mine || a.Conversation != "aaaa" || a.Found != FoundNewest {
		t.Errorf("agent: %+v", a)
	}
}

func TestHoldsPath(t *testing.T) {
	for _, c := range []struct {
		data string
		want bool
	}{
		{"file:///w/b1", true},
		{"..file:///w/b1\x1a..", true},
		{"file:///w/b12 file:///w/b1\"", true},
		{"file:///w/b12", false},
		{"file:///w/b1/x", false},
		{"file:///w/b1.x", false},
	} {
		if got := holdsPath([]byte(c.data), []byte("file:///w/b1")); got != c.want {
			t.Errorf("%q: got %v, want %v", c.data, got, c.want)
		}
	}
}

// A Codex with no conversation open gets the newest one for its folder
// under its own CODEX_HOME, and only one changed since it started.
func TestBuild_CodexFallback(t *testing.T) {
	second := home + "/.codex2/sessions/2026/12/16/rollout-2026-12-16T10-30-00-22222222-2222-3333-4444-555555555555.jsonl"
	old := home + "/.codex/sessions/2026/12/01/rollout-2026-12-01T09-00-00-33333333-2222-3333-4444-555555555555.jsonl"
	sys := &fakeSys{
		procs: []occupant.Process{proc(500, 1, "codex", t0), proc(600, 1, "codex", t0)},
		open:  map[int][]string{},
		codex: map[string]string{
			home + "/.codex2/sessions|/w/b5": second,
			"/w/b6":                          old,
		},
		mtimes: map[string]time.Time{second: t0.Add(30 * time.Minute), old: t0.Add(-time.Hour)},
		env:    map[int]map[string]string{500: {"CODEX_HOME": home + "/.codex2"}, 600: {}},
	}
	list, err := Build(Inputs{Sys: sys, Panes: []panes.PaneRow{row("s", "@1", "%5", 500, "/w/b5"), row("s", "@1", "%6", 600, "/w/b6")}, Home: home, Now: t0.Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	a := list.Panes[0].Agent
	if a.File != second || a.Login != home+"/.codex2" || a.Conversation != "22222222-2222-3333-4444-555555555555" || a.Found != FoundNewest {
		t.Errorf("Codex under CODEX_HOME: %+v", a)
	}
	if a := list.Panes[1].Agent; a.File != "" || a.Found != FoundNone {
		t.Errorf("Codex whose newest conversation is older than it: %+v", a)
	}
}
