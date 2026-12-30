package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/commonfabric/bay/internal/docket"
	"github.com/commonfabric/bay/internal/engine"
	"github.com/commonfabric/bay/internal/headless"
	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/occupant"
	"github.com/commonfabric/bay/internal/running"
	"github.com/commonfabric/bay/internal/transcript"
)

// leadResume is how long after its last turn a stopped lead goes on with the
// same conversation. After that a new session starts from the record.
const leadResume = time.Hour

// leadPane is where the lead of an area runs, and what is kept when it is
// stopped.
type leadPane struct {
	Ref          string // the bay, as dock/bay
	Surface      int    // the pane's surface
	Pane         string
	PID          int // its Claude process
	Conversation *manifest.Conversation
}

// bayOfRef returns the bay ref, as dock/bay, or nil.
func bayOfRef(m *manifest.Manifest, ref string) *manifest.Bay {
	dockName, bayID, _ := strings.Cut(ref, "/")
	if dock := m.FindDock(dockName); dock != nil {
		return dock.FindBayByID(bayID)
	}
	return nil
}

// resumesLead reports whether a lead that stopped after a turn that ended at
// turnEnd goes on with its conversation when it is started at now.
func resumesLead(turnEnd, now time.Time) bool {
	return !now.Before(turnEnd) && now.Sub(turnEnd) < leadResume
}

// startLead starts the area's session with prompt in its bay ref: in the
// pane where bay stopped it, unless that pane is gone or a person uses it.
func startLead(ref, prompt string) error {
	eng, err := newEngine()
	if err != nil {
		return err
	}
	m, err := eng.LoadManifest()
	if err != nil {
		return err
	}
	b := bayOfRef(m, ref)
	if b == nil || b.StoppedLead == nil {
		return startAgentIn(ref, prompt)
	}
	dock, bay, _ := strings.Cut(ref, "/")
	free := false
	if s := b.StoppedPane(); s != nil {
		if free, err = shellIsFree(eng, s.Tmux.PaneID); err != nil {
			return err
		}
	}
	if !free {
		if err := eng.LeavePane(dock, bay); err != nil {
			return err
		}
		if err := startAgentIn(ref, prompt); err != nil {
			return err
		}
		// The session runs, so a fault from here on does not make the start
		// a failed one: the caller looks whether the session has prompt.
		m, err := eng.LoadManifest()
		if err != nil {
			return nil
		}
		if now := bayOfRef(m, ref); now != nil {
			for _, s := range now.Surfaces {
				if s.Type == manifest.SurfaceTypeAgent && b.FindSurfaceByID(s.ID) == nil {
					_ = eng.LeadStartsIn(dock, bay, s.ID)
					break
				}
			}
		}
		return nil
	}
	// A bay that was given to another area since does not resume the
	// conversation of the first.
	resume := resumesLead(time.Unix(b.StoppedLead.TurnEnd, 0), time.Now()) && b.ItemSince <= b.StoppedLead.At
	if c := b.StoppedLead.Conversation; resume && c != nil {
		_, err := os.Stat(c.File)
		resume = err == nil
	}
	return eng.StartStopped(dock, bay, prompt, resume)
}

// shellIsFree reports whether nothing but its shell runs in the pane.
func shellIsFree(eng *engine.Engine, pane string) (bool, error) {
	pid, err := eng.Panes.ProcessOf(pane)
	if err != nil {
		return false, err
	}
	procs, err := commandProcs()
	if err != nil {
		return false, err
	}
	return onlyShell(procs, pid), nil
}

// onlyShell reports whether the process pid is a shell beneath which no
// command runs.
func onlyShell(procs []commandProc, pid int) bool {
	i := slices.IndexFunc(procs, func(p commandProc) bool { return p.PID == pid })
	return i >= 0 && shellName(procs[i].Command) != "" && besideIt(procs, pid, 0) == ""
}

// leadStopper stops the leads that have nothing to do.
type leadStopper struct {
	now time.Time
	// areas are the open areas.
	areas func() ([]string, error)
	// lock takes the area's lock of messages, or fails at once while a
	// message is being given.
	lock  func(area string) (func(), error)
	facts func(area string) (*leadFacts, leadPane, error) // nil when the area has no session that bay may stop
	stop  func(area string, f leadFacts, s leadPane) error
}

