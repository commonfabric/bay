package cli

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/commonfabric/bay/internal/docket"
	"github.com/commonfabric/bay/internal/engine"
	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/occupant"
	"github.com/commonfabric/bay/internal/transcript"
)

// areaIdle is how long after its last activity an area's session may be
// replaced by a new session, started from the record, instead of being
// told.
const areaIdle = 60 * time.Minute

// aliveWait is how long a new session has to show that it runs and holds
// its first instruction before it counts as not started.
var aliveWait = 90 * time.Second

// deskTarget is the tmux window of the desk, the session of the root.
const deskTarget = "_docket-desk:desk"

// Who a message to an area's session is from. The first instruction of a
// session started with it says so.
const (
	fromMike   = "mike"   // typed on the area's status page
	fromDocket = "docket" // a notice docket sends, such as new reports
	fromAgent  = "agent"  // anything else
)

// areaSession is what is known of the session of an area or of the desk.
type areaSession struct {
	Ref     string    // the area's primary bay, as dock/bay; "" for the desk and for an area with no bay
	Surface string    // the agent's surface in the bay, or ""
	Pane    string    // the agent's tmux pane, or "" when no agent runs
	Working bool      // the agent is busy, not waiting for input
	Active  time.Time // when the conversation last changed; zero when unknown
	State   string    // the bay's lifecycle state word, or ""
	// Login and Conversation are the agent's login folder and
	// conversation id, recorded on the area before the agent is closed.
	Login        string
	Conversation string
}

// recent reports whether the session was active less than areaIdle ago.
// A session whose activity is unknown counts as recent, so that it is told
// and never closed on a guess.
func (s areaSession) recent(now time.Time) bool {
	return s.Active.IsZero() || now.Sub(s.Active) < areaIdle
}

// name is how a notice names the session.
func (s areaSession) name() string {
	if s.Ref == "" {
		return "the desk"
	}
	return "the session in " + s.Ref
}

// tellResult is what came of a message to an area's session.
type tellResult struct {
	// OK is true when exactly one session holds the message: it was typed
	// into a session and left its input box, or a new session runs with it
	// as its first instruction.
	OK   bool
	Note string // what was done, in a line
}

// newSession is a session started for an area.
type newSession struct {
	Ref     string `json:"ref"` // dock/bay; "" for the desk
	Surface string `json:"surface"`
	Pane    string `json:"pane"`
}

// The kinds of attempt to give a message by starting a session.
const (
	kindType     = "type"      // typed into the area's session
	kindReplace  = "replace"   // a new session in the bay, then the old one closed
	kindStartIn  = "start-in"  // a session in a bay that has none
	kindStartBay = "start-bay" // a new bay with a session
	kindDesk     = "desk"      // the desk, which has no window
)

// The steps of an attempt. Each is written down before it is taken, so
// that a later run can tell how far an attempt that was stopped got, and
// continue it.
const (
	stepStarting   = "starting"    // the new session may have been started
	stepStarted    = "started"     // the new session is known
	stepCloseNew   = "closing-new" // the new session is being closed; then the old one is told
	stepRecording  = "recording"   // the old conversation may be recorded as ended
	stepClosingOld = "closing-old" // the old session may be closed
	stepRenaming   = "renaming"    // the old session is closed
)

// attempt is the state of an attempt to give a message by starting a
// session.
type attempt struct {
	Kind   string      `json:"kind"`
	Step   string      `json:"step"`
	Old    areaSession `json:"old"`    // the session being replaced, for kindReplace
	Before []string    `json:"before"` // the surfaces of the bay before the start
	New    newSession  `json:"new"`
	// Typing is set before the message is typed into Old, so that a later
	// run looks for it there before typing it again.
	Typing bool `json:"typing"`
}

// areaTeller tells the session of an area or the desk a line, and starts
// a session when none can be told. An area has one session at a time: a
// new session is kept only when the old one is closed.
type areaTeller struct {
	now     func() time.Time
	hasRole func() bool
	// find returns the area's session. An error means it cannot be known
	// whether the area has one.
	find func(area string) (areaSession, error)
	// tell types line into the session and reports whether the line left
	// its input box, and why not when it did not.
	tell func(s areaSession, line string) (why string, ok bool)
	// surfaces returns the surfaces of the bay ref and their panes.
	surfaces func(ref string) (map[string]string, error)
	// startIn starts an agent with prompt in the bay ref, beside what is
	// there.
	startIn func(ref, prompt string) error
	// startBay creates a bay for the area with an agent given prompt.
	startBay func(area, prompt string) error
	// startDesk starts the desk with prompt, when it has no window.
	startDesk func(prompt string) error
	// alive waits until the new session runs and its conversation holds
	// text, and says why not when it does not. Its last look is after its
	// time is up.
	alive func(n newSession, text string) error
	// quiet reports whether the session can be closed: it is doing nothing
	// and holds nothing, as far as can be read. why says what stopped it,
	// or what could not be read.
	quiet func(s areaSession) (ok bool, why string)
	// conversation returns the login folder and conversation of the
	// Claude process in pane, or "" when it cannot be read.
	conversation func(pane string) (login, id string)
	// record writes an event, "end" or "start", for the session's
	// conversation on the area's sessions list.
	record func(area string, s areaSession, event string) error
	// closeSurface closes a surface of the bay ref and confirms its pane
	// is gone.
	closeSurface func(ref, surface, pane string) error
	// closeDesk closes the desk's window and confirms it is gone.
	closeDesk func() error
	// rename gives the new surface the old one's name, so that the area's
	// session is found by the same name.
	rename func(ref, from, to string) error
	// holds reports whether the conversation of the Claude process in pane
	// holds a message whose whole text is text.
	holds func(pane, text string) bool
	// save writes the attempt down before its next step is taken.
	save func(a attempt) error
}

