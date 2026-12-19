package engine

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/config"
	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/occupant"
	"github.com/commonfabric/bay/internal/running"
	"github.com/commonfabric/bay/internal/tmux"
)

// carryOnNow is the time the tests run at: before the limit in limitLine
// resets.
var carryOnNow = time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)

// limitLine is Claude's notice of a weekly limit that resets on Dec 18.
const limitLine = `{"message":{"role":"assistant","content":[{"type":"text","text":"You've hit your weekly limit · resets Dec 18 at 2am (UTC)"}]},"type":"assistant","error":"rate_limit","timestamp":"2026-12-15T09:00:00Z"}`

// carryOnBay starts a Claude bay under the default login, a folder of its
// own named main, and records a conversation for its agent pane whose
// last line is last. It returns the engine, the bay, the conversation's
// file and the folder of the login second.
func carryOnBay(t *testing.T, last string) (*Engine, *manifest.Bay, string, string) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	eng, second := accountEngine(t)
	main := t.TempDir()
	eng.Config.Accounts["main"] = config.AccountConfig{Program: "claude", ConfigDir: main}
	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Agent: "claude", Account: "main"})
	if err != nil {
		t.Fatal(err)
	}
	project := filepath.Join(main, "projects", "-repo-b1")
	if err := os.MkdirAll(filepath.Join(project, "conv1", "subagents"), 0o700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(project, "conv1.jsonl")
	body := `{"type":"user","message":{"content":"hello"},"timestamp":"2026-12-15T08:00:00Z"}` + "\n" + last + "\n"
	if err := os.WriteFile(file, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, "conv1", "subagents", "a.jsonl"), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runsIn(t, eng, bay.ID, agentSurface(t, eng, bay.ID).Name, running.Agent{Program: "claude", PID: 700, Login: main, Conversation: "conv1", File: file})
	return eng, bay, file, second
}

// listMadeAt is when the test's list of what runs in each pane was made,
// and claudeStart when its Claude processes started.
var (
	listMadeAt  = time.Unix(6000, 0)
	claudeStart = time.Unix(5000, 0)
)

// runsIn makes the engine's list of what runs in each pane name agent a in
// the pane of the bay's surface name, and its processes show a's process
// in that pane, started at claudeStart.
func runsIn(t *testing.T, eng *Engine, bayID, name string, a running.Agent) {
	t.Helper()
	runs := testRuns[eng]
	if runs == nil {
		runs = map[[2]string]running.Agent{}
		testRuns[eng] = runs
	}
	runs[[2]string{bayID, name}] = a
	eng.Running = func() *running.List {
		m, err := eng.LoadManifest()
		if err != nil {
			t.Fatal(err)
		}
		list := &running.List{Made: listMadeAt.UTC().Format(time.RFC3339)}
		for at, a := range testRuns[eng] {
			if s := m.FindDock("labs").FindBayByID(at[0]).FindSurface(at[1]); s != nil {
				a := a
				list.Panes = append(list.Panes, running.Pane{Dock: "labs", Bay: at[0], Surface: at[1], PaneID: s.Tmux.PaneID, Agent: &a})
			}
		}
		return list
	}
	m, err := eng.LoadManifest()
	if err != nil {
		t.Fatal(err)
	}
	var procs []occupant.Process
	for at, a := range runs {
		if s := m.FindDock("labs").FindBayByID(at[0]).FindSurface(at[1]); s != nil {
			procs = append(procs, claudeIn(t, eng, s.Tmux.PaneID, a.PID, claudeStart)...)
		}
	}
	eng.processes = func() ([]occupant.Process, error) { return procs, nil }
}

// testRuns holds, for each test engine, the agents that runsIn named, by
// bay ID and surface name.
var testRuns = map[*Engine]map[[2]string]running.Agent{}