// stopLeads stops each lead that keepsLead does not keep, and returns the
// areas whose lead it stopped. A lead that cannot be judged goes on, and
// does not hold back the others.
func (l leadStopper) stopLeads() (stopped []string, err error) {
	areas, err := l.areas()
	if err != nil {
		return nil, err
	}
	var errs []error
	for _, area := range areas {
		did, err := l.stopLead(area)
		if err != nil {
			errs = append(errs, fmt.Errorf("the lead of %s: %w", area, err))
		}
		if did {
			stopped = append(stopped, area)
		}
	}
	return stopped, errors.Join(errs...)
}

func (l leadStopper) stopLead(area string) (bool, error) {
	release, err := l.lock(area)
	if errors.Is(err, errLockHeld) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer release()
	f, s, err := l.facts(area)
	if err != nil || f == nil || keepsLead(*f, l.now) != "" {
		return false, err
	}
	err = l.stop(area, *f, s)
	if errors.Is(err, errLockHeld) || errors.Is(err, errLeadChanged) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// parseCommands reads the output of ps -axww -o pid=,ppid=,pgid=,command=.
func parseCommands(out string) []commandProc {
	var procs []commandProc
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) < 4 {
			continue
		}
		pid, err1 := strconv.Atoi(f[0])
		ppid, err2 := strconv.Atoi(f[1])
		group, err3 := strconv.Atoi(f[2])
		if err1 != nil || err2 != nil || err3 != nil {
			continue
		}
		procs = append(procs, commandProc{PID: pid, PPID: ppid, Group: group, Command: strings.Join(f[3:], " ")})
	}
	return procs
}

// openAreas returns the open areas of docket, without the desk, which is
// not stopped.
func openAreas(items map[string]docket.Item) []string {
	var out []string
	for name, item := range items {
		if item.Kind == "area" && item.Status == "open" && name != docket.RootItem {
			out = append(out, name)
		}
	}
	return out
}

// runStopLeads stops the leads of the user's areas that have nothing to do.
func runStopLeads(now time.Time) error {
	eng, err := newEngine()
	if err != nil || !eng.Config.Docket.EffectiveStopLeads() {
		return err
	}
	items, err := loadItems()
	if err != nil {
		return err
	}
	_, err = leadStopper{
		now:   now,
		areas: func() ([]string, error) { return openAreas(items), nil },
		lock:  func(area string) (func(), error) { return holdLock(tellFile(area, ".lock"), 0) },
		facts: func(area string) (*leadFacts, leadPane, error) { return readLead(eng, area) },
		stop:  func(area string, f leadFacts, s leadPane) error { return stopLead(eng, area, s, f) },
	}.stopLeads()
	return err
}

func loadItems() (map[string]docket.Item, error) {
	stateDir, err := docket.StateDir()
	if err != nil {
		return nil, err
	}
	return docket.LoadItems(stateDir)
}

// errLeadChanged keeps a lead that is no longer as it was judged.
var errLeadChanged = errors.New("the session did something meanwhile")

// readLead reads the facts of the area's lead. They are nil when none runs,
// and when the session that runs is not in the pane that bay records as the
// lead's, which is named agent.
func readLead(eng *engine.Engine, area string) (*leadFacts, leadPane, error) {
	a, err := findAreaSession(area)
	if err != nil || a.Pane == "" {
		return nil, leadPane{}, err
	}
	m, err := eng.LoadManifest()
	if err != nil {
		return nil, leadPane{}, err
	}
	b := bayOfRef(m, a.Ref)
	if b == nil || b.StoppedLead != nil {
		return nil, leadPane{}, nil // the next wake settles a lead that was stopped
	}
	for _, sf := range b.Surfaces {
		if sf.Tmux == nil || sf.Tmux.PaneID != a.Pane || sf.Agent == nil || sf.Name != "agent" {
			continue
		}
		s := leadPane{Ref: a.Ref, Pane: a.Pane, Surface: sf.ID, PID: a.PID}
		f, err := readFacts(eng, area, s)
		if err != nil {
			return nil, leadPane{}, err
		}
		s.Conversation = f.Conversation
		return &f, s, nil
	}
	return nil, leadPane{}, nil
}

// stoppedArea is an area whose lead bay stopped.
type stoppedArea struct {
	area, ref string
	stopped   manifest.StoppedLead
}