// tellArea gives line, from from, to the session of area, which is an
// area's name or docket.RootItem for the desk. resume is an attempt to
// give the same message that was stopped part-way, or nil.
func (t areaTeller) tellArea(area, line, from string, resume *attempt) (tellResult, error) {
	line = strings.TrimSpace(line)
	if err := checkMessage(line); err != nil {
		return tellResult{}, err
	}
	if !t.hasRole() {
		return tellResult{}, fmt.Errorf("%s is missing, so no area session is told or started; a draft is docs/design/area-session-role.md in the bay repository", areaRoleFile)
	}
	prompt := areaPrompt(area, line, from)
	if err := checkOpening(prompt); err != nil {
		return tellResult{}, err
	}
	if resume != nil && resume.Kind != "" {
		if r, ok := t.resume(area, line, prompt, *resume); ok {
			return r, nil
		}
	}
	s, err := t.find(area)
	if err != nil {
		return tellResult{}, fmt.Errorf("it cannot be known whether %s has a session, so none was told or started: %w", areaLabel(area), err)
	}
	now := t.now()
	desk := area == docket.RootItem
	switch {
	case s.Pane != "" && (desk || s.Working || s.recent(now)):
		// The desk is never replaced: it is Mike's own session.
		return t.told(attempt{Kind: kindType, Old: s}, line, ""), nil
	case s.Pane != "":
		if ok, why := t.quiet(s); !ok {
			return t.told(attempt{Kind: kindType, Old: s}, line, fmt.Sprintf("%s was last active %s ago and was kept, because %s; ", s.name(), ago(now, s.Active), why)), nil
		}
		return t.carry(area, line, prompt, attempt{Kind: kindReplace, Old: s}), nil
	case desk:
		return t.carry(area, line, prompt, attempt{Kind: kindDesk}), nil
	case s.Ref != "":
		return t.carry(area, line, prompt, attempt{Kind: kindStartIn, Old: areaSession{Ref: s.Ref}}), nil
	default:
		return t.carry(area, line, prompt, attempt{Kind: kindStartBay}), nil
	}
}

// resume continues an attempt to give the message that a run stopped
// part-way. It returns false when the attempt had started nothing, so the
// message is to be given from the top.
func (t areaTeller) resume(area, line, prompt string, a attempt) (tellResult, bool) {
	switch {
	case a.Typing && t.holds(a.Old.Pane, line):
		return tellResult{OK: true, Note: "told " + a.Old.name() + " (by an earlier run)"}, true
	case a.Typing:
		return t.told(a, line, ""), true
	case a.Step == "":
		return tellResult{}, false
	case a.Step == stepStarting:
		n, found, err := t.locate(area, a)
		switch {
		case err != nil:
			return tellResult{Note: "an earlier run may have started a session, which cannot be looked for: " + err.Error()}, true
		case !found:
			return tellResult{}, false
		}
		a.New, a.Step = n, stepStarted
	}
	return t.carry(area, line, prompt, a), true
}

// told types line into the attempt's old session, and says so after note.
func (t areaTeller) told(a attempt, line, note string) tellResult {
	s := a.Old
	a.Typing = true
	if err := t.save(a); err != nil {
		return tellResult{Note: note + s.name() + " was not told, because the progress of the message cannot be written: " + err.Error()}
	}
	if why, ok := t.tell(s, line); !ok {
		if note == "" {
			return tellResult{Note: s.name() + " was not told, because " + why}
		}
		return tellResult{Note: note + "it was not told either, because " + why}
	}
	if note == "" {
		return tellResult{OK: true, Note: "told " + s.name()}
	}
	return tellResult{OK: true, Note: note + "told it"}
}

// carry takes an attempt from its step to its end. Every way it can end
// leaves the area one session at most: the new one, once the old one is
// closed, or else the old one, told the message after the new one is
// closed.
func (t areaTeller) carry(area, line, prompt string, a attempt) tellResult {
	for {
		switch a.Step {
		case "":
			if a.Kind == kindReplace || a.Kind == kindStartIn {
				names, err := t.surfaces(a.Old.Ref)
				if err != nil {
					return t.keepOld(a, line, "the bay's surfaces cannot be read: "+err.Error())
				}
				a.Before = sortedKeys(names)
			}
			a.Step = stepStarting
			if err := t.save(a); err != nil {
				return t.keepOld(a, line, "the progress of the message cannot be written: "+err.Error())
			}
			var err error
			switch a.Kind {
			case kindReplace, kindStartIn:
				err = t.startIn(a.Old.Ref, prompt)
			case kindStartBay:
				err = t.startBay(area, prompt)
			case kindDesk:
				err = t.startDesk(prompt)
			}
			n, found, ferr := t.locate(area, a)
			switch {
			case found:
				a.New, a.Step = n, stepStarted
			case err != nil:
				return t.keepOld(a, line, "a new session could not be started: "+err.Error())
			case ferr != nil:
				return tellResult{Note: "a session was started, but cannot be found: " + ferr.Error()}
			default:
				return t.keepOld(a, line, "a new session was started, but does not appear")
			}
		case stepStarted:
			_ = t.save(a)
			if err := t.alive(a.New, prompt); err != nil {
				return t.closeNew(area, a, line, "the new session did not start: "+err.Error())
			}
			if a.Kind != kindReplace {
				return tellResult{OK: true, Note: "started " + newName(a.New)}
			}
			if ok, why := t.quiet(a.Old); !ok {
				return t.closeNew(area, a, line, why)
			}
			a.Step = stepRecording
		case stepRecording:
			_ = t.save(a)
			if err := t.record(area, a.Old, "end"); err != nil {
				return t.closeNew(area, a, line, "its conversation could not be recorded: "+err.Error())
			}
			a.Step = stepClosingOld
		case stepClosingOld:
			_ = t.save(a)
			if err := t.closeOld(a); err != nil {
				_ = t.record(area, a.Old, "start")
				return t.closeNew(area, a, line, "it could not be closed: "+err.Error())
			}
			a.Step = stepRenaming
		case stepRenaming:
			_ = t.save(a)
			note := fmt.Sprintf("started a new session in %s; the old one was last active %s ago and is closed", a.Old.Ref, ago(t.now(), a.Old.Active))
			if a.Old.Surface != "" && a.New.Surface != a.Old.Surface {
				if err := t.rename(a.Old.Ref, a.New.Surface, a.Old.Surface); err != nil {
					note += "; the new surface keeps the name " + a.New.Surface + ": " + err.Error()
				}
			}
			return tellResult{OK: true, Note: note}
		case stepCloseNew:
			return t.closeNew(area, a, line, "an earlier attempt was closing it")
		default:
			return tellResult{Note: "an earlier attempt stopped at a step this bay does not know: " + a.Step}
		}
	}
}

