package engine

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/config"
	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/occupant"
	"github.com/commonfabric/bay/internal/quota"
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
	eng.carryWait = startWait{limit: 100 * time.Millisecond, settle: 5 * time.Millisecond, every: time.Millisecond}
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
// in that pane, started at claudeStart. A pane that takes a conversation
// over and that no call named runs a Claude too.
func runsIn(t *testing.T, eng *Engine, bayID, name string, a running.Agent) {
	t.Helper()
	runs := testRuns[eng]
	if runs == nil {
		runs = map[[2]string]running.Agent{}
		testRuns[eng] = runs
	}
	runs[[2]string{bayID, name}] = a
	eng.RunningFresh = func() *running.List {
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
	eng.processes = withCarried(t, eng, procs)
}

// withCarried reads procs, and a Claude in each pane that took a
// conversation over and that runsIn did not name.
func withCarried(t *testing.T, eng *Engine, procs []occupant.Process) func() ([]occupant.Process, error) {
	return func() ([]occupant.Process, error) {
		m, err := eng.LoadManifest()
		if err != nil {
			return nil, err
		}
		all := slices.Clone(procs)
		for _, b := range m.FindDock("labs").Bays {
			for _, s := range b.Surfaces {
				shell, err := eng.Tmux.GetPanePID(s.Tmux.PaneID)
				known := slices.ContainsFunc(procs, func(p occupant.Process) bool { return p.PID == shell })
				if s.CarriedAt != 0 && err == nil && !known {
					all = append(all, claudeIn(t, eng, s.Tmux.PaneID, 100000+shell, carryOnNow)...)
				}
			}
		}
		return all, nil
	}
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

// answerLine is an answer of Claude's, written after carryOnNow.
const answerLine = `{"type":"assistant","message":{"content":[{"type":"text","text":"going on"}]},"timestamp":"2026-12-15T10:05:00Z"}`

// takesOver makes the Claude in each pane that took a conversation over
// hold the copy under login, with lines added.
func takesOver(t *testing.T, eng *Engine, login string, lines ...string) {
	t.Helper()
	dir := filepath.Join(login, "projects", "-repo-b1")
	data, err := os.ReadFile(filepath.Join(dir, "conv1.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "conv1-new.jsonl")
	if err := os.WriteFile(file, append(data, strings.Join(append(lines, ""), "\n")...), 0o600); err != nil {
		t.Fatal(err)
	}
	eng.claudeAgent = func(pid int) (*running.Agent, error) {
		if pid < 100000 {
			t.Errorf("asked for the conversation of process %d, which is not in the new pane", pid)
		}
		return &running.Agent{Program: "claude", PID: pid, Login: login, Conversation: "conv1-new", File: file}, nil
	}
}

// finish runs FinishCarryOns and returns the bay after it.
func finish(t *testing.T, eng *Engine, bayID string) (*manifest.Bay, error) {
	t.Helper()
	err := eng.FinishCarryOns()
	m, loadErr := eng.LoadManifest()
	if loadErr != nil {
		t.Fatal(loadErr)
	}
	return m.FindDock("labs").FindBayByID(bayID), err
}

// killed records the targets of the mock's kills.
func killed(eng *Engine) *[]string {
	var kills []string
	eng.Tmux.(*tmux.Mock).OnKill = func(_, target string) { kills = append(kills, target) }
	return &kills
}

// A conversation stopped at a usage limit goes on as a copy under the other
// login, in a new pane with the stopped one's name and state. The stopped
// pane stays until Claude has answered in the new one, and is closed then.
// Its conversation is unchanged, and the bay keeps it.
func TestSurfaceCarryOn_NewPane(t *testing.T) {
	eng, bay, file, second := carryOnBay(t, limitLine)
	old := agentSurface(t, eng, bay.ID)
	setSurface(t, eng, bay.ID, old.Name, func(s *manifest.Surface) { s.State, s.Lead = "building", "neon-astra" })
	mock := eng.Tmux.(*tmux.Mock)
	from := len(mock.Calls)
	orig, _ := os.ReadFile(file)
	kills := killed(eng)

	res, after, err := carry(t, eng, bay.ID, old.Name, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Account != "second" || res.Surface != old.Name || res.Stopped != old.Name+"-stopped" || res.StartErr != nil {
		t.Errorf("result = %+v", res)
	}
	now, stopped := after.FindSurface(old.Name), after.FindSurface(old.Name+"-stopped")
	if now == nil || stopped == nil || len(after.Surfaces) != len(bay.Surfaces)+1 {
		t.Fatalf("surfaces = %+v", after.Surfaces)
	}
	if stopped.ID != old.ID || stopped.Tmux.PaneID != old.Tmux.PaneID || stopped.Account != "main" || stopped.State != "" {
		t.Errorf("stopped pane = %+v", stopped)
	}
	if now.ID == old.ID || now.Tmux.PaneID == old.Tmux.PaneID || now.Account != "second" || now.State != "building" || now.Lead != "neon-astra" || now.CarriedAt != carryOnNow.Unix() {
		t.Errorf("new pane = %+v", now)
	}
	if now.Tmux.WindowID != old.Tmux.WindowID || now.Tmux.SplitFrom != old.ID {
		t.Errorf("new pane is not a split of the stopped one: %+v", now.Tmux)
	}
	main := filepath.Dir(filepath.Dir(filepath.Dir(file)))
	if len(after.Left) != 1 {
		t.Fatalf("the bay keeps %+v, want one conversation", after.Left)
	}
	if l := after.Left[0]; l.ID != "conv1" || l.Login != main || l.File != file || l.LeftAt != carryOnNow.Unix() ||
		!strings.HasPrefix(l.Resume, "cd '"+bay.Path+"' && ") || !strings.Contains(l.Resume, "CLAUDE_CONFIG_DIR='"+main+"'") || !strings.Contains(l.Resume, "--resume conv1") {
		t.Errorf("the bay keeps %+v", l)
	}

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
	for _, c := range mock.Calls[from:] {
		if c.Method == "RespawnPane" && (c.Args[0] != now.Tmux.PaneID || !strings.Contains(c.Args[2], "--resume conv1")) {
			t.Errorf("pane %s runs %q", c.Args[0], c.Args[2])
		}
	}

	// Recovery does not start the stopped session again.
	m, err := eng.LoadManifest()
	if err != nil {
		t.Fatal(err)
	}
	start, err := eng.startOf("labs", after, stopped, stopped.Tmux.PaneID, bay.Path, m, func(w string) { t.Error(w) })
	if err != nil || start != nil {
		t.Errorf("recovery starts %+v, %v in the stopped pane", start, err)
	}

	later := strings.Replace(limitLine, "2026-12-15T09:00:00Z", "2026-12-15T10:05:00Z", 1)
	note := `{"type":"user","message":{"content":"carry on"},"timestamp":"2026-12-15T10:04:00Z"}`
	for name, lines := range map[string][]string{"asks its question": nil, "has the note": {note}, "is at a limit too": {note, later}} {
		takesOver(t, eng, second, lines...)
		if after, err := finish(t, eng, bay.ID); err != nil || len(after.Surfaces) != len(bay.Surfaces)+1 || len(*kills) != 0 {
			t.Errorf("while the new Claude %s: %v, killed %v, surfaces %+v", name, err, *kills, after.Surfaces)
		}
	}
	takesOver(t, eng, second, note, answerLine)
	after, err = finish(t, eng, bay.ID)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{old.Tmux.PaneID}; !slices.Equal(*kills, want) {
		t.Errorf("killed %v, want %v", *kills, want)
	}
	if s := after.FindSurface(old.Name); s == nil || s.ID != now.ID || len(after.Surfaces) != len(bay.Surfaces) || len(after.Left) != 1 {
		t.Errorf("bay = %+v", after)
	}
	if info, err := eng.BayInfoByName("labs", bay.ID); err != nil || len(info.Left) != 1 {
		t.Errorf("bay show has %+v, %v; want the conversation", info, err)
	}
	if now, _ := os.ReadFile(file); string(now) != string(orig) {
		t.Errorf("the stopped conversation was changed to %q", now)
	}
}

// When Claude does not start in the new pane, or ends at once, that pane is
// closed and the stopped one is as it was.
func TestSurfaceCarryOn_NotStarted(t *testing.T) {
	for _, ends := range []bool{false, true} {
		eng, bay, _, _ := carryOnBay(t, limitLine)
		old := agentSurface(t, eng, bay.ID)
		setSurface(t, eng, bay.ID, old.Name, func(s *manifest.Surface) { s.State = "building" })
		stopped := claudeIn(t, eng, old.Tmux.PaneID, 700, claudeStart)
		started := withCarried(t, eng, stopped)
		reads := 0
		eng.processes = func() ([]occupant.Process, error) {
			// The first read is of the list, and the second of the new pane.
			if reads++; ends && reads == 2 {
				return started()
			}
			return stopped, nil
		}
		kills := killed(eng)
		_, after, err := carry(t, eng, bay.ID, old.Name, nil)
		if err == nil || !strings.Contains(err.Error(), "did not start") {
			t.Fatalf("ends %v: err = %v, want a failure", ends, err)
		}
		if len(*kills) != 1 || (*kills)[0] == old.Tmux.PaneID {
			t.Errorf("ends %v: killed %v, want only the new pane", ends, *kills)
		}
		asBefore(t, bay, &old, "building", after)
	}
}

// asBefore checks that after has the surfaces of before, with old under its
// own name and state, and keeps nothing of a carry-on.
func asBefore(t *testing.T, before *manifest.Bay, old *manifest.Surface, state string, after *manifest.Bay) {
	t.Helper()
	s := after.FindSurface(old.Name)
	if len(after.Surfaces) != len(before.Surfaces) || s == nil || s.ID != old.ID || s.State != state || s.CarriedOn != nil || len(after.Left) != 0 {
		t.Errorf("bay = %+v", after)
	}
}

// A new pane that closes before Claude has answered in it, such as when the
// person declines to go on, gives the stopped pane its name and state back.
func TestFinishCarryOns_Declined(t *testing.T) {
	eng, bay, _, _ := carryOnBay(t, limitLine)
	old := agentSurface(t, eng, bay.ID)
	setSurface(t, eng, bay.ID, old.Name, func(s *manifest.Surface) { s.State = "building" })
	if _, _, err := carry(t, eng, bay.ID, old.Name, nil); err != nil {
		t.Fatal(err)
	}
	kills := killed(eng)
	closeSurface(t, eng, bay.ID, old.Name)
	after, err := finish(t, eng, bay.ID)
	if err != nil || len(*kills) != 0 {
		t.Errorf("finish: %v, killed %v", err, *kills)
	}
	asBefore(t, bay, &old, "building", after)
}

// After a tmux restart in the middle of a hand-over, recovery leaves a shell
// in the stopped pane. A person may use that shell, so it stays open.
func TestFinishCarryOns_IdleShell(t *testing.T) {
	eng, bay, _, second := carryOnBay(t, limitLine)
	old := agentSurface(t, eng, bay.ID)
	if _, _, err := carry(t, eng, bay.ID, old.Name, nil); err != nil {
		t.Fatal(err)
	}
	eng.processes = withCarried(t, eng, claudeIn(t, eng, old.Tmux.PaneID, 700, claudeStart)[:1])
	takesOver(t, eng, second, answerLine)
	after, err := finish(t, eng, bay.ID)
	if err != nil {
		t.Fatal(err)
	}
	if s := after.FindSurfaceByID(old.ID); s == nil || s.CarriedOn == nil || !strings.Contains(s.CarriedOn.LeftOpen, "no Claude runs") || len(after.Left) != 1 {
		t.Errorf("bay = %+v", after)
	}
}

// carryTwice carries the bay's conversation on under second, and, before
// Claude has answered there, from there under third, where Claude answers.
// It returns the pane that stopped first.
func carryTwice(t *testing.T) (*Engine, *manifest.Bay, manifest.Surface) {
	t.Helper()
	eng, bay, _, second := carryOnBay(t, limitLine)
	third := t.TempDir()
	eng.Config.Accounts["third"] = config.AccountConfig{Program: "claude", ConfigDir: third}
	first := agentSurface(t, eng, bay.ID)
	to := func(account string, at time.Duration) func(*CarryOnOptions) {
		return func(o *CarryOnOptions) { o.Account, o.Force, o.Now = account, true, carryOnNow.Add(at) }
	}
	if _, _, err := carry(t, eng, bay.ID, first.Name, to("second", 0)); err != nil {
		t.Fatal(err)
	}
	copied := filepath.Join(second, "projects", "-repo-b1", "conv1.jsonl")
	runsIn(t, eng, bay.ID, first.Name, running.Agent{Program: "claude", PID: 800, Login: second, Conversation: "conv1", File: copied})
	m, err := eng.LoadManifest()
	if err != nil {
		t.Fatal(err)
	}
	b := m.FindDock("labs").FindBayByID(bay.ID)
	// The first pane's Claude goes on running under the name it has now.
	procs := append(claudeIn(t, eng, first.Tmux.PaneID, 700, claudeStart), claudeIn(t, eng, b.FindSurface(first.Name).Tmux.PaneID, 800, claudeStart)...)
	eng.processes = withCarried(t, eng, procs)
	if _, _, err := carry(t, eng, bay.ID, first.Name, to("third", time.Minute)); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(third, "projects", "-repo-b1", "new.jsonl")
	if err := os.WriteFile(file, []byte(answerLine+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	eng.claudeAgent = func(pid int) (*running.Agent, error) {
		return &running.Agent{Program: "claude", PID: pid, Login: third, File: file}, nil
	}
	return eng, bay, first
}

// A conversation that is carried on again before Claude answered in the
// second pane goes on in the third. Both stopped panes are closed once
// Claude has answered there, also when a person closes the second first.
func TestFinishCarryOns_Twice(t *testing.T) {
	for _, byHand := range []bool{false, true} {
		eng, bay, first := carryTwice(t)
		if byHand {
			closeSurface(t, eng, bay.ID, first.Name+"-stopped-2")
		}
		b, err := finish(t, eng, bay.ID)
		if err != nil {
			t.Fatal(err)
		}
		if s := b.FindSurface(first.Name); len(b.Surfaces) != len(bay.Surfaces) || s == nil || s.Account != "third" || len(b.Left) != 2 {
			t.Errorf("by hand %v: bay = %+v", byHand, b)
		}
	}
}

// When the third pane closes before Claude answered, the second has the
// conversation again, and the first goes on waiting for it.
func TestFinishCarryOns_TwiceDeclined(t *testing.T) {
	eng, bay, first := carryTwice(t)
	closeSurface(t, eng, bay.ID, first.Name)
	eng.claudeAgent = func(int) (*running.Agent, error) { return nil, nil }
	for range 2 {
		b, err := finish(t, eng, bay.ID)
		if err != nil {
			t.Fatal(err)
		}
		again, stopped := b.FindSurface(first.Name), b.FindSurfaceByID(first.ID)
		if again == nil || again.Account != "second" || again.CarriedOn != nil || stopped.CarriedOn == nil || stopped.CarriedOn.Surface != again.ID || len(b.Left) != 1 {
			t.Fatalf("bay = %+v", b)
		}
	}
}

// Without a list made now, bay does not go by the saved one.
func TestSurfaceCarryOn_NoFreshList(t *testing.T) {
	eng, bay, _, _ := carryOnBay(t, limitLine)
	eng.Running, eng.RunningFresh = eng.RunningFresh, func() *running.List { return nil }
	_, after, err := carry(t, eng, bay.ID, agentSurface(t, eng, bay.ID).Name, nil)
	if err == nil || !strings.Contains(err.Error(), "cannot make a list") || len(after.Surfaces) != len(bay.Surfaces) {
		t.Errorf("err = %v, surfaces = %+v", err, after.Surfaces)
	}
}

// Bay carries a stopped session on by itself once for each notice, and
// leaves the person's pane active.
func TestCarryOnStopped(t *testing.T) {
	eng, bay, file, second := carryOnBay(t, limitLine)
	eng.Running = eng.RunningFresh
	hasQuota(eng, second, 10, 0)
	old := agentSurface(t, eng, bay.ID)
	stopped := func(now time.Time) int {
		t.Helper()
		panes, err := eng.StoppedPanes(now)
		if err != nil {
			t.Fatal(err)
		}
		return len(panes)
	}
	off := false
	eng.Config.CarryOn.Automatic = &off
	if done, err := eng.CarryOnStopped(carryOnNow, open); err != nil || len(done) != 0 || stopped(carryOnNow) != 0 {
		t.Errorf("turned off: %+v, %v", done, err)
	}
	eng.Config.CarryOn.Automatic = nil
	if n := stopped(carryOnNow.Add(carryOnWithin)); n != 0 {
		t.Errorf("an old notice: %d panes", n)
	}
	for name, change := range map[string]func(*manifest.Bay, *manifest.Surface){
		"done":     func(_ *manifest.Bay, s *manifest.Surface) { s.State = "done" },
		"bay done": func(b *manifest.Bay, _ *manifest.Surface) { b.State = "done" },
		"closing":  func(b *manifest.Bay, _ *manifest.Surface) { b.PendingCloseAt = 1 },
	} {
		set := func(change func(*manifest.Bay, *manifest.Surface)) {
			if err := eng.withManifest(func(m *manifest.Manifest) error {
				b := m.FindDock("labs").FindBayByID(bay.ID)
				change(b, b.FindSurface(old.Name))
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		}
		set(change)
		if n := stopped(carryOnNow); n != 0 {
			t.Errorf("%s: %d panes", name, n)
		}
		set(func(b *manifest.Bay, s *manifest.Surface) { b.PendingCloseAt, b.State, s.State = 0, "", "" })
	}
	if stopped(carryOnNow) != 1 {
		t.Fatal("the stopped pane is not found")
	}

	mock := eng.Tmux.(*tmux.Mock)
	done, err := eng.CarryOnStopped(carryOnNow, open)
	if err != nil || len(done) != 1 || done[0].Err != nil || !done[0].Began || done[0].Limit != "weekly" || done[0].Result.Account != "second" {
		t.Fatalf("done = %+v, %v", done, err)
	}
	if !slices.ContainsFunc(mock.Calls, func(c tmux.Call) bool { return c.Method == "SplitInBackground" }) {
		t.Error("the new pane was made the active one")
	}
	if done, _ := eng.CarryOnStopped(carryOnNow, open); len(done) != 0 {
		t.Errorf("while it goes on: %+v", done)
	}
	closeSurface(t, eng, bay.ID, old.Name)
	if _, err := finish(t, eng, bay.ID); err != nil {
		t.Fatal(err)
	}
	if done, _ := eng.CarryOnStopped(carryOnNow, open); len(done) != 0 || stopped(carryOnNow) != 0 {
		t.Errorf("after a person declined: %+v", done)
	}
	appendTo(t, file, strings.Replace(limitLine, "2026-12-15T09:00:00Z", "2026-12-15T09:30:00Z", 1))
	if stopped(carryOnNow) != 1 {
		t.Error("a later notice is not found")
	}
	// The saved list is from while the pane had its other name.
	saved := eng.Running()
	saved.Panes[0].Surface = old.Name + "-stopped"
	eng.Running = func() *running.List { return saved }
	if stopped(carryOnNow) != 1 {
		t.Error("a later notice is not found by a list with the pane's earlier name")
	}
}

// A pane in which Claude does not start is tried once, and one for which no
// login is free stays for a later call.
func TestCarryOnStopped_Fails(t *testing.T) {
	eng, bay, _, second := carryOnBay(t, limitLine)
	hasQuota(eng, second, 10, 0)
	name := agentSurface(t, eng, bay.ID).Name
	eng.processes = func() ([]occupant.Process, error) { return nil, nil }
	done, err := eng.CarryOnStopped(carryOnNow, open)
	if err != nil || len(done) != 1 || done[0].Err == nil || !done[0].Began {
		t.Errorf("not started: %+v, %v", done, err)
	}
	if done, _ := eng.CarryOnStopped(carryOnNow, open); len(done) != 0 {
		t.Errorf("tried again: %+v", done)
	}
	setSurface(t, eng, bay.ID, name, func(s *manifest.Surface) { s.CarriedLimit = 0 })
	for why, set := range map[string]func(){
		"nearly full":   func() { hasQuota(eng, second, quota.FullAt, 0) },
		"an old figure": func() { hasQuota(eng, second, 10, quota.FreshFor) },
		"no reading":    func() { eng.Logins = &readingLogins{} },
		"no chooser":    func() { eng.Logins = nil },
	} {
		set()
		for range 2 {
			if done, _ := eng.CarryOnStopped(carryOnNow, open); len(done) != 1 || !errors.Is(done[0].Err, errNoLogin) || done[0].Began {
				t.Errorf("%s: %+v", why, done)
			}
		}
	}
}

// open is a gate that holds nothing.
func open() error { return nil }

// hasQuota makes login the one with a quota reading, of the given age.
func hasQuota(eng *Engine, login string, used float64, age time.Duration) {
	eng.Logins = &readingLogins{byLogin: map[string]quota.Reading{
		login: {Login: login, UsedPercent: used, ResetsAt: carryOnNow.Add(24 * time.Hour), ReadAt: carryOnNow.Add(-age)},
	}}
}

// stoppedBays adds n bays to that of carryOnBay, in each of which a Claude
// is stopped at the same limit, and returns the IDs of all of them.
func stoppedBays(t *testing.T, eng *Engine, bay *manifest.Bay, file string, n int) []string {
	t.Helper()
	ids := []string{bay.ID}
	for i := range n {
		b, err := eng.BayNew(BayNewOptions{Dock: "labs", Agent: "claude", Account: "main"})
		if err != nil {
			t.Fatal(err)
		}
		conv := fmt.Sprintf("more%d", i)
		path := filepath.Join(filepath.Dir(file), conv+".jsonl")
		if err := os.WriteFile(path, []byte(limitLine+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		runsIn(t, eng, b.ID, agentSurface(t, eng, b.ID).Name, running.Agent{Program: "claude", PID: 710 + i, Login: filepath.Dir(filepath.Dir(filepath.Dir(file))), Conversation: conv, File: path})
		ids = append(ids, b.ID)
	}
	return ids
}

// Bay begins no more hand-overs by itself than maxWaitingCarryOns that wait
// for an answer, and goes on when one is answered. Front items come first,
// and items that rest are left alone.
func TestCarryOnStopped_Burst(t *testing.T) {
	eng, bay, file, second := carryOnBay(t, limitLine)
	hasQuota(eng, second, 10, 0)
	ids := stoppedBays(t, eng, bay, file, maxWaitingCarryOns+2)
	eng.Running = eng.RunningFresh
	last, rests := ids[len(ids)-1], ids[1]
	if err := eng.withManifest(func(m *manifest.Manifest) error {
		m.FindDock("labs").FindBayByID(last).Item = "front"
		m.FindDock("labs").FindBayByID(rests).Item = "paused"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	eng.ItemWork = func() (func(string) ItemWork, error) {
		return func(item string) ItemWork {
			return map[string]ItemWork{"front": {Front: true}, "paused": {Rests: "its item is paused"}}[item]
		}, nil
	}
	asked := 0
	done, err := eng.CarryOnStopped(carryOnNow, func() error { asked++; return nil })
	if err != nil || len(done) != maxWaitingCarryOns || asked != maxWaitingCarryOns || done[0].Bay != last {
		t.Fatalf("asked the gate %d times; done = %+v, %v", asked, done, err)
	}
	for _, a := range done {
		if a.Err != nil || a.Bay == rests {
			t.Errorf("%s: %v", a.Bay, a.Err)
		}
	}
	if more, err := eng.CarryOnStopped(carryOnNow, open); err != nil || len(more) != 0 {
		t.Errorf("while all wait: %+v, %v", more, err)
	}
	if panes, err := eng.StoppedPanes(carryOnNow); !errors.Is(err, errCarryOnsWait) || !strings.Contains(err.Error(), "labs/"+last+":") || len(panes) != 0 {
		t.Errorf("while all wait, the monitor sees %+v, %v", panes, err)
	}
	// Under the lock the number is checked too.
	if _, err := eng.SurfaceCarryOn(CarryOnOptions{Dock: "labs", Bay: ids[len(ids)-2], Surface: agentSurface(t, eng, ids[len(ids)-2]).Name, Now: carryOnNow, automatic: true}); !errors.Is(err, errCarryOnsWait) {
		t.Errorf("one more: %v", err)
	}
	closeSurface(t, eng, last, done[0].Result.Surface)
	if err := eng.FinishCarryOns(); err != nil {
		t.Fatal(err)
	}
	if more, err := eng.CarryOnStopped(carryOnNow, open); err != nil || len(more) != 1 || more[0].Err != nil || more[0].Bay == last || more[0].Bay == rests {
		t.Errorf("after an answer: %+v, %v", more, err)
	}
}

// A gate that holds stops the run, and a docket that cannot be read leaves
// every session alone.
func TestCarryOnStopped_Held(t *testing.T) {
	eng, _, _, second := carryOnBay(t, limitLine)
	hasQuota(eng, second, 10, 0)
	held := errors.New("held")
	if done, err := eng.CarryOnStopped(carryOnNow, func() error { return held }); !errors.Is(err, held) || len(done) != 0 {
		t.Errorf("gate: %+v, %v", done, err)
	}
	eng.ItemWork = func() (func(string) ItemWork, error) { return nil, held }
	if done, err := eng.CarryOnStopped(carryOnNow, open); !errors.Is(err, held) || len(done) != 0 {
		t.Errorf("docket: %+v, %v", done, err)
	}
}

// An item that cannot be read holds back its own sessions, and the error
// names it.
func TestCarryOnStopped_UnreadableItem(t *testing.T) {
	eng, bay, file, second := carryOnBay(t, limitLine)
	hasQuota(eng, second, 10, 0)
	ids := stoppedBays(t, eng, bay, file, 1)
	if err := eng.withManifest(func(m *manifest.Manifest) error {
		m.FindDock("labs").FindBayByID(ids[0]).Item = "broken"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	bad := errors.New("not JSON")
	eng.ItemWork = func() (func(string) ItemWork, error) {
		return func(string) ItemWork { return ItemWork{Rests: "its item cannot be read", Problem: bad} }, nil
	}
	done, err := eng.CarryOnStopped(carryOnNow, open)
	if !errors.Is(err, bad) || !strings.Contains(err.Error(), "broken") || len(done) != 1 || done[0].Bay != ids[1] || done[0].Err != nil {
		t.Errorf("done = %+v, %v", done, err)
	}
}

// When bay's record cannot be saved, the new pane is closed, the copy is
// removed, and the run ends.
func TestCarryOnStopped_NotSaved(t *testing.T) {
	eng, bay, file, second := carryOnBay(t, limitLine)
	hasQuota(eng, second, 10, 0)
	stoppedBays(t, eng, bay, file, 2)
	mock := eng.Tmux.(*tmux.Mock)
	data := filepath.Dir(eng.manifestPath)
	setMode := func(mode os.FileMode) {
		if err := filepath.WalkDir(data, func(path string, d fs.DirEntry, err error) error {
			if err == nil && d.IsDir() {
				err = os.Chmod(path, mode)
			}
			return err
		}); err != nil {
			t.Error(err)
		}
	}
	t.Cleanup(func() { setMode(0o755) })
	var opened []string
	eng.Tmux = splitThen{mock, func(pane string) { opened = append(opened, pane); setMode(0o555) }}
	done, err := eng.CarryOnStopped(carryOnNow, open)
	if err != nil || len(done) != 1 || !errors.Is(done[0].Err, errNotSaved) || done[0].Began || len(opened) != 1 {
		t.Fatalf("done = %+v, %v; opened %v", done, err, opened)
	}
	if there, _ := mock.PaneExists(opened[0]); there {
		t.Error("the new pane stays open")
	}
	if left, _ := filepath.Glob(filepath.Join(second, "projects", "-repo-b1", "*")); len(left) != 0 {
		t.Errorf("copies left: %v", left)
	}
}

// A pane that the record has stays, when only the end of the save fails.
func TestSurfaceAdd_RecordedThoughTheSaveFails(t *testing.T) {
	eng, bay, _, _ := carryOnBay(t, limitLine)
	if moved, err := manifest.Migrate(eng.manifestPath, func() ([]string, error) { return nil, nil }); err != nil || !moved {
		t.Fatalf("Migrate: %v, %v", moved, err)
	}
	// The record's file changed cannot be written.
	changed := filepath.Join(filepath.Dir(eng.manifestPath), manifest.RecordDir, "changed")
	if err := os.Remove(changed); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(t.TempDir(), "gone", "changed"), changed); err != nil {
		t.Fatal(err)
	}
	var warned strings.Builder
	eng.Stderr = &warned
	if err := eng.SurfaceAdd(SurfaceAddOptions{DockName: "labs", BayName: bay.ID, Type: manifest.SurfaceTypeShell, Name: "x", SplitDir: "h"}); err != nil {
		t.Fatal(err)
	}
	m, err := eng.LoadManifest()
	if err != nil {
		t.Fatal(err)
	}
	s := m.FindDock("labs").FindBayByID(bay.ID).FindSurface("x")
	if s == nil {
		t.Fatal("the pane is not recorded")
	}
	if there, _ := eng.Tmux.PaneExists(s.Tmux.PaneID); !there || !strings.Contains(warned.String(), "did not finish") {
		t.Errorf("the pane is there: %v; warned %q", there, warned.String())
	}
}

// splitThen is a tmux that calls then with each pane it split off.
type splitThen struct {
	tmux.Interface
	then func(pane string)
}

func (s splitThen) SplitWindowOf(o tmux.Owner, window, pane, dir, cwd string, before, background bool) (string, error) {
	made, err := s.Interface.SplitWindowOf(o, window, pane, dir, cwd, before, background)
	if err == nil {
		s.then(made)
	}
	return made, err
}

// A session that works, or has shells in the background, is left alone.
func TestCarryOnStopped_Background(t *testing.T) {
	for status, want := range map[string]int{"idle": 1, "waiting": 1, "": 1, "busy": 0, "shell": 0} {
		eng, bay, file, second := carryOnBay(t, limitLine)
		hasQuota(eng, second, 10, 0)
		runsIn(t, eng, bay.ID, agentSurface(t, eng, bay.ID).Name, running.Agent{Program: "claude", PID: 700, Login: filepath.Dir(filepath.Dir(filepath.Dir(file))), Conversation: "conv1", File: file, Status: status})
		if done, err := eng.CarryOnStopped(carryOnNow, open); err != nil || len(done) != want {
			t.Errorf("status %q: %+v, %v", status, done, err)
		}
	}
}

// A worker whose list is from before another one carried the pane on, and
// the person declined, does not carry it on again.
func TestSurfaceCarryOn_AutomaticOnce(t *testing.T) {
	eng, bay, _, second := carryOnBay(t, limitLine)
	hasQuota(eng, second, 10, 0)
	name := agentSurface(t, eng, bay.ID).Name
	automatic := func(o *CarryOnOptions) { o.automatic = true }
	if _, _, err := carry(t, eng, bay.ID, name, automatic); err != nil {
		t.Fatal(err)
	}
	closeSurface(t, eng, bay.ID, name)
	if _, err := finish(t, eng, bay.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := carry(t, eng, bay.ID, name, automatic); err == nil || !strings.Contains(err.Error(), "for this limit before") {
		t.Errorf("err = %v", err)
	}
	if _, _, err := carry(t, eng, bay.ID, name, nil); err != nil {
		t.Errorf("when a person asks: %v", err)
	}
}

// When the new pane cannot be opened, the copy is removed, and what the
// login had before has its name again.
func TestSurfaceCarryOn_UndoesTheCopy(t *testing.T) {
	eng, bay, file, second := carryOnBay(t, limitLine)
	project := filepath.Join(second, "projects", "-repo-b1")
	name := agentSurface(t, eng, bay.ID).Name
	list := func() []string {
		t.Helper()
		var all []string
		if err := filepath.WalkDir(project, func(path string, _ fs.DirEntry, err error) error {
			all = append(all, path)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return all
	}
	if err := os.MkdirAll(filepath.Join(project, "conv1"), 0o700); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	earlier := data[:strings.Index(string(data), "\n")+1]
	for path, text := range map[string][]byte{"conv1.jsonl": earlier, "conv1/kept.txt": []byte("k")} {
		if err := os.WriteFile(filepath.Join(project, path), text, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	before := list()
	// A narrow window cannot be split.
	setSurface(t, eng, bay.ID, name, func(s *manifest.Surface) { s.Account = "main" })
	eng.Tmux = noSplit{eng.Tmux}
	for range 3 {
		if _, _, err := carry(t, eng, bay.ID, name, nil); err == nil || !strings.Contains(err.Error(), "no space") {
			t.Fatalf("err = %v", err)
		}
	}
	if after := list(); !slices.Equal(before, after) {
		t.Errorf("after: %v, want %v", after, before)
	}
	if got, _ := os.ReadFile(filepath.Join(project, "conv1.jsonl")); string(got) != string(earlier) {
		t.Errorf("the earlier copy = %q", got)
	}
}

// noSplit is a tmux whose windows have no space for another pane.
type noSplit struct{ tmux.Interface }

func (noSplit) SplitWindowOf(tmux.Owner, string, string, string, string, bool, bool) (string, error) {
	return "", errors.New("no space for new pane")
}

// A pane that gets a window of its own, in the background, does not take
// the person there.
func TestSurfaceAdd_BackgroundWindow(t *testing.T) {
	eng, bay, _, _ := carryOnBay(t, limitLine)
	mock := eng.Tmux.(*tmux.Mock)
	from := len(mock.Calls)
	if err := eng.SurfaceAdd(SurfaceAddOptions{DockName: "labs", BayName: bay.ID, Type: manifest.SurfaceTypeShell, Name: "x", background: true}); err != nil {
		t.Fatal(err)
	}
	made := map[string]bool{}
	for _, c := range mock.Calls[from:] {
		made[c.Method] = true
	}
	if !made["NewWindowInBackground"] || !made["MoveWindowAfterInBackground"] {
		t.Errorf("calls = %v", made)
	}
}

// closeSurface removes the bay's pane name from the manifest, as a sync
// does when the pane is gone.
func closeSurface(t *testing.T, eng *Engine, bayID, name string) {
	t.Helper()
	if err := eng.withManifest(func(m *manifest.Manifest) error {
		return m.FindDock("labs").FindBayByID(bayID).RemoveSurface(name)
	}); err != nil {
		t.Fatal(err)
	}
}

// appendTo adds a line to a conversation's file.
func appendTo(t *testing.T, file, line string) {
	t.Helper()
	f, err := os.OpenFile(file, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(line + "\n"); err != nil {
		t.Fatal(err)
	}
}

// A conversation is carried on once, and again after the new pane closes.
func TestSurfaceCarryOn_Once(t *testing.T) {
	eng, bay, _, _ := carryOnBay(t, limitLine)
	name := agentSurface(t, eng, bay.ID).Name
	if _, _, err := carry(t, eng, bay.ID, name, nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := carry(t, eng, bay.ID, name+"-stopped", nil); err == nil || !strings.Contains(err.Error(), "already goes on") {
		t.Fatalf("err = %v, want a refusal", err)
	}
	closeSurface(t, eng, bay.ID, name)
	if _, err := finish(t, eng, bay.ID); err != nil {
		t.Fatal(err)
	}
	res, _, err := carry(t, eng, bay.ID, name, nil)
	if err != nil {
		t.Fatal(err)
	}
	copied := filepath.Join(res.Login, "projects", "-repo-b1", "conv1.jsonl")
	if kept, _ := filepath.Glob(filepath.Join(filepath.Dir(copied), "*.replaced-*")); len(kept) != 0 {
		t.Errorf("the same conversation was copied again: %v", kept)
	}

	// A copy that went on under the other login is not copied over.
	closeSurface(t, eng, bay.ID, name)
	if _, err := finish(t, eng, bay.ID); err != nil {
		t.Fatal(err)
	}
	appendTo(t, copied, `{"type":"user","message":{"content":"later"}}`)
	before, _ := os.ReadFile(copied)
	panes := len(eng.Tmux.(*tmux.Mock).Calls)
	if _, _, err := carry(t, eng, bay.ID, name, nil); err == nil || !strings.Contains(err.Error(), "turns the stopped one lacks") {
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

// The stopped pane is closed only while the Claude in it is the session
// that was copied, its conversation is what was copied, and the pane is the
// bay's. Otherwise it stays open, and the record or the error says why.
func TestFinishCarryOns_ClosesOnlyTheCopiedSession(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(t *testing.T, eng *Engine, pane, file string)
		want   string
		// retries: the hand-over is judged again at the next check.
		retries bool
	}{
		{"went on", func(t *testing.T, eng *Engine, pane, file string) {
			appendTo(t, file, `{"type":"user","message":{"content":"more"},"timestamp":"2026-12-15T10:01:00Z"}`)
		}, "changed after it was copied", false},
		{"changed at the same size", func(t *testing.T, eng *Engine, pane, file string) {
			data, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(file, []byte(strings.Replace(string(data), "hello", "jello", 1)), 0o600); err != nil {
				t.Fatal(err)
			}
		}, "changed after it was copied", false},
		{"another Claude", func(t *testing.T, eng *Engine, pane, file string) {
			eng.processes = withCarried(t, eng, append(claudeIn(t, eng, pane, 701, claudeStart), occupant.Process{PID: 700, PPID: 1, Comm: "claude", Start: claudeStart}))
		}, "not the session that was copied", false},
		{"a later start", func(t *testing.T, eng *Engine, pane, file string) {
			eng.processes = withCarried(t, eng, claudeIn(t, eng, pane, 700, listMadeAt.Add(time.Second)))
		}, "not the session that was copied", false},
		{"no Claude", func(t *testing.T, eng *Engine, pane, file string) {
			procs := claudeIn(t, eng, pane, 700, claudeStart)
			procs[1].Comm = "vim"
			eng.processes = withCarried(t, eng, procs)
		}, "no Claude runs", false},
		{"another server's pane", func(t *testing.T, eng *Engine, pane, file string) {
			if err := eng.Tmux.(*tmux.Mock).SetSessionOption("labs", tmux.SessionIDOption, "other"); err != nil {
				t.Fatal(err)
			}
		}, "not the bay's", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			eng, bay, file, second := carryOnBay(t, limitLine)
			old := agentSurface(t, eng, bay.ID)
			if _, _, err := carry(t, eng, bay.ID, old.Name, nil); err != nil {
				t.Fatal(err)
			}
			takesOver(t, eng, second, answerLine)
			kills := killed(eng)
			tc.change(t, eng, old.Tmux.PaneID, file)
			after, err := finish(t, eng, bay.ID)
			s := after.FindSurfaceByID(old.ID)
			if s == nil || len(*kills) != 0 || len(after.Left) != 1 {
				t.Fatalf("killed %v; bay = %+v", *kills, after)
			}
			why := s.CarriedOn.LeftOpen
			if tc.retries {
				if why != "" || err == nil {
					t.Fatalf("left open: %q, err %v; want an error and another try", why, err)
				}
				why = err.Error()
			} else if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(why, tc.want) {
				t.Errorf("why = %q, want %q", why, tc.want)
			}
			if listed := !after.CarriedOnFrom(s, "conv1"); listed == tc.retries {
				t.Errorf("the stopped pane counts as a session of its own: %v", listed)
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
	// the list names no other one in it. One that is left open resumes the
	// conversation that ran in it, and starts nothing when none did.
	stopped := manifest.Surface{ID: 1, Name: "agent-stopped", Type: manifest.SurfaceTypeAgent, Agent: &agent, CarriedOn: &manifest.CarriedOn{Conversation: "x1", Surface: 2}}
	withNew := &manifest.Bay{ID: "b1", Surfaces: []manifest.Surface{stopped, {ID: 2, Name: "agent", Type: manifest.SurfaceTypeAgent, Agent: &agent}}}
	for _, tc := range []struct {
		conv, leftOpen string
		want           bool
	}{{"", "", false}, {"x1", "", false}, {"x9", "", true}, {"", "why", false}, {"x1", "why", true}} {
		conv, want := tc.conv, tc.want
		withNew.Surfaces[0].CarriedOn.LeftOpen = tc.leftOpen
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
	takesOver(t, eng, second, answerLine)
	if after, err := finish(t, eng, bay.ID); err != nil || after.FindSurface(res.Stopped) != nil {
		t.Fatalf("the stopped pane is open: %+v, %v", after, err)
	}
	copied := filepath.Join(second, "projects", "-repo-b1", "conv1.jsonl")
	appendTo(t, copied, strings.Replace(limitLine, "2026-12-15T09:00:00Z", "2026-12-15T11:00:00Z", 1))
	runsIn(t, eng, bay.ID, name, running.Agent{Program: "claude", PID: 900, Login: second, Conversation: "conv1", File: copied})
	_, _, err = carry(t, eng, bay.ID, name, func(o *CarryOnOptions) { o.Now = carryOnNow.Add(2 * time.Hour) })
	if err == nil || !strings.Contains(err.Error(), "at a usage limit too: login main") {
		t.Errorf("err = %v, want login main refused as at its limit", err)
	}

	// It stays out when its bay is closed.
	if err := eng.BayClose("labs", bay.ID, true); err != nil {
		t.Fatal(err)
	}
	m, err := eng.LoadManifest()
	if err != nil {
		t.Fatal(err)
	}
	main := filepath.Clean(eng.Config.Accounts["main"].ConfigDir)
	if m.FindDock("labs").FindBayByID(bay.ID) != nil || !limitedLogins(nil, carryOnNow, m, eng.archivedBays())[main] {
		t.Errorf("login main is not out after its bay closed")
	}
	if limitedLogins(nil, carryOnNow.AddDate(0, 0, 8), m, eng.archivedBays())[main] {
		t.Errorf("login main is out after its limit reset")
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
	if limited := limitedLogins(eng.freshRunning(), carryOnNow, m, eng.archivedBays()); limited[third] || !limited[second] {
		t.Errorf("limited logins = %v, want second and not third", limited)
	}
}

// The only other login is refused when its quota is nearly used, and taken
// when it is asked for or has no reading.
func TestSurfaceCarryOn_NearlyFullLogin(t *testing.T) {
	for _, tc := range []struct {
		name    string
		used    float64 // below 0 for no reading
		account string
		refused bool
	}{
		{"nearly full", quota.FullAt, "", true},
		{"asked for", quota.FullAt, "second", false},
		{"has quota", 10, "", false},
		{"no reading", -1, "", false},
	} {
		eng, bay, _, second := carryOnBay(t, limitLine)
		logins := &readingLogins{byLogin: map[string]quota.Reading{}}
		if tc.used >= 0 {
			logins.byLogin[second] = quota.Reading{UsedPercent: tc.used}
		}
		eng.Logins = logins
		_, _, err := carry(t, eng, bay.ID, agentSurface(t, eng, bay.ID).Name, func(o *CarryOnOptions) { o.Account = tc.account })
		if refused := err != nil && strings.Contains(err.Error(), "quota to spare"); refused != tc.refused || (err != nil && !refused) {
			t.Errorf("%s: err = %v, want a refusal: %v", tc.name, err, tc.refused)
		}
	}
}

// A login that a stopped Codex shows to be at its limit is limited, as that
// of a stopped Claude is.
func TestLimitedLogins_Codex(t *testing.T) {
	eng, _ := accountEngine(t)
	file := filepath.Join(t.TempDir(), "rollout.jsonl")
	line := `{"timestamp":"` + carryOnNow.Add(-time.Hour).Format(time.RFC3339) + `","type":"event_msg","payload":{"type":"task_complete","error":{"codex_error_info":"usage_limit_exceeded"}}}`
	if err := os.WriteFile(file, []byte(line+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	m, err := eng.LoadManifest()
	if err != nil {
		t.Fatal(err)
	}
	list := &running.List{Panes: []running.Pane{{Agent: &running.Agent{Program: running.Codex, Login: "/codex/", File: file, Found: running.FoundOpenFile}}}}
	if got := eng.LimitedLogins(list, carryOnNow, m); !got["/codex"] {
		t.Errorf("limited = %v, want /codex", got)
	}
}

func TestCarryOnLogin_Default(t *testing.T) {
	eng, secondDir := accountEngine(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := os.MkdirAll(filepath.Join(home, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	opts := CarryOnOptions{Account: "default", Now: carryOnNow}
	if c, err := eng.carryOnLogin(nil, nil, "claude", opts, secondDir); err != nil || c.Account != "default" || c.Login != filepath.Join(home, ".claude") {
		t.Errorf("from second = %+v, %v", c, err)
	}
	if _, err := eng.carryOnLogin(nil, nil, "claude", opts, filepath.Join(home, ".claude")); err == nil || !strings.Contains(err.Error(), "already runs under") {
		t.Errorf("from the default login: %v; want a refusal", err)
	}
}