// claudeIn is the processes of a pane in which Claude runs as pid under
// the pane's shell, started at start.
func claudeIn(t *testing.T, eng *Engine, pane string, pid int, start time.Time) []occupant.Process {
	t.Helper()
	shell, err := eng.Tmux.GetPanePID(pane)
	if err != nil {
		t.Fatal(err)
	}
	return []occupant.Process{
		{PID: shell, PPID: 1, Comm: "zsh"},
		{PID: pid, PPID: shell, Comm: "claude", Start: start},
	}
}

// carry runs SurfaceCarryOn on the bay's pane name, and returns the panes of
// the bay after it.
func carry(t *testing.T, eng *Engine, bayID, name string, change func(*CarryOnOptions)) (*CarryOnResult, *manifest.Bay, error) {
	t.Helper()
	opts := CarryOnOptions{Dock: "labs", Bay: bayID, Surface: name, Now: carryOnNow}
	if change != nil {
		change(&opts)
	}
	res, err := eng.SurfaceCarryOn(opts)
	m, loadErr := eng.LoadManifest()
	if loadErr != nil {
		t.Fatal(loadErr)
	}
	return res, m.FindDock("labs").FindBayByID(bayID), err
}

// setSurface changes the bay's pane name in the manifest.
func setSurface(t *testing.T, eng *Engine, bayID, name string, change func(*manifest.Surface)) {
	t.Helper()
	if err := eng.withManifest(func(m *manifest.Manifest) error {
		change(m.FindDock("labs").FindBayByID(bayID).FindSurface(name))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// A conversation stopped at a usage limit goes on as a copy under the other
// login, in a new pane with the stopped one's name and state. The stopped
// pane and its conversation are left as they were.
func TestSurfaceCarryOn_NewPane(t *testing.T) {
	eng, bay, file, second := carryOnBay(t, limitLine)
	old := agentSurface(t, eng, bay.ID)
	setSurface(t, eng, bay.ID, old.Name, func(s *manifest.Surface) { s.State = "building" })
	from := len(eng.Tmux.(*tmux.Mock).Calls)

	res, after, err := carry(t, eng, bay.ID, old.Name, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Account != "second" || res.Surface != old.Name || res.Stopped != old.Name+"-stopped" {
		t.Errorf("result = %+v", res)
	}
	now, stopped := after.FindSurface(old.Name), after.FindSurface(old.Name+"-stopped")
	if now == nil || stopped == nil || len(after.Surfaces) != len(bay.Surfaces)+1 {
		t.Fatalf("surfaces = %+v", after.Surfaces)
	}
	if stopped.ID != old.ID || stopped.Tmux.PaneID != old.Tmux.PaneID || stopped.Account != "main" || stopped.State != "" {
		t.Errorf("stopped pane = %+v", stopped)
	}
	if now.ID == old.ID || now.Tmux.PaneID == old.Tmux.PaneID || now.Account != "second" || now.State != "building" || now.CarriedAt != carryOnNow.Unix() {
		t.Errorf("new pane = %+v", now)
	}
	if now.Tmux.WindowID != old.Tmux.WindowID || now.Tmux.SplitFrom != old.ID {
		t.Errorf("new pane is not a split of the stopped one: %+v", now.Tmux)
	}
	if got := after.CarriedOnIn(stopped); got == nil || got.ID != now.ID {
		t.Errorf("CarriedOnIn = %+v, want the new pane", got)
	}

	orig, _ := os.ReadFile(file)
	dir := filepath.Join(second, "projects", "-repo-b1")
	if copied, err := os.ReadFile(filepath.Join(dir, "conv1.jsonl")); err != nil || len(orig) == 0 || string(copied) != string(orig) {
		t.Errorf("copy = %q, %v; want %q", copied, err, orig)
	}
	if _, err := os.Stat(filepath.Join(dir, "conv1", "subagents", "a.jsonl")); err != nil {
		t.Errorf("the conversation's folder was not copied: %v", err)
	}
	if env := respawnEnv(t, eng, "hit a usage limit", from); !slices.Contains(env, "CLAUDE_CONFIG_DIR="+second) {
		t.Errorf("agent started with %v", env)
	}
	// The stopped session is ended, after the new one has started, and its
	// pane shows how to resume it.
	var started []string
	for _, c := range eng.Tmux.(*tmux.Mock).Calls[from:] {
		if c.Method != "RespawnPane" {
			continue
		}
		started = append(started, c.Args[0])
		if c.Args[0] == old.Tmux.PaneID {
			if !strings.Contains(c.Args[2], "goes on in another pane") || !strings.Contains(c.Args[2], "--resume conv1") || !strings.Contains(c.Args[2], filepath.Dir(filepath.Dir(filepath.Dir(file)))) {
				t.Errorf("the stopped pane runs %q", c.Args[2])
			}
		} else if !strings.Contains(c.Args[2], "--resume conv1") || !strings.Contains(c.Args[2], "hit a usage limit") {
			t.Errorf("the new pane runs %q", c.Args[2])
		}
	}
	if want := []string{now.Tmux.PaneID, old.Tmux.PaneID}; !slices.Equal(started, want) {
		t.Errorf("panes started = %v, want %v", started, want)
	}

	m, err := eng.LoadManifest()
	if err != nil {
		t.Fatal(err)
	}
	kept := m.FindDock("labs").FindBayByID(bay.ID).FindSurface(res.Stopped)

	// Recovery does not start the stopped session again.
	start, err := eng.startOf("labs", m.FindDock("labs").FindBayByID(bay.ID), kept, kept.Tmux.PaneID, bay.Path, m, func(w string) { t.Error(w) })
	if err != nil || start != nil {
		t.Errorf("recovery starts %+v, %v in the stopped pane", start, err)
	}
}

// A conversation is carried on once, and again after the new pane closes.
func TestSurfaceCarryOn_Once(t *testing.T) {
	eng, bay, file, _ := carryOnBay(t, limitLine)
	name := agentSurface(t, eng, bay.ID).Name
	if _, _, err := carry(t, eng, bay.ID, name, nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := carry(t, eng, bay.ID, name+"-stopped", nil); err == nil || !strings.Contains(err.Error(), "already goes on") {
		t.Fatalf("err = %v, want a refusal", err)
	}
	if err := eng.withManifest(func(m *manifest.Manifest) error {
		return m.FindDock("labs").FindBayByID(bay.ID).RemoveSurface(name)
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := carry(t, eng, bay.ID, name+"-stopped", nil); err == nil || !strings.Contains(err.Error(), "does not name a Claude conversation") {
		t.Fatalf("err = %v, want a refusal while no Claude runs there", err)
	}
	resumed := running.Agent{Program: "claude", PID: 701, Login: filepath.Dir(filepath.Dir(filepath.Dir(file))), Conversation: "conv1", File: file}
	runsIn(t, eng, bay.ID, name+"-stopped", resumed)
	res, _, err := carry(t, eng, bay.ID, name+"-stopped", nil)
	if err != nil {
		t.Fatal(err)
	}
	copied := filepath.Join(res.Login, "projects", "-repo-b1", "conv1.jsonl")
	if kept, _ := filepath.Glob(copied + ".replaced-*"); len(kept) != 1 {
		t.Errorf("earlier copies kept = %v, want one", kept)
	}

	// A copy that went on under the other login is not copied over.
	if err := eng.withManifest(func(m *manifest.Manifest) error {
		return m.FindDock("labs").FindBayByID(bay.ID).RemoveSurface(res.Surface)
	}); err != nil {
		t.Fatal(err)
	}
	runsIn(t, eng, bay.ID, res.Stopped, resumed)
	f, err := os.OpenFile(copied, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	went := `{"type":"user","message":{"content":"later"}}` + "\n"
	if _, err := f.WriteString(went); err != nil {
		t.Fatal(err)
	}
	f.Close()
	before, _ := os.ReadFile(copied)
	panes := len(eng.Tmux.(*tmux.Mock).Calls)
	if _, _, err := carry(t, eng, bay.ID, res.Stopped, nil); err == nil || !strings.Contains(err.Error(), "turns the stopped one lacks") {
		t.Fatalf("err = %v, want a refusal", err)
	}
	if after, _ := os.ReadFile(copied); string(after) != string(before) {
		t.Errorf("the copy that went on was changed to %q", after)
	}
	for _, c := range eng.Tmux.(*tmux.Mock).Calls[panes:] {
		if c.Method == "SplitWindowOf" || c.Method == "SplitWindow" {
			t.Errorf("a pane was opened: %v", c)
		}
	}
}

// The stopped session is ended only when the Claude in its pane is the
// session on record and the pane is still the bay's. Otherwise the
// conversation goes on all the same, and the result says why the stopped
// one was not ended.
func TestSurfaceCarryOn_EndsOnlyTheRecordedSession(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(t *testing.T, eng *Engine, pane string)
		want   string
	}{
		{"another Claude", func(t *testing.T, eng *Engine, pane string) {
			procs := append(claudeIn(t, eng, pane, 701, claudeStart), occupant.Process{PID: 700, PPID: 1, Comm: "claude", Start: claudeStart})
			eng.processes = func() ([]occupant.Process, error) { return procs, nil }
		}, "not the session bay's list names"},
		{"a later start", func(t *testing.T, eng *Engine, pane string) {
			procs := claudeIn(t, eng, pane, 700, listMadeAt.Add(time.Second))
			eng.processes = func() ([]occupant.Process, error) { return procs, nil }
		}, "not the session bay's list names"},
		{"no Claude", func(t *testing.T, eng *Engine, pane string) {
			procs := []occupant.Process{{PID: 700, PPID: 1, Comm: "claude", Start: claudeStart}}
			eng.processes = func() ([]occupant.Process, error) { return procs, nil }
		}, "no Claude runs"},
		{"another bay's pane", func(t *testing.T, eng *Engine, pane string) {
			if err := eng.Tmux.SetPaneOption(pane, tmux.PaneSurfaceOption, "b9/1"); err != nil {
				t.Fatal(err)
			}
			if err := eng.Tmux.(*tmux.Mock).SetSessionOption("labs", tmux.SessionIDOption, "other"); err != nil {
				t.Fatal(err)
			}
		}, "not the bay's"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			eng, bay, _, _ := carryOnBay(t, limitLine)
			old := agentSurface(t, eng, bay.ID)
			tc.change(t, eng, old.Tmux.PaneID)
			from := len(eng.Tmux.(*tmux.Mock).Calls)
			res, after, err := carry(t, eng, bay.ID, old.Name, nil)
			if err != nil {
				t.Fatal(err)
			}
			if res.EndErr == nil || !strings.Contains(res.EndErr.Error(), tc.want) {
				t.Errorf("EndErr = %v, want %q", res.EndErr, tc.want)
			}
			if after.FindSurface(old.Name) == nil || after.FindSurface(old.Name+"-stopped") == nil {
				t.Errorf("surfaces = %+v", after.Surfaces)
			}
			for _, c := range eng.Tmux.(*tmux.Mock).Calls[from:] {
				if (c.Method == "RespawnPane" || c.Method == "KillPane") && c.Args[0] == old.Tmux.PaneID {
					t.Errorf("%s ran in the stopped pane", c.Method)
				}
			}
		})
	}
}

// Recovery does not resume, in a pane that took a conversation over, what
// a list made before the hand-over names for the pane's name: that was
// the stopped pane's conversation.
func TestStartOf_CarriedOnPane(t *testing.T) {
	eng, _ := accountEngine(t)
	t.Setenv("HOME", t.TempDir())
	agent := "claude"
	s := &manifest.Surface{Name: "agent", Type: manifest.SurfaceTypeAgent, Agent: &agent, Account: "second", CarriedAt: 2000}
	bay := &manifest.Bay{ID: "b1", Item: "it"}
	m, err := eng.LoadManifest()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		made int64
		want string
	}{
		{"list from before", 1999, ""},
		{"list from after", 2100, "x2"},
	} {
		eng.RecoverFrom = &running.List{Made: time.Unix(tc.made, 0).UTC().Format(time.RFC3339), Panes: []running.Pane{
			{Dock: "labs", Bay: "b1", Surface: "agent", Agent: &running.Agent{Program: "claude", Login: "/b", Conversation: map[int64]string{1999: "x1", 2100: "x2"}[tc.made]}},
		}}
		var warned []string
		start, err := eng.startOf("labs", bay, s, "%9", "/w", m, func(w string) { warned = append(warned, w) })
		if err != nil {
			t.Fatal(err)
		}
		if start.Conversation != tc.want {
			t.Errorf("%s: resumes %q (%s), want %q", tc.name, start.Conversation, start.From, tc.want)
		}
		if tc.want == "" && (start.From != FromLatest || !strings.Contains(start.Command, "--continue") || len(warned) != 1 || !strings.Contains(warned[0], "newest conversation")) {
			t.Errorf("%s: start %+v, warnings %q; want the login's newest conversation, with a warning", tc.name, start, warned)
		}
		if tc.want != "" && len(warned) != 0 {
			t.Errorf("%s: warnings %q", tc.name, warned)
		}
	}

	// The stopped pane starts nothing while its conversation goes on, and
	// the list names no other one in it.
	stopped := manifest.Surface{ID: 1, Name: "agent-stopped", Type: manifest.SurfaceTypeAgent, Agent: &agent, CarriedOn: &manifest.CarriedOn{Conversation: "x1", Surface: 2}}
	withNew := &manifest.Bay{ID: "b1", Surfaces: []manifest.Surface{stopped, {ID: 2, Name: "agent", Type: manifest.SurfaceTypeAgent, Agent: &agent}}}
	for conv, want := range map[string]bool{"": false, "x1": false, "x9": true} {
		eng.RecoverFrom = &running.List{Made: time.Unix(2100, 0).UTC().Format(time.RFC3339)}
		if conv != "" {
			eng.RecoverFrom.Panes = []running.Pane{{Dock: "labs", Bay: "b1", Surface: "agent-stopped", Agent: &running.Agent{Program: "claude", Login: "/a", Conversation: conv}}}
		}
		start, err := eng.startOf("labs", withNew, &withNew.Surfaces[0], "%8", "/w", m, func(string) {})
		if err != nil || (start != nil) != want {
			t.Errorf("stopped pane running %q: start %+v, %v; want a start: %v", conv, start, err, want)
		}
	}
}

// A login whose session stopped at its limit and was carried on, so that
// no Claude runs under it, is not chosen again while the limit holds.
func TestSurfaceCarryOn_NotBackToAStoppedLogin(t *testing.T) {
	eng, bay, _, second := carryOnBay(t, limitLine)
	name := agentSurface(t, eng, bay.ID).Name
	res, _, err := carry(t, eng, bay.ID, name, nil)
	if err != nil || res.Account != "second" {
		t.Fatalf("first carry-on = %+v, %v", res, err)
	}
	copied := filepath.Join(second, "projects", "-repo-b1", "conv1.jsonl")
	f, err := os.OpenFile(copied, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	later := strings.Replace(limitLine, "2026-12-15T09:00:00Z", "2026-12-15T11:00:00Z", 1)
	if _, err := f.WriteString(later + "\n"); err != nil {
		t.Fatal(err)
	}
	f.Close()
	runsIn(t, eng, bay.ID, name, running.Agent{Program: "claude", PID: 900, Login: second, Conversation: "conv1", File: copied})
	_, _, err = carry(t, eng, bay.ID, name, func(o *CarryOnOptions) { o.Now = carryOnNow.Add(2 * time.Hour) })
	if err == nil || !strings.Contains(err.Error(), "at a usage limit too: login main") {
		t.Errorf("err = %v, want login main refused as at its limit", err)
	}
}

// A conversation that is not stopped at a limit in force is refused before
// anything is copied or opened.
func TestSurfaceCarryOn_NotStopped(t *testing.T) {
	done := `{"type":"assistant","message":{"content":[{"type":"text","text":"done"}]},"timestamp":"2026-12-15T09:00:00Z"}`
	for _, tc := range []struct {
		name, last string
		now        time.Time
	}{
		{"finished turn", done, carryOnNow},
		{"limit has reset", limitLine, carryOnNow.AddDate(0, 0, 5)},
		{"another rate limit", `{"message":{"role":"assistant","content":[{"type":"text","text":"API Error: 429 rate limited"}]},"type":"assistant","error":"rate_limit","timestamp":"2026-12-15T09:00:00Z"}`, carryOnNow},
	} {
		t.Run(tc.name, func(t *testing.T) {
			eng, bay, _, second := carryOnBay(t, tc.last)
			name := agentSurface(t, eng, bay.ID).Name
			at := func(o *CarryOnOptions) { o.Now = tc.now }
			_, after, err := carry(t, eng, bay.ID, name, at)
			if err == nil || !strings.Contains(err.Error(), "not stopped at a usage limit") {
				t.Fatalf("err = %v, want a refusal", err)
			}
			if len(after.Surfaces) != len(bay.Surfaces) {
				t.Errorf("a refused carry-on opened a pane")
			}
			if _, err := os.Stat(filepath.Join(second, "projects")); !os.IsNotExist(err) {
				t.Errorf("a refused carry-on copied the conversation")
			}
			if _, _, err := carry(t, eng, bay.ID, name, func(o *CarryOnOptions) { at(o); o.Force = true }); err != nil {
				t.Errorf("--force: %v", err)
			}
		})
	}
}

// A login that another pane shows to be at a limit is not chosen, but can be
// asked for. The login the conversation ran under is never used.
func TestSurfaceCarryOn_Login(t *testing.T) {
	eng, bay, file, second := carryOnBay(t, limitLine)
	name := agentSurface(t, eng, bay.ID).Name
	other, err := eng.BayNew(BayNewOptions{Dock: "labs", Agent: "claude", Account: "second"})
	if err != nil {
		t.Fatal(err)
	}
	runsIn(t, eng, other.ID, agentSurface(t, eng, other.ID).Name, running.Agent{Program: "claude", PID: 800, Login: second, Conversation: "conv2", File: file})
	if _, _, err := carry(t, eng, bay.ID, name, nil); err == nil || !strings.Contains(err.Error(), "at a usage limit too: login second") {
		t.Errorf("err = %v, want no login left", err)
	}
	if _, _, err := carry(t, eng, bay.ID, name, func(o *CarryOnOptions) { o.Account = "main" }); err == nil || !strings.Contains(err.Error(), "already runs under") {
		t.Errorf("err = %v, want the current login refused", err)
	}

	third := t.TempDir()
	eng.Config.Accounts["third"] = config.AccountConfig{Program: "claude", ConfigDir: third}
	res, _, err := carry(t, eng, bay.ID, name, nil)
	if err != nil || res.Account != "third" {
		t.Fatalf("carry-on = %+v, %v; want login third", res, err)
	}

	// The copy ends with the notice about the earlier login, which says
	// nothing about the login it is under now.
	runsIn(t, eng, bay.ID, name, running.Agent{Program: "claude", PID: 900, Login: third, Conversation: "conv1", File: file})
	m, err := eng.LoadManifest()
	if err != nil {
		t.Fatal(err)
	}
	if limited := limitedLogins(m, eng.runningNow(), carryOnNow); limited[third] || !limited[second] {
		t.Errorf("limited logins = %v, want second and not third", limited)
	}
}