// locate finds the session an attempt started, if it did.
func (t areaTeller) locate(area string, a attempt) (newSession, bool, error) {
	switch a.Kind {
	case kindReplace, kindStartIn:
		names, err := t.surfaces(a.Old.Ref)
		if err != nil {
			return newSession{}, false, err
		}
		for _, name := range sortedKeys(names) {
			if !slices.Contains(a.Before, name) {
				return newSession{Ref: a.Old.Ref, Surface: name, Pane: names[name]}, true, nil
			}
		}
		return newSession{}, false, nil
	}
	s, err := t.find(area)
	if err != nil || s.Pane == "" {
		return newSession{}, false, err
	}
	return newSession{Ref: s.Ref, Surface: s.Surface, Pane: s.Pane}, true, nil
}

// closeNew closes the session an attempt started, so that the area keeps
// one session, records its conversation as ended so that it can be
// resumed, and then tells the old session, if there is one. A new session
// that cannot be closed may hold the message, so the old one is then not
// told.
func (t areaTeller) closeNew(area string, a attempt, line, why string) tellResult {
	a.Step = stepCloseNew
	_ = t.save(a)
	ns := areaSession{Ref: a.New.Ref, Surface: a.New.Surface, Pane: a.New.Pane}
	ns.Login, ns.Conversation = t.conversation(a.New.Pane)
	// A run that stopped while closing it may have closed it.
	var err error
	if a.Kind == kindDesk {
		var s areaSession
		if s, err = t.find(docket.RootItem); err == nil && s.Pane == a.New.Pane {
			err = t.closeDesk()
		}
	} else {
		var names map[string]string
		if names, err = t.surfaces(a.New.Ref); err == nil {
			if _, ok := names[a.New.Surface]; ok {
				err = t.closeSurface(a.New.Ref, a.New.Surface, a.New.Pane)
			}
		}
	}
	if err != nil {
		return tellResult{Note: fmt.Sprintf("%s was started, but %s; it could not be closed (%v), and may hold the message, so no other session was told", newName(a.New), why, err)}
	}
	if ns.Conversation != "" {
		_ = t.record(area, ns, "end")
	}
	return t.keepOld(a, line, fmt.Sprintf("%s, started for this message, was closed, because %s", newName(a.New), why))
}

// closeOld closes the old session of a replacement, unless a run that
// stopped while closing it did so.
func (t areaTeller) closeOld(a attempt) error {
	names, err := t.surfaces(a.Old.Ref)
	if err != nil {
		return err
	}
	if _, ok := names[a.Old.Surface]; !ok {
		return nil
	}
	return t.closeSurface(a.Old.Ref, a.Old.Surface, a.Old.Pane)
}

// keepOld tells the old session of an attempt, when it has one, after the
// attempt ended without a new session.
func (t areaTeller) keepOld(a attempt, line, why string) tellResult {
	if a.Kind != kindReplace {
		return tellResult{Note: "no session holds the message: " + why}
	}
	return t.told(a, line, fmt.Sprintf("%s was kept: %s; ", a.Old.name(), why))
}

// newName is how a notice names a session an attempt started.
func newName(n newSession) string {
	switch {
	case n.Ref == "":
		return "the desk"
	case n.Surface != "":
		return "a session in " + n.Ref + " (" + n.Surface + ")"
	}
	return "a session in " + n.Ref
}

// sortedKeys returns the keys of m in order.
func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// areaLabel is how a notice names an area or the desk.
func areaLabel(area string) string {
	if area == docket.RootItem {
		return "the desk"
	}
	return "the area " + area
}

// checkMessage says why a line cannot be given to an agent's session, or
// returns nil when it can. A line that begins with "/" or "!" would be run
// by Claude Code as a command, and a control character or line separator
// would end or alter the line.
func checkMessage(line string) error {
	switch {
	case line == "":
		return errors.New("there is nothing to tell")
	case strings.HasPrefix(line, "/"), strings.HasPrefix(line, "!"):
		return fmt.Errorf("the message begins with %q, which the session would run as a command", line[:1])
	case len(shellQuote(line)) > openingLimit:
		return fmt.Errorf("the message has %d bytes when quoted, and the most is %d", len(shellQuote(line)), openingLimit)
	}
	for _, r := range line {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) || r == ' ' || r == ' ' {
			return errors.New("the message holds a control character or a line break")
		}
	}
	return nil
}

// ago writes how long before now a time was, in whole minutes or hours.
func ago(now, then time.Time) string {
	d := now.Sub(then)
	if d < time.Hour {
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}
	return fmt.Sprintf("%dh", int(d.Hours()))
}

// findAreaSession finds the session of an area or of the desk. An area
// has no session only when its primary bay, if it has one, holds no agent
// surface. Anything else that cannot be read is an error.
func findAreaSession(area string) (areaSession, error) {
	if area == docket.RootItem {
		return findDeskSession()
	}
	eng, err := newEngine()
	if err != nil {
		return areaSession{}, err
	}
	m, err := eng.LoadManifest()
	if err != nil {
		return areaSession{}, err
	}
	stateDir, err := docket.StateDir()
	if err != nil {
		return areaSession{}, err
	}
	items, err := docket.LoadItems(stateDir)
	if err != nil {
		return areaSession{}, err
	}
	renames := docket.Renames(items)
	var s areaSession
	for _, b := range docket.BayLinksFromManifest(m) {
		if b.Role == "" && docket.Renamed(b.Item, renames) == area {
			s.Ref = b.Ref
			break
		}
	}
	if s.Ref == "" {
		return s, nil
	}
	dock, bayID, _ := strings.Cut(s.Ref, "/")
	var bay *manifest.Bay
	if d := m.FindDock(dock); d != nil {
		bay = d.FindBayByID(bayID)
	}
	if bay == nil {
		return areaSession{}, fmt.Errorf("bay %s is not in bay's record", s.Ref)
	}
	s.State = bay.State
	res, err := runWho(eng, occupant.RealSystem{}, dock+":"+bayID)
	if err != nil {
		return areaSession{}, fmt.Errorf("bay who %s: %w", s.Ref, err)
	}
	if res.Agent == "" {
		// No pane of the bay runs Claude. That is no session only when
		// every pane could be read and no other agent runs in one.
		return s, noOtherAgent(eng, m.FindDock(dock), bay)
	}
	if !res.Occupied || res.Pane == "" {
		return areaSession{}, fmt.Errorf("a Claude process runs in %s, but cannot be read: %s", s.Ref, res.Reason)
	}
	s.Surface, s.Pane, s.Working = res.Surface, res.Pane, res.Status == "busy"
	s.Login, s.Conversation = res.Login, res.SessionID
	if home, err := os.UserHomeDir(); err == nil {
		if path, err := transcript.FindClaudeSession(home, res.SessionID); err == nil {
			if info, err := os.Stat(path); err == nil {
				s.Active = info.ModTime()
			}
		}
	}
	return s, nil
}