// stoppedAreas returns the open areas whose lead bay stopped, and the refs
// of the bays that have a stopped lead and no longer an area to lead.
func stoppedAreas(m *manifest.Manifest, items map[string]docket.Item) (out []stoppedArea, over []string) {
	renames := docket.Renames(items)
	for d := range m.Docks {
		for b := range m.Docks[d].Bays {
			bay := &m.Docks[d].Bays[b]
			area := docket.Renamed(bay.Item, renames)
			item, known := items[area]
			ref := m.Docks[d].Name + "/" + bay.ID
			switch {
			case bay.StoppedLead == nil:
			case bay.Role == "" && item.Kind == "area" && item.Status == "open":
				out = append(out, stoppedArea{area, ref, *bay.StoppedLead})
			case known || bay.Item == "":
				over = append(over, ref)
			}
		}
	}
	return out, over
}

// maxLeadTries is how often a stopped lead is started for news without being
// seen to run. After that only a message starts it.
const maxLeadTries = 3

// leadWaker starts the stopped leads that docket has news for.
type leadWaker struct {
	// settle reports whether the area's lead runs again, and then forgets
	// that it was stopped.
	settle func(a stoppedArea) (bool, error)
	missed func(a stoppedArea) (string, error)
	room   func() error // why no session can be started now
	tell   func(area, text string) error
}

// wake goes through the areas. The news of an area that is not started
// stays, so that a later run starts it.
func (w leadWaker) wake(areas []stoppedArea) error {
	var errs []error
	for _, a := range areas {
		fail := func(err error) { errs = append(errs, fmt.Errorf("the stopped lead of %s: %w", a.area, err)) }
		runs, err := w.settle(a)
		if err != nil {
			fail(err)
			continue
		}
		if runs || a.stopped.Tries >= maxLeadTries {
			continue
		}
		out, err := w.missed(a)
		if err != nil {
			fail(err)
			continue
		}
		if strings.TrimSpace(out) == "" {
			continue
		}
		if err := w.room(); err != nil {
			errs = append(errs, fmt.Errorf("no stopped lead is started now: %w", err))
			break
		}
		if err := w.tell(a.area, wakeText(out)); err != nil {
			fail(err)
		}
	}
	return errors.Join(errs...)
}

// wakeText is the message for docket's lines out, in one line. More than
// three are counted.
func wakeText(out string) string {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	const most = 3
	if len(lines) > most {
		lines = append(lines[:most:most], fmt.Sprintf("There are %d more changes: run docket changes.", len(lines)-most))
	}
	return "While you were stopped: " + strings.Join(lines, " ")
}

// missedBy returns what docket did not tell the session of the area that
// ended in the bay ref.
func missedBy(area, ref string, c *manifest.Conversation, turnEnd time.Time) (string, error) {
	session := "none"
	if c != nil {
		session = c.ID
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "docket", "missed", area, "--session", session, "--bay", ref, "--since", strconv.FormatInt(turnEnd.Unix(), 10))
	var faults strings.Builder
	cmd.Stderr = &faults
	out, err := cmd.Output()
	why := strings.TrimSpace(faults.String())
	if err != nil {
		if _, err := docketResult(why, err); errors.Is(err, errOldDocket) {
			return "", err
		}
		return "", fmt.Errorf("docket missed: %w: %s", err, why)
	}
	news := strings.TrimSpace(string(out))
	if news == "" && why != "" {
		return "", fmt.Errorf("docket missed: %s", why)
	}
	return news, nil
}

// settleLead reports whether a Claude runs as the area's lead although bay's
// record has the lead as stopped. It corrects the record once that Claude's
// conversation goes on: one that shows a question at its start, such as for
// a login, has not taken the lead's work up.
func settleLead(eng *engine.Engine, a stoppedArea) (bool, error) {
	release, err := holdLock(tellFile(a.area, ".lock"), 0)
	if errors.Is(err, errLockHeld) {
		return true, nil // a message is being given to it
	}
	if err != nil {
		return false, err
	}
	defer release()
	s, err := findAreaSession(a.area)
	if err != nil || s.Pane == "" {
		return false, err
	}
	dock, bay, _ := strings.Cut(a.ref, "/")
	same := a.stopped.Conversation != nil && a.stopped.Conversation.ID == s.Conversation
	if s.Active.Unix() < a.stopped.At {
		procs, err := occupant.RealSystem{}.Processes()
		if err != nil {
			return true, err
		}
		// A process from before the stop is the lead that bay did not end.
		if !same || !slices.ContainsFunc(procs, func(p occupant.Process) bool { return p.PID == s.PID && p.Start.Unix() < a.stopped.At }) {
			return true, nil
		}
	}
	return true, eng.LeadRuns(dock, bay, same)
}