// noOtherAgent says, as an error, why a bay in which no pane runs Claude
// may still hold an agent's session: a surface whose pane is not live, as
// after tmux restarts, or an agent surface whose program is not Claude.
func noOtherAgent(eng *engine.Engine, dock *manifest.Dock, bay *manifest.Bay) error {
	pids, err := eng.LiveSurfacePanePIDs(dock, bay)
	if err != nil {
		return err
	}
	for _, sf := range bay.Surfaces {
		if sf.Tmux != nil && pids[sf.Name] == 0 {
			return fmt.Errorf("the pane of surface %s of %s:%s is not live", sf.Name, dock.Name, bay.ID)
		}
		if sf.Type != manifest.SurfaceTypeAgent || sf.Agent == nil {
			continue
		}
		info, ok := eng.Config.ResolveAgent(*sf.Agent)
		if fields := strings.Fields(info.Command); !ok || len(fields) == 0 || filepath.Base(fields[0]) != "claude" {
			return fmt.Errorf("surface %s of %s:%s runs the agent %s, which is not Claude", sf.Name, dock.Name, bay.ID, *sf.Agent)
		}
	}
	return nil
}

// findDeskSession finds the desk's pane and when its window was last
// active. The desk has no session only when tmux says its window does not
// exist.
func findDeskSession() (areaSession, error) {
	if _, err := realTmux("has-session", "-t", "="+strings.SplitN(deskTarget, ":", 2)[0]); err != nil {
		if _, lerr := realTmux("list-sessions"); lerr != nil && !strings.Contains(lerr.Error(), "no server running") {
			return areaSession{}, fmt.Errorf("tmux cannot be asked: %w", lerr)
		}
		return areaSession{}, nil
	}
	out, err := realTmux("list-windows", "-t", "="+strings.SplitN(deskTarget, ":", 2)[0], "-F", "#{window_name}\t#{pane_id}\t#{window_activity}")
	if err != nil {
		return areaSession{}, fmt.Errorf("tmux cannot list the desk's windows: %w", err)
	}
	for _, row := range strings.Split(strings.TrimSpace(out), "\n") {
		f := strings.Split(row, "\t")
		if len(f) != 3 || f[0] != strings.SplitN(deskTarget, ":", 2)[1] {
			continue
		}
		s := areaSession{Pane: f[1]}
		if sec, err := strconv.ParseInt(f[2], 10, 64); err == nil && sec > 0 {
			s.Active = time.Unix(sec, 0)
		}
		if proc, err := processOf(s.Pane); err == nil {
			s.Login, s.Conversation = proc.Login, proc.Conversation
			s.Working = proc.Status == "busy"
		}
		return s, nil
	}
	return areaSession{}, nil
}

// tellPane types line into the session's pane with the sender the status
// page uses for answers, then checks that the line left the input box.
func tellPane(s areaSession, line string) (string, bool) {
	if why, ok := typeInto(s.Pane, line, realTmux); !ok {
		return why, false
	}
	time.Sleep(1500 * time.Millisecond)
	screen, err := realTmux("capture-pane", "-p", "-e", "-t", s.Pane)
	if err != nil {
		return "it was typed, but whether it left the input box cannot be read: " + err.Error(), false
	}
	if box, typed := inputBox(screen); box && typed {
		return "it was typed, but the line is still in its input box", false
	}
	return "", true
}

// realAreaTeller is the teller that acts on bay, tmux and docket.
func realAreaTeller() areaTeller {
	return areaTeller{
		now:      time.Now,
		hasRole:  hasAreaRole,
		find:     findAreaSession,
		tell:     tellPane,
		quiet:    quietSession,
		record:   recordSession,
		alive:    waitAlive,
		surfaces: surfaceNames,
		startIn:  startAgentIn,
		startBay: startAreaBay,
		conversation: func(pane string) (string, string) {
			proc, err := processOf(pane)
			if err != nil {
				return "", ""
			}
			return proc.Login, proc.Conversation
		},
		startDesk: func(prompt string) error {
			command := os.Getenv("DOCKET_DESK_COMMAND")
			if command == "" {
				command = "claude"
			}
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			out, err := exec.CommandContext(ctx, "docket", "desk", "--no-switch", "--command", command+" "+shellQuote(prompt)).CombinedOutput()
			if err != nil {
				return fmt.Errorf("docket desk: %s", strings.TrimSpace(string(out)))
			}
			return nil
		},
		closeDesk: func() error {
			if _, err := realTmux("kill-window", "-t", "="+deskTarget); err != nil {
				return err
			}
			if s, err := findDeskSession(); err != nil || s.Pane != "" {
				return errors.New("the desk's window is still there")
			}
			return nil
		},
		closeSurface: func(ref, surface, pane string) error {
			eng, err := newEngine()
			if err != nil {
				return err
			}
			dock, bay, _ := strings.Cut(ref, "/")
			// Without force, a bay this would leave empty is given bay's
			// grace period before it closes, not closed at once.
			if err := eng.SurfaceClose(dock, bay, surface, false); err != nil {
				return err
			}
			// SurfaceClose does not report a failure to kill the pane.
			if pane != "" {
				if out, err := realTmux("display-message", "-p", "-t", pane, "#{pane_id}"); err == nil && strings.TrimSpace(out) == pane {
					return fmt.Errorf("its pane %s is still there", pane)
				}
			}
			return nil
		},
		rename: func(ref, from, to string) error {
			eng, err := newEngine()
			if err != nil {
				return err
			}
			dock, bay, _ := strings.Cut(ref, "/")
			return eng.SurfaceRename(dock, bay, from, to)
		},
		holds: conversationHolds,
		save:  func(attempt) error { return nil },
	}
}

// startAgentIn adds an agent surface with prompt to the bay ref, as a
// split of its window, so that no tmux client changes window.
func startAgentIn(ref, prompt string) error {
	eng, err := newEngine()
	if err != nil {
		return err
	}
	dock, bay, _ := strings.Cut(ref, "/")
	return runSurfaceNew(eng, dock, bay, surfaceNewOpts{Type: manifest.SurfaceTypeAgent, SplitDir: "h", Prompt: prompt})
}

// surfaceNames returns the surfaces of the bay ref, of every type, and
// their panes.
func surfaceNames(ref string) (map[string]string, error) {
	eng, err := newEngine()
	if err != nil {
		return nil, err
	}
	m, err := eng.LoadManifest()
	if err != nil {
		return nil, err
	}
	dock, bayID, _ := strings.Cut(ref, "/")
	d := m.FindDock(dock)
	if d == nil {
		return nil, fmt.Errorf("unknown dock %q", dock)
	}
	bay := d.FindBayByID(bayID)
	if bay == nil {
		return nil, fmt.Errorf("bay %s is not in bay's record", ref)
	}
	out := map[string]string{}
	for _, s := range bay.Surfaces {
		pane := ""
		if s.Tmux != nil {
			pane = s.Tmux.PaneID
		}
		out[s.Name] = pane
	}
	return out, nil
}

// startAreaBay starts the area's session in a new bay in the dock bay
// start offers.
func startAreaBay(area, prompt string) error {
	var out strings.Builder
	s, err := newStarter(&out)
	if err != nil {
		return err
	}
	dock := s.offeredDock(area)
	if dock == "" {
		return fmt.Errorf("no dock is offered for %s; start its session with bay start %s --dock <dock>", area, area)
	}
	return s.startWith(area, dock, "", "", prompt)
}

// waitAlive waits until the new session's Claude process runs in its pane
// and its conversation's file holds text. Its last look is after
// aliveWait has passed, so a wait that was itself held up, as a stopped
// process is, still sees a session that started meanwhile.
func waitAlive(n newSession, text string) error {
	until := time.Now().Add(aliveWait)
	for {
		why, ok := aliveNow(n, text)
		if ok {
			return nil
		}
		if why == "its pane closed" || time.Now().After(until) {
			return fmt.Errorf("after %s %s", aliveWait, why)
		}
		time.Sleep(time.Second)
	}
}

// aliveNow reports whether the session's Claude process runs in its pane
// and its conversation's file holds text as a whole message, and why not.
func aliveNow(n newSession, text string) (string, bool) {
	if n.Pane != "" {
		if out, err := realTmux("display-message", "-p", "-t", n.Pane, "#{pane_id}"); err != nil || strings.TrimSpace(out) != n.Pane {
			return "its pane closed", false
		}
	}
	proc, err := processOf(n.Pane)
	if err != nil || proc.Conversation == "" {
		return "no Claude process has reported itself in its pane", false
	}
	if !processRunning(proc.PID) {
		return "its Claude process exited", false
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err.Error(), false
	}
	path, err := transcript.FindClaudeSession(home, proc.Conversation)
	if err != nil {
		return "its conversation's file is not there yet", false
	}
	if data, err := os.ReadFile(path); err == nil && holdsMessage(data, text) {
		return "", true
	}
	return "its conversation does not hold the message yet", false
}

// conversationHolds reports whether the conversation of the Claude process
// in pane holds a message whose whole text is text.
func conversationHolds(pane, text string) bool {
	proc, err := processOf(pane)
	if err != nil {
		return false
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return false
	}
	path, err := transcript.FindClaudeSession(home, proc.Conversation)
	if err != nil {
		return false
	}
	data, err := os.ReadFile(path)
	return err == nil && holdsMessage(data, text)
}

// holdsMessage reports whether a conversation's file holds a message whose
// whole text is text: the value of a "content" or "text" field, so that a
// short message is not found inside a longer one.
func holdsMessage(data []byte, text string) bool {
	q := jsonText(text)
	for _, key := range []string{`"content":"`, `"text":"`} {
		if bytes.Contains(data, append(append([]byte(key), q...), '"')) {
			return true
		}
	}
	return false
}

// jsonText is text as it appears inside a JSON string that Claude Code
// writes: quotes, backslashes and control characters escaped, and "<",
// ">" and "&" left as they are.
func jsonText(text string) []byte {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(text)
	return bytes.TrimSuffix(bytes.TrimPrefix(bytes.TrimSpace(b.Bytes()), []byte(`"`)), []byte(`"`))
}

// processRunning reports whether the process pid exists.
func processRunning(pid int) bool {
	return pid > 0 && syscall.Kill(pid, 0) == nil
}

// --- The command and the record of what it did ---

// tellStatus is what bay docket tell writes about the last message to an
// area, so that a status page, including one started after the message
// was sent, can show what came of it.
type tellStatus struct {
	ID   string `json:"id"`
	Area string `json:"area"`
	Text string `json:"text"`
	From string `json:"from"`
	At   int64  `json:"at"`  // when it was sent, unix seconds
	PID  int    `json:"pid"` // the process giving it
	// Done is false while the message is being given; OK and Note are set
	// when it is done.
	Done bool   `json:"done"`
	OK   bool   `json:"ok"`
	Note string `json:"note"`
	// Attempt is how far giving the message got, while it is not done.
	Attempt *attempt `json:"attempt,omitempty"`
}