// runWakeLeads starts the stopped leads of the user's areas that have news,
// when a session can be started now.
func runWakeLeads() error {
	eng, err := newEngine()
	if err != nil {
		return err
	}
	return wakeLeads(eng, func() error { return roomForSession(eng) })
}

func wakeLeads(eng *engine.Engine, room func() error) error {
	m, err := eng.LoadManifest()
	if err != nil {
		return err
	}
	items, err := loadItems()
	if err != nil {
		return err
	}
	areas, over := stoppedAreas(m, items)
	var errs []error
	for _, ref := range over {
		dock, bay, _ := strings.Cut(ref, "/")
		errs = append(errs, eng.LeadRuns(dock, bay, false))
	}
	return errors.Join(append(errs, leadWaker{
		settle: func(a stoppedArea) (bool, error) { return settleLead(eng, a) },
		missed: func(a stoppedArea) (string, error) {
			return missedBy(a.area, a.ref, a.stopped.Conversation, time.Unix(a.stopped.TurnEnd, 0))
		},
		room: room,
		tell: func(area, text string) error {
			r, err := runTell(realAreaTeller(), area, text, fromDocket, newTellID())
			if err == nil && !r.OK {
				err = errors.New(r.Note)
			}
			return err
		},
	}.wake(areas))...)
}

// readFacts reads the facts of the area's lead in s. The input box is read
// before the status, so that a line sent between the two shows in one.
func readFacts(eng *engine.Engine, area string, s leadPane) (leadFacts, error) {
	f := leadFacts{PID: s.PID}
	items, err := loadItems()
	if err != nil {
		return f, err
	}
	f.Keep = items[area].KeepRunning
	rounds, err := headless.NewStore(bayPaths().ManifestFile).List("", "")
	if err != nil {
		return f, err
	}
	f.Rounds = slices.ContainsFunc(rounds, func(r headless.Record) bool {
		return r.Dock+"/"+r.BayID == s.Ref && (r.State == headless.Running || r.State == headless.Waiting)
	})
	first, err := processRecordOf(s.PID)
	if err != nil {
		return f, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return f, err
	}
	log, err := transcript.FindClaudeSession(home, first.Conversation)
	if err != nil {
		return f, err
	}
	login := filepath.Dir(filepath.Dir(filepath.Dir(log)))
	f.Conversation = &manifest.Conversation{Program: running.Claude, Login: login, ID: first.Conversation, File: log}
	f.AtLimit = engine.StoppedAtLimit(&running.Agent{Program: running.Claude, Login: login, File: log, Conversation: first.Conversation}, &manifest.Surface{}, time.Now())
	if f.AgentAt, err = insideAgentWrote(log); err != nil {
		return f, err
	}
	if f.Root, err = eng.Panes.ProcessOf(s.Pane); err != nil {
		return f, err
	}
	if f.Procs, err = commandProcs(); err != nil {
		return f, err
	}
	if f.Shown, err = windowShown(realTmux, s.Pane); err != nil {
		return f, err
	}
	box, why := readInput(sessionPane{pane: s.Pane, program: claudeProgram}, tellTmux)
	f.Input, f.InputWhy = box.text, why
	info, err := os.Stat(log)
	if err != nil {
		return f, err
	}
	f.LogAt = info.ModTime()
	last, err := processRecordOf(s.PID)
	if err != nil {
		return f, err
	}
	if last.Conversation != first.Conversation {
		return f, errLeadChanged
	}
	f.Status = last.Status
	if last.StatusAt > 0 {
		f.TurnEnd = time.UnixMilli(last.StatusAt)
	}
	return f, nil
}