// tellDir is where the status of each area's last message and its lock
// are kept.
func tellDir() string { return filepath.Join(bayPaths().DataDir, "area-tell") }

// tellFile is the area's file with the ending ext: ".json" for its last
// message, ".unsent.json" for the last message from the page that was not
// given, and ".lock" for its lock.
func tellFile(area, ext string) string { return filepath.Join(tellDir(), area+ext) }

// readTellStatus returns the status of the last message to area.
func readTellStatus(area string) (tellStatus, bool) {
	return readTellFile(area, ".json")
}

// readTellFile returns the status in the area's file with the ending ext.
func readTellFile(area, ext string) (tellStatus, bool) {
	data, err := os.ReadFile(tellFile(area, ext))
	if err != nil {
		return tellStatus{}, false
	}
	var st tellStatus
	if json.Unmarshal(data, &st) != nil || st.Area != area {
		return tellStatus{}, false
	}
	return st, true
}

// writeTellStatus replaces the status of the last message to its area.
func writeTellStatus(st tellStatus) error {
	return writeTellFile(st, ".json")
}

// writeTellFile replaces the area's file with the ending ext with st.
func writeTellFile(st tellStatus, ext string) error {
	if err := os.MkdirAll(tellDir(), 0o755); err != nil {
		return err
	}
	data, _ := json.Marshal(st)
	tmp := tellFile(st.Area, fmt.Sprintf("%s.%d.tmp", ext, os.Getpid()))
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, tellFile(st.Area, ext)); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

// removeStaleTemps removes the area's half-written files whose writer has
// ended.
func removeStaleTemps(area string) {
	files, _ := filepath.Glob(tellFile(area, ".*.tmp"))
	for _, f := range files {
		parts := strings.Split(filepath.Base(f), ".")
		if len(parts) < 3 {
			continue
		}
		if pid, err := strconv.Atoi(parts[len(parts)-2]); err == nil && !processRunning(pid) {
			os.Remove(f)
		}
	}
}

// tellLockWait is how long a message waits for an earlier message to the
// same area to be given.
const tellLockWait = 5 * time.Minute

// holdTellLock takes the area's lock, waiting for a message being given to
// it, and returns the function that lets it go.
func holdTellLock(area string) (func(), error) {
	if err := os.MkdirAll(tellDir(), 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(tellFile(area, ".lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	until := time.Now().Add(tellLockWait)
	for {
		if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err == nil {
			return func() { f.Close() }, nil
		}
		if time.Now().After(until) {
			f.Close()
			return nil, fmt.Errorf("another message to %s has been in progress for %s", areaLabel(area), tellLockWait)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// newTellID returns an id for one message.
func newTellID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// runTell gives the message under the area's lock, and records its
// progress and its outcome in the area's status file. A message whose id
// is already done is not given again. A message that an earlier run
// stopped giving part-way is finished first: holding the lock means that
// run has ended.
func runTell(t areaTeller, area, text, from, id string) (tellResult, error) {
	release, err := holdTellLock(area)
	if err != nil {
		return tellResult{}, err
	}
	defer release()
	removeStaleTemps(area)
	if st, ok := readTellStatus(area); ok && !st.Done {
		resume := st.Attempt
		if resume == nil {
			resume = &attempt{}
		}
		r, err := giveTell(t, st, resume)
		if st.ID == id {
			return r, err
		}
	}
	if st, ok := readTellStatus(area); ok && st.ID == id && st.Done {
		return tellResult{OK: st.OK, Note: st.Note + " (given earlier)"}, nil
	}
	return giveTell(t, tellStatus{ID: id, Area: area, Text: text, From: from, At: time.Now().Unix()}, nil)
}

// giveTell gives the message of st, or continues giving it from resume,
// and records each step and the outcome in the area's status file.
func giveTell(t areaTeller, st tellStatus, resume *attempt) (tellResult, error) {
	st.PID, st.Done = os.Getpid(), false
	if err := writeTellStatus(st); err != nil {
		return tellResult{}, fmt.Errorf("the progress of the message cannot be written: %w", err)
	}
	t.save = func(a attempt) error {
		st.Attempt = &a
		return writeTellStatus(st)
	}
	if resume != nil && resume.Kind == "" && resume.Step == "" {
		// The earlier run ended before it took any step.
		resume = nil
	}
	r, err := t.tellArea(st.Area, st.Text, st.From, resume)
	st.Done, st.OK, st.Note, st.Attempt = true, r.OK, r.Note, nil
	if err != nil {
		st.Note = err.Error()
	}
	_ = writeTellStatus(st)
	if st.From == fromMike {
		if st.OK {
			os.Remove(tellFile(st.Area, ".unsent.json"))
		} else {
			_ = writeTellFile(st, ".unsent.json")
		}
	}
	return r, err
}

func newDocketTellCmd() *cobra.Command {
	var from, id string
	cmd := &cobra.Command{
		Use:   "tell <area> <text>",
		Short: "Give a line to an area's session, or start a session with it",
		Long: `Tell gives a line to the session of a docket area, or of the desk when
the area is _root. It exits 0 only when exactly one session holds the line.

A session that is working, or was active in the last 60 minutes, has the
line typed into it. An older one is replaced only when it is plainly doing
nothing: a new session is started from the area's record with the line,
and the old one is closed once the new one runs and holds the line. The
desk is never replaced. An area with no session gets one.

--from says who the line is from: mike (the area's status page), docket
(a notice), or agent (the default). A new session's first instruction
says so. Messages to one area are given one at a time; --id names a
message, so that running it again does not give it twice.`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			switch from {
			case fromMike, fromDocket, fromAgent:
			default:
				return fmt.Errorf("--from is mike, docket or agent, not %q", from)
			}
			stateDir, err := docket.StateDir()
			if err != nil {
				return err
			}
			items, err := docket.LoadItems(stateDir)
			if err != nil {
				return err
			}
			area := docket.Renamed(args[0], docket.Renames(items))
			if item, ok := items[area]; !ok || item.Kind != "area" && area != docket.RootItem {
				return fmt.Errorf("%s is not an area in docket", args[0])
			}
			if id == "" {
				id = newTellID()
			}
			r, err := runTell(realAreaTeller(), area, args[1], from, id)
			if err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), r.Note)
			if !r.OK {
				return errNoSessionTold
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&from, "from", fromAgent, "who the line is from: mike, docket or agent")
	cmd.Flags().StringVar(&id, "id", "", "an id for the message, so that a rerun does not give it twice")
	return cmd
}

// errNoSessionTold is the error of a tell that no session took.
var errNoSessionTold = errors.New("no session holds the message")

// sendTell starts bay docket tell for a message, in a process of its own
// that the page's ending does not stop.
func sendTell(area, text, id, from string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(self, "docket", "tell", "--from", from, "--id", id, "--", area, text)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

// --- The lines the status page shows ---

// areaSessionLines are the lines an area's page or the desk's page shows
// about its session, its last message, the last message from the page
// that was not given when that is an earlier one, and its reports.
func areaSessionLines(area string, s areaSession, found bool, last, unsent tellStatus, reports int, now time.Time) []string {
	desk := area == docket.RootItem
	who := "area session: "
	if desk {
		who = "desk session: "
	}
	var state string
	switch {
	case !found:
		state = who + "not known yet"
	case s.Pane == "" && desk:
		state = "no desk session; t starts one"
	case s.Pane == "" && s.Ref == "":
		state = "no area session; t starts one"
	case s.Pane == "":
		state = "no agent in " + s.Ref + "; t starts one"
	case s.Working:
		state = who + "working"
	case s.Active.IsZero():
		state = who + "waiting"
	case s.recent(now) || desk:
		state = who + "waiting, active " + ago(now, s.Active) + " ago"
	default:
		state = who + "waiting, active " + ago(now, s.Active) + " ago; t may start a new one"
	}
	lines := []string{state}
	if last.Area == area && last.At > 0 {
		at := time.Unix(last.At, 0).Format("15:04")
		switch {
		case last.stopped():
			lines = append(lines, "message of "+at+": the process giving it stopped part-way; it is being continued")
		case !last.Done:
			lines = append(lines, "message of "+at+": being given")
		case last.OK:
			lines = append(lines, "message of "+at+": "+last.Note)
		case last.From == fromMike:
			lines = append(lines, "message of "+at+" not given: "+last.Note+"; t types it again")
		default:
			lines = append(lines, "message of "+at+" not given: "+last.Note)
		}
	}
	if unsent.ID != "" && unsent.ID != last.ID {
		lines = append(lines, "earlier message of "+time.Unix(unsent.At, 0).Format("15:04")+" not given: "+unsent.Note+"; t types it again")
	}
	switch {
	case reports == 1:
		lines = append(lines, "1 report")
	case reports > 1:
		lines = append(lines, fmt.Sprintf("%d reports", reports))
	}
	return lines
}

// stopped reports whether the process giving the message ended before it
// was given.
func (st tellStatus) stopped() bool {
	return !st.Done && st.PID > 0 && !processRunning(st.PID)
}

// pageSessionLines are the session lines of the page of name, or nil when
// it is not an area's page or the desk's. sent is the message the page
// last gave to the session, if any.
func pageSessionLines(stateDir string, items map[string]docket.Item, name string, sent tellStatus) []string {
	if item, ok := items[name]; !ok || item.Kind != "area" && name != docket.RootItem {
		return nil
	}
	s, found := areaSessions.get(name)
	reports, _ := docket.UnhandledReports(stateDir, name)
	unsent, _ := readTellFile(name, ".unsent.json")
	return areaSessionLines(name, s, found, lastMessage(name, sent, time.Now()), unsent, reports, time.Now())
}

// sentSilence is how long a page waits to hear of a message it gave
// before it says that nothing was heard.
var sentSilence = tellLockWait + aliveWait + time.Minute

// lastMessage is what is known of the last message to area: the status
// bay docket tell wrote, or the message sent from this page while no
// status names it yet.
func lastMessage(area string, sent tellStatus, now time.Time) tellStatus {
	st, ok := readTellStatus(area)
	if sent.ID != "" && sent.Area == area && (!ok || st.ID != sent.ID) {
		st = sent
		if !st.Done && now.Sub(time.Unix(st.At, 0)) > sentSilence {
			st.Done, st.Note = true, "bay docket tell has said nothing of it"
		}
	}
	return st
}

// unsentMessage is the last message typed on a status page to area that
// was not given, or "".
func unsentMessage(area string, sent tellStatus) string {
	if st := lastMessage(area, sent, time.Now()); st.Done && !st.OK && st.From == fromMike {
		return st.Text
	}
	if st, ok := readTellFile(area, ".unsent.json"); ok {
		return st.Text
	}
	return ""
}

// continueStopped starts bay docket tell again for the area's last
// message when the process giving it stopped part-way, so that it carries
// on from the step it reached. continued holds the messages already
// continued, so that each is continued once.
func continueStopped(area string, continued map[string]bool) {
	st, ok := readTellStatus(area)
	if !ok || !st.stopped() || continued[st.ID] {
		return
	}
	continued[st.ID] = true
	_ = sendTell(area, st.Text, st.ID, st.From)
}

// areaSessionCache looks for each area's session in the background and
// keeps what it last found, so that building a page, every two seconds,
// never waits for bay who.
type areaSessionCache struct {
	mu      sync.Mutex
	at      map[string]time.Time
	found   map[string]areaSession
	looking map[string]bool
}

var areaSessions areaSessionCache

const areaSessionFresh = 10 * time.Second

// get returns what was last found of the area's session, and whether
// anything was; when that is older than areaSessionFresh it starts a new
// look.
func (c *areaSessionCache) get(area string) (areaSession, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.at == nil {
		c.at, c.found, c.looking = map[string]time.Time{}, map[string]areaSession{}, map[string]bool{}
	}
	at, seen := c.at[area]
	if (!seen || time.Since(at) >= areaSessionFresh) && !c.looking[area] {
		c.looking[area] = true
		go func() {
			s, err := findAreaSession(area)
			c.mu.Lock()
			defer c.mu.Unlock()
			c.looking[area] = false
			if err != nil {
				delete(c.at, area)
				delete(c.found, area)
				return
			}
			c.at[area], c.found[area] = time.Now(), s
		}()
	}
	s, ok := c.found[area]
	return s, ok
}

// forget makes the next get look for the area's session again.
func (c *areaSessionCache) forget(area string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.at, area)
}

// isAreaPage reports whether the page of name belongs to an area or the
// desk.
func isAreaPage(stateDir, name string) bool {
	if name == docket.RootItem {
		return true
	}
	items, err := docket.LoadItems(stateDir)
	if err != nil {
		return false
	}
	item, ok := items[docket.Renamed(name, docket.Renames(items))]
	return ok && item.Kind == "area"
}

// pageRenames reads the old names of docket's items, for a page whose
// item may have been renamed since it opened.
func pageRenames(stateDir string) map[string]string {
	items, err := docket.LoadItems(stateDir)
	if err != nil {
		return nil
	}
	return docket.Renames(items)
}

// --- Whether an old session can be closed ---

// busyStates are the bay lifecycle states in which the person is judging
// or trying the work, so its session must stay.
var busyStates = map[string]bool{"judging": true, "trying": true}

// quietSession reports whether the session can be closed without losing
// work: its bay is not being judged or tried, its process says it is idle,
// and its screen is one known to mean that nothing runs and nothing is
// asked. Anything that cannot be read, or is not known, counts against
// closing.
func quietSession(s areaSession) (bool, string) {
	if busyStates[s.State] {
		return false, "its bay's state is " + s.State
	}
	if s.Conversation == "" || s.Login == "" {
		return false, "its conversation is not known"
	}
	proc, err := processOf(s.Pane)
	if err != nil {
		return false, "its process status cannot be read: " + err.Error()
	}
	if proc.Conversation != s.Conversation {
		return false, "its pane now runs another conversation"
	}
	if proc.Status != "idle" {
		return false, "its process status is " + proc.Status
	}
	screen, err := realTmux("capture-pane", "-p", "-e", "-t", s.Pane)
	if err != nil {
		return false, "its screen cannot be read: " + err.Error()
	}
	if mode, err := realTmux("display-message", "-p", "-t", s.Pane, "#{pane_in_mode}"); err != nil || strings.TrimSpace(mode) != "0" {
		return false, "its pane is in tmux's copy mode, or its mode cannot be read"
	}
	return screenQuiet(screen)
}

// quietFooterParts are the parts of Claude Code's footer, between " · "
// or wide gaps, that are known to mean nothing runs beside the
// conversation. They were read from Claude Code 2.1.334 in auto mode on
// 2026-12-02. A footer with any other part is not known to be quiet.
var quietFooterParts = []*regexp.Regexp{
	regexp.MustCompile(`^(-- INSERT -- )?⏵⏵ auto mode on( \(shift\+tab to cycle\))?$`),
	regexp.MustCompile(`^PR #\d+$`),
	regexp.MustCompile(`^← \d+ agents?$`),
	regexp.MustCompile(`^\? for shortcuts$`),
	regexp.MustCompile(`^new task\? /clear to save [\d.]+k? to.*$`),
	regexp.MustCompile(`^✔ Update installed$`),
	regexp.MustCompile(`^/restart to apply$`),
}

// footerSplit separates the parts of a footer line.
var footerSplit = regexp.MustCompile(` · |\s{3,}`)

// screenQuiet reports whether a session's screen, captured with its
// styles, shows an empty input box and a footer made only of parts known
// to mean that nothing runs.
func screenQuiet(screen string) (bool, string) {
	box, typed, below := inputBoxLines(screen)
	switch {
	case !box:
		return false, "it shows no input box, so it may be asking something"
	case typed:
		return false, "its input box holds typed text"
	}
	parts := 0
	for _, l := range below {
		for _, part := range footerSplit.Split(strings.TrimSpace(stripStyles(l)), -1) {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			parts++
			known := false
			for _, re := range quietFooterParts {
				if re.MatchString(part) {
					known = true
					break
				}
			}
			if !known {
				return false, "its footer shows " + strconv.Quote(part) + ", which is not known to mean it is quiet"
			}
		}
	}
	if parts == 0 {
		return false, "its footer cannot be read"
	}
	return true, ""
}

// processRecord is what Claude Code writes for a running process in
// <login>/sessions/<pid>.json.
type processRecord struct {
	PID          int    `json:"pid"`
	Tmux         string `json:"tmux"`      // session:@window.%pane
	Status       string `json:"status"`    // "idle", "busy", or "shell" while background shells run
	Conversation string `json:"sessionId"` // the conversation's id
	Login        string `json:"-"`         // the login folder the file is in
}

// processOf returns the record of the one Claude Code process whose tmux
// pane is pane.
func processOf(pane string) (processRecord, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return processRecord{}, err
	}
	files, _ := filepath.Glob(filepath.Join(home, ".claude*", "sessions", "*.json"))
	var found []processRecord
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		var rec processRecord
		if json.Unmarshal(data, &rec) != nil || !strings.HasSuffix(rec.Tmux, "."+pane) {
			continue
		}
		if rec.PID > 0 && !processRunning(rec.PID) {
			continue
		}
		rec.Login = filepath.Dir(filepath.Dir(f))
		found = append(found, rec)
	}
	switch {
	case len(found) == 0:
		return processRecord{}, errors.New("no process file names its pane")
	case len(found) > 1:
		return processRecord{}, errors.New("more than one process file names its pane")
	case found[0].Status == "":
		return processRecord{}, errors.New("its process file gives no status")
	}
	return found[0], nil
}

// recordSession writes event, "end" or "start", for the session's
// conversation on the area's sessions list, at the present time, with its
// bay and surface.
func recordSession(area string, s areaSession, event string) error {
	args := []string{"session", area, event, "--program", "claude", "--login", s.Login, "--id", s.Conversation}
	if s.Ref != "" {
		_, bay, _ := strings.Cut(s.Ref, "/")
		args = append(args, "--bay", bay)
		if s.Surface != "" {
			args = append(args, "--pane", s.Surface)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "docket", args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("docket session: %s", strings.TrimSpace(string(out)+" "+err.Error()))
	}
	return nil
}