// windowShown reports whether an attached tmux client shows the window of the
// pane. The right side of the docket view is such a client.
func windowShown(tmux tmuxRunner, pane string) (bool, error) {
	window, err := tmux("display-message", "-p", "-t", pane, "#{window_id}")
	if err != nil {
		return false, fmt.Errorf("tmux cannot say the window of %s: %w", pane, err)
	}
	shown, err := tmux("list-clients", "-F", "#{window_id}")
	if err != nil {
		return false, fmt.Errorf("tmux cannot list its clients: %w", err)
	}
	return slices.Contains(strings.Fields(shown), strings.TrimSpace(window)), nil
}

// insideAgentWrote returns when an agent that runs inside the session with
// the given log last wrote its own log, or zero when there is none. Such an
// agent is not a process, and the session's status does not show it.
func insideAgentWrote(log string) (time.Time, error) {
	var last time.Time
	dir := filepath.Join(strings.TrimSuffix(log, ".jsonl"), "subagents")
	err := filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		info, err := d.Info()
		if err == nil && info.ModTime().After(last) {
			last = info.ModTime()
		}
		return err
	})
	if errors.Is(err, fs.ErrNotExist) {
		err = nil
	}
	return last, err
}

// commandProcs lists the processes with their command lines.
func commandProcs() ([]commandProc, error) {
	out, err := boundedCommand(10*time.Second, "ps", "-axww", "-o", "pid=,ppid=,pgid=,command=")
	if err != nil {
		return nil, fmt.Errorf("listing processes: %w", err)
	}
	return parseCommands(string(out)), nil
}

// stopLead ends the lead in s, and then ends the commands in which it ran
// docket follow. The agent is ended first, because the end of one of its
// commands would begin a turn. No line is given to the pane meanwhile. The
// lead goes on when it is, just before the end, no longer as f says.
func stopLead(eng *engine.Engine, area string, s leadPane, f leadFacts) error {
	release, err := holdLock(tellFile(s.Pane, ".lock"), 0)
	if err != nil {
		return err
	}
	defer release()
	if info, err := os.Stat(toldFile(s.Pane)); err == nil && time.Since(info.ModTime()) < time.Minute {
		return errLeadChanged // Claude may not have written yet that it works
	}
	// A docket that cannot say what a stopped lead missed would leave it
	// asleep.
	if _, err := missedBy(area, s.Ref, s.Conversation, f.TurnEnd); err != nil {
		return err
	}
	dock, bay, _ := strings.Cut(s.Ref, "/")
	last := f
	err = eng.StopAgent(engine.StopAgentOptions{
		Dock: dock, Bay: bay, Surface: s.Surface, Pane: s.Pane, Conversation: s.Conversation, TurnEnd: f.TurnEnd, Now: time.Now(),
		Note: fmt.Sprintf("The session of the area %s had nothing to do since %s, so bay stopped it. A report to the area starts it again, and so does this command: bay docket tell %s \"<message>\". SendMessage does not reach it.",
			area, f.TurnEnd.Local().Format("15:04"), area),
		Check: func() error {
			now, err := readFacts(eng, area, s)
			if err != nil {
				return err
			}
			if !now.TurnEnd.Equal(f.TurnEnd) || !now.LogAt.Equal(f.LogAt) || now.Conversation.ID != f.Conversation.ID || now.Status != f.Status || keepsLead(now, time.Now()) != "" {
				return errLeadChanged
			}
			last = now
			return nil
		},
	})
	if err != nil {
		return err
	}
	for end := time.Now().Add(10 * time.Second); processRunning(f.PID); time.Sleep(100 * time.Millisecond) {
		if time.Now().After(end) {
			return fmt.Errorf("its process %d still runs", f.PID)
		}
	}
	after, err := commandProcs()
	if err != nil {
		return err
	}
	for _, pid := range leftCommands(last.Procs, after, f.PID) {
		_ = syscall.Kill(-pid, syscall.SIGTERM)
	}
	return nil
}

// leftCommands returns the commands that the ended Claude process pid had
// started, by before, and that still run, by after.
func leftCommands(before, after []commandProc, pid int) []int {
	var left []int
	commands, _ := startedCommands(before, pid)
	for _, c := range commands {
		if slices.ContainsFunc(after, func(q commandProc) bool { return q.PID == c.PID && q.Group == c.Group && q.Command == c.Command }) {
			left = append(left, c.PID)
		}
	}
	return left
}
