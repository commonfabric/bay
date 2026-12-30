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
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/commonfabric/bay/internal/config"
	"github.com/commonfabric/bay/internal/docket"
	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/occupant"
	"github.com/commonfabric/bay/internal/transcript"
)

// aliveWait is how long a new session has to show that it holds its first
// instruction before the message counts as not known to have arrived.
var aliveWait = 90 * time.Second

// resumeLimit is how old an unfinished message may be for a later run to
// finish it. An older one is reported, not given.
const resumeLimit = 10 * time.Minute

// deskTarget is the tmux window of the desk, the session of the root.
const deskTarget = "_docket-desk:desk"

// Who a message to an area's session is from. The first instruction of a
// session started with it says so.
const (
	fromMike   = "mike"   // typed by the person
	fromDocket = "docket" // a notice docket sends, such as new reports
	fromAgent  = "agent"  // anything else
)

// areaSession is what is known of the session of an area or of the desk.
type areaSession struct {
	Ref     string    // the area's primary bay, as dock/bay; "" for the desk and for an area with no bay
	Surface string    // the surface bay records for the session's pane, or ""
	Several bool      // more than one pane of the bay runs an agent
	Pane    string    // the session's tmux pane, or "" when no Claude runs
	Working bool      // the session is busy, not waiting for input
	Active  time.Time // when the conversation last changed; zero when unknown
	// Conversation is the session's conversation id, or "" when it cannot
	// be read.
	Conversation string
	PID          int // the Claude process, for an area
}

// name is how a notice names the session.
func (s areaSession) name() string {
	if s.Ref == "" {
		return "the desk"
	}
	if !s.Several {
		return sessionName(s.Ref, "")
	}
	return sessionName(s.Ref, s.Surface)
}

// tellResult is what came of a message to an area's session.
type tellResult struct {
	// OK is true when exactly one session holds the message: it was typed
	// into the area's session and left its input box, or a new session
	// holds it as its first instruction.
	OK bool
	// Unsure is true when a session may hold the message but that could
	// not be seen, so it is not offered to be sent again.
	Unsure bool
	Note   string // what was done, in a line
}

// The kinds of attempt, written down before the attempt is made.
const (
	kindType  = "type"  // typing into the area's session
	kindStart = "start" // starting a session with the message
)

// attempt is what a run writes down before it types the message into a
// session or starts one with it, so that a later run, after this one was
// stopped, can tell whether the message arrived.
type attempt struct {
	Kind         string `json:"kind"`
	Conversation string `json:"conversation,omitempty"` // the session typed into
	At           int64  `json:"at"`                     // unix seconds
}

// areaTeller tells the session of an area or the desk a line, or starts a
// session with it when none runs. It never closes a session.
type areaTeller struct {
	now     func() time.Time
	hasRole func() bool
	// find returns the area's session, found afresh. An error means it
	// cannot be known whether the area has one.
	find func(area string) (areaSession, error)
	// tell types line into the session. The result is OK when the line left
	// its input box; otherwise the note says why not.
	tell func(s areaSession, line string) tellResult
	// holds reports whether the session's conversation holds a message
	// whose whole text is text, written at since or later.
	holds func(s areaSession, text string, since time.Time) bool
	// start starts the area's session with prompt: in its bay, in a new
	// bay, or the desk.
	start func(area string, s areaSession, prompt string) error
	// alive waits until the area's session holds text, and says why not
	// when it does not.
	alive func(area, text string, since time.Time) error
	// save writes the attempt down before it is made.
	save func(a attempt) error
}

// tellArea gives line, from from, to the session of area, which is an
// area's name or docket.RootItem for the desk. resume is what an earlier
// run giving the same message wrote down before it stopped, or nil.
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
	s, err := t.find(area)
	if err != nil {
		return tellResult{}, fmt.Errorf("it cannot be known whether %s has a session, so none was told or started: %w", areaLabel(area), err)
	}
	if resume != nil && resume.Kind != "" {
		if r, done := t.resume(s, line, prompt, *resume); done {
			return r, nil
		}
	}
	if s.Pane != "" {
		if err := t.save(attempt{Kind: kindType, Conversation: s.Conversation, At: t.now().Unix()}); err != nil {
			return tellResult{Note: s.name() + " was not told, because the progress of the message cannot be written: " + err.Error()}, nil
		}
		r := t.tell(s, line)
		switch {
		case r.OK:
			r.Note = "told " + s.name()
		case r.Unsure:
			r.Note = s.name() + ": " + r.Note
		default:
			r.Note = s.name() + " was not told, because " + r.Note
		}
		return r, nil
	}
	since := t.now()
	if err := t.save(attempt{Kind: kindStart, At: since.Unix()}); err != nil {
		return tellResult{}, fmt.Errorf("the progress of the message cannot be written: %w", err)
	}
	if err := t.start(area, s, prompt); err != nil {
		return tellResult{}, err
	}
	if err := t.alive(area, prompt, since); err != nil {
		return tellResult{Unsure: true, Note: "a session was started with the message, but " + err.Error() + "; look at it before sending the message again"}, nil
	}
	n, _ := t.find(area)
	return tellResult{OK: true, Note: "started " + n.name()}, nil
}

// resume settles a message that an earlier run stopped giving, from what
// it wrote down and the area's session as found now. It reports done
// false when the message is to be given as a new one would be.
func (t areaTeller) resume(s areaSession, line, prompt string, a attempt) (tellResult, bool) {
	age := t.now().Sub(time.Unix(a.At, 0))
	unsure := func(why string) (tellResult, bool) {
		return tellResult{Unsure: true, Note: "an earlier run stopped while giving this message " + ago(t.now(), time.Unix(a.At, 0)) + " ago; " + why + "; look at the session before sending it again"}, true
	}
	switch {
	case age > resumeLimit:
		return unsure("that is too long ago to finish it")
	case a.Kind == kindType && s.Pane != "" && s.Conversation != "" && s.Conversation == a.Conversation:
		if t.holds(s, line, time.Unix(a.At, 0)) {
			return tellResult{OK: true, Note: "told " + s.name() + " (by an earlier run)"}, true
		}
		return tellResult{}, false
	case a.Kind == kindType:
		return unsure("the session it was typing into is no longer the area's session, or cannot be read")
	case s.Pane != "" && t.holds(s, prompt, time.Unix(a.At, 0)):
		return tellResult{OK: true, Note: "started " + s.name() + " (by an earlier run)"}, true
	case s.Pane != "":
		return unsure("a session runs now, and it does not show the message")
	}
	return tellResult{}, false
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
	return docket.WaitText(now.Sub(then))
}

// findAreaSession finds the session of an area or of the desk. An area's
// session is the Claude process in a pane of its primary bay's windows,
// found by asking tmux for every pane of those windows, whether or not bay
// records a surface for it. When several run, the one in the surface named
// "agent" is the area's; otherwise it is an error. An area has no session
// only when no pane of those windows runs Claude, every surface bay
// records is live, and no agent surface runs another program.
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
	dockName, bayID, _ := strings.Cut(s.Ref, "/")
	dock := m.FindDock(dockName)
	var bay *manifest.Bay
	if dock != nil {
		bay = dock.FindBayByID(bayID)
	}
	if bay == nil {
		return areaSession{}, fmt.Errorf("bay %s is not in bay's record", s.Ref)
	}
	// LiveSurfacePanePIDs checks that the dock's tmux session is the one
	// bay recorded, so the pane IDs below are current.
	pids, err := eng.LiveSurfacePanePIDs(dock, bay)
	if err != nil {
		return areaSession{}, err
	}
	surfaceOf := map[string]string{} // pane → surface name
	windows := map[string]bool{}
	for _, sf := range bay.Surfaces {
		if sf.Tmux == nil {
			continue
		}
		if pids[sf.Name] == 0 {
			return areaSession{}, fmt.Errorf("the pane of surface %s of %s is not live", sf.Name, s.Ref)
		}
		surfaceOf[sf.Tmux.PaneID] = sf.Name
		win, err := realTmux("display-message", "-p", "-t", sf.Tmux.PaneID, "#{window_id}")
		if err != nil {
			return areaSession{}, fmt.Errorf("tmux cannot say the window of surface %s: %w", sf.Name, err)
		}
		windows[strings.TrimSpace(win)] = true
	}
	procs, err := occupant.RealSystem{}.Processes()
	if err != nil {
		return areaSession{}, err
	}
	type found struct {
		pane string
		pid  int
	}
	var claudes []found
	agents := 0
	for win := range windows {
		out, err := realTmux("list-panes", "-t", win, "-F", "#{pane_id}\t#{pane_pid}")
		if err != nil {
			return areaSession{}, fmt.Errorf("tmux cannot list the panes of %s: %w", s.Ref, err)
		}
		for _, row := range strings.Split(strings.TrimSpace(out), "\n") {
			pane, pidText, _ := strings.Cut(row, "\t")
			pid, err := strconv.Atoi(pidText)
			if err != nil {
				continue
			}
			if occupant.FindProgram(procs, pid, agentComms()) != nil {
				agents++
			}
			if p := occupant.FindClaude(procs, pid); p != nil {
				claudes = append(claudes, found{pane, p.PID})
			}
		}
	}
	var chosen *found
	if bay.StoppedLead != nil {
		// The lead was stopped, so a Claude of the bay is the lead only in
		// its pane, or in the pane where it was started again.
		st := bay.StoppedPane()
		claudes = slices.DeleteFunc(claudes, func(c found) bool {
			return surfaceOf[c.pane] != "agent" && (st == nil || c.pane != st.Tmux.PaneID)
		})
		if len(claudes) == 0 {
			if st == nil {
				return s, nil
			}
			return s, noOtherAgent(eng.Config.ResolveAgent, &manifest.Bay{Surfaces: []manifest.Surface{*st}}, s.Ref)
		}
	}
	switch {
	case len(claudes) == 0:
		return s, noOtherAgent(eng.Config.ResolveAgent, bay, s.Ref)
	case len(claudes) == 1:
		chosen = &claudes[0]
	default:
		var names []string
		for i, c := range claudes {
			if surfaceOf[c.pane] == "agent" {
				chosen = &claudes[i]
			}
			names = append(names, c.pane)
		}
		if chosen == nil {
			slices.Sort(names)
			return areaSession{}, fmt.Errorf("several panes of %s run Claude (%s), and none is the surface named agent", s.Ref, strings.Join(names, ", "))
		}
	}
	s.Pane, s.Surface, s.Several, s.PID = chosen.pane, surfaceOf[chosen.pane], agents > 1, chosen.pid
	if rec, err := processRecordOf(chosen.pid); err == nil {
		s.Working, s.Conversation = rec.Status == "busy", rec.Conversation
		s.Active = conversationTime(rec.Conversation)
	}
	return s, nil
}

// noOtherAgent says, as an error, why a bay in which no pane runs Claude
// may still hold an agent's session: an agent surface whose program is
// not Claude.
func noOtherAgent(resolve func(string) (config.AgentInfo, bool), bay *manifest.Bay, ref string) error {
	for _, sf := range bay.Surfaces {
		if sf.Type != manifest.SurfaceTypeAgent || sf.Agent == nil {
			continue
		}
		info, ok := resolve(*sf.Agent)
		if fields := strings.Fields(info.Command); !ok || len(fields) == 0 || filepath.Base(fields[0]) != "claude" {
			return fmt.Errorf("surface %s of %s runs the agent %s, which is not Claude", sf.Name, ref, *sf.Agent)
		}
	}
	return nil
}

// conversationTime returns when the conversation's file last changed, or
// the zero time when it cannot be read.
func conversationTime(conversation string) time.Time {
	home, err := os.UserHomeDir()
	if err != nil || conversation == "" {
		return time.Time{}
	}
	path, err := transcript.FindClaudeSession(home, conversation)
	if err != nil {
		return time.Time{}
	}
	info, err := os.Stat(path)
	if err != nil {
		return time.Time{}
	}
	return info.ModTime()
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
	out, err := realTmux("list-windows", "-t", "="+strings.SplitN(deskTarget, ":", 2)[0], "-F", "#{window_name}\t#{pane_id}\t#{window_activity}\t#{pane_pid}")
	if err != nil {
		return areaSession{}, fmt.Errorf("tmux cannot list the desk's windows: %w", err)
	}
	for _, row := range strings.Split(strings.TrimSpace(out), "\n") {
		f := strings.Split(row, "\t")
		if len(f) != 4 || f[0] != strings.SplitN(deskTarget, ":", 2)[1] {
			continue
		}
		s := areaSession{Pane: f[1]}
		if sec, err := strconv.ParseInt(f[2], 10, 64); err == nil && sec > 0 {
			s.Active = time.Unix(sec, 0)
		}
		if pid, err := strconv.Atoi(f[3]); err == nil {
			if procs, err := (occupant.RealSystem{}).Processes(); err == nil {
				if p := occupant.FindClaude(procs, pid); p != nil {
					if rec, err := processRecordOf(p.PID); err == nil {
						s.Conversation, s.Working = rec.Conversation, rec.Status == "busy"
					}
				}
			}
		}
		return s, nil
	}
	return areaSession{}, nil
}

// leaveWait is how long tellPane gives a line to leave the input box.
var leaveWait = 1500 * time.Millisecond

// tellPane types line into the session's pane with the sender the status
// page uses for answers, then checks that the line left the input box. A
// prompt in place of the box counts as that: Enter was pressed on the line
// before the prompt showed.
func tellPane(s areaSession, line string, tmux tmuxRunner) tellResult {
	pane := sessionPane{pane: s.Pane, program: claudeProgram}
	r := typeInto(pane, line, tmux)
	if !r.OK {
		return r
	}
	time.Sleep(leaveWait)
	box, why := readInput(pane, tmux)
	switch {
	case box.keeps(line, pane.program):
		return afterPaste(box, line, pane.program, "Enter was pressed, but the line did not leave the box")
	case why == "" || why == onPrompt:
		return r
	}
	return afterPaste(box, line, pane.program, "Enter was pressed, but after that "+why)
}

// realAreaTeller is the teller that acts on bay, tmux and docket.
func realAreaTeller() areaTeller {
	return areaTeller{
		now:     time.Now,
		hasRole: hasAreaRole,
		find:    findAreaSession,
		tell:    func(s areaSession, line string) tellResult { return tellPane(s, line, tellTmux) },
		holds:   conversationHolds,
		alive:   leadAlive,
		start: func(area string, s areaSession, prompt string) error {
			switch {
			case area == docket.RootItem:
				return startDesk(prompt)
			case s.Ref != "":
				return startLead(s.Ref, prompt)
			}
			return startAreaBay(area, prompt)
		},
		save: func(attempt) error { return nil },
	}
}

// startDesk starts the desk with prompt, with $DOCKET_DESK_COMMAND, or
// claude.
func startDesk(prompt string) error {
	command := os.Getenv("DOCKET_DESK_COMMAND")
	if command == "" {
		command = "claude"
	}
	return runDocketDesk(command + " " + shellQuote(prompt))
}

// runDocketDesk starts the desk with command, and does not switch any
// tmux client to it.
func runDocketDesk(command string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "docket", "desk", "--no-switch", "--command", command).CombinedOutput()
	if err != nil {
		return fmt.Errorf("docket desk: %s", strings.TrimSpace(string(out)))
	}
	return nil
}

// startAgentIn adds an agent surface with prompt to the bay ref, as a
// split of its window. The person goes on typing where they were.
func startAgentIn(ref, prompt string) error {
	eng, err := newEngine()
	if err != nil {
		return err
	}
	dock, bay, _ := strings.Cut(ref, "/")
	return runSurfaceNew(eng, dock, bay, surfaceNewOpts{Type: manifest.SurfaceTypeAgent, SplitDir: "h", Prompt: prompt, Background: true})
}

// startAreaBay starts the area's session in a new bay in the dock bay
// start offers.
func startAreaBay(area, prompt string) error {
	var out strings.Builder
	s, err := newStarter(&out)
	if err != nil {
		return err
	}
	byHand := fmt.Sprintf("start its session with bay start %s --dock <dock>", area)
	dock, err := s.offeredDock(area, byHand)
	if err != nil {
		return err
	}
	if dock == "" {
		return fmt.Errorf("no dock is offered for %s; %s", area, byHand)
	}
	return s.startWith(area, dock, "", "", prompt)
}

// leadAlive is waitAlive, and then forgets that bay stopped the area's lead.
func leadAlive(area, text string, since time.Time) error {
	if err := waitAlive(area, text, since); err != nil || area == docket.RootItem {
		return err
	}
	eng, err := newEngine()
	if err != nil {
		return nil // the next run of the monitor's worker corrects the record
	}
	if s, err := findAreaSession(area); err == nil && s.Ref != "" {
		dock, bay, _ := strings.Cut(s.Ref, "/")
		_ = eng.LeadRuns(dock, bay, false)
	}
	return nil
}

// waitAlive waits until the area's session, found afresh, holds text as a
// whole message. Its last look is after aliveWait has passed, so a wait
// that was itself held up, as a stopped process is, still sees a session
// that started meanwhile.
func waitAlive(area, text string, since time.Time) error {
	until := time.Now().Add(aliveWait)
	for {
		s, err := findAreaSession(area)
		if err == nil && s.Pane != "" && conversationHolds(s, text, since) {
			return nil
		}
		if time.Now().After(until) {
			switch {
			case err != nil:
				return fmt.Errorf("after %s its session cannot be found: %v", aliveWait, err)
			case s.Pane == "":
				return fmt.Errorf("after %s no Claude runs in it", aliveWait)
			}
			return fmt.Errorf("after %s its conversation does not show the message", aliveWait)
		}
		time.Sleep(time.Second)
	}
}

// conversationHolds reports whether the session's conversation holds a
// message whose whole text is text, written at since or later.
func conversationHolds(s areaSession, text string, since time.Time) bool {
	home, err := os.UserHomeDir()
	if err != nil || s.Conversation == "" {
		return false
	}
	path, err := transcript.FindClaudeSession(home, s.Conversation)
	if err != nil {
		return false
	}
	data, err := os.ReadFile(path)
	return err == nil && holdsMessageSince(data, text, since)
}

// holdsMessageSince is holdsMessage for the lines of data written at since
// or later. A line without a time counts as such a line.
func holdsMessageSince(data []byte, text string, since time.Time) bool {
	for line := range bytes.Lines(data) {
		if !holdsMessage(line, text) {
			continue
		}
		var e struct {
			Timestamp time.Time `json:"timestamp"`
		}
		if json.Unmarshal(line, &e) != nil || e.Timestamp.IsZero() || !e.Timestamp.Before(since.Truncate(time.Second)) {
			return true
		}
	}
	return false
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
	// Unsure is set when a session may hold the message but that could not
	// be seen.
	Unsure bool `json:"unsure,omitempty"`
	// Attempt is how far giving the message got, while it is not done.
	Attempt *attempt `json:"attempt,omitempty"`
}

// tellDir is where each area's log of messages and its lock are kept.
func tellDir() string { return filepath.Join(bayPaths().DataDir, "area-tell") }

// tellFile is the area's file with the ending ext: ".log" for its log of
// messages and ".lock" for its lock.
func tellFile(area, ext string) string { return filepath.Join(tellDir(), area+ext) }

// unseenFile holds the outcomes that a closed page could not show, one a
// line. An area's name never begins with "%".
func unseenFile() string { return tellFile("%unseen", ".txt") }

// saveUnseen keeps text, with the time, for the next page to show.
func saveUnseen(text string, now time.Time) error {
	release, err := holdLock(tellFile("%unseen", ".lock"), typeWait)
	if err != nil {
		return err
	}
	defer release()
	f, err := os.OpenFile(unseenFile(), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(f, now.Format("15:04")+" "+strings.Join(strings.Fields(text), " "))
	return errors.Join(err, f.Close())
}

// takeUnseen returns the kept outcomes and removes them, so that one page
// shows each. Outcomes are dropped when the last of them is older than
// tellKeep.
func takeUnseen(now time.Time) []string {
	if _, err := os.Stat(unseenFile()); err != nil {
		return nil
	}
	release, err := holdLock(tellFile("%unseen", ".lock"), 0)
	if err != nil {
		return nil
	}
	defer release()
	info, err := os.Stat(unseenFile())
	if err != nil {
		return nil
	}
	data, err := os.ReadFile(unseenFile())
	if err != nil || os.Remove(unseenFile()) != nil || now.Sub(info.ModTime()) > tellKeep {
		return nil
	}
	return strings.Split(strings.TrimSpace(string(data)), "\n")
}

// tellKeep is how long a message stays in its area's log.
const tellKeep = 24 * time.Hour

// readTellLog returns the messages to area, each as its last line in the
// log, in the order they were first written. A line that cannot be read,
// as one cut short when its writer was killed, is skipped.
func readTellLog(area string) []tellStatus {
	data, err := os.ReadFile(tellFile(area, ".log"))
	if err != nil {
		return nil
	}
	var msgs []tellStatus
	at := map[string]int{}
	for _, line := range bytes.Split(data, []byte("\n")) {
		var st tellStatus
		if json.Unmarshal(line, &st) != nil || st.Area != area || st.ID == "" {
			continue
		}
		if i, ok := at[st.ID]; ok {
			msgs[i] = st
			continue
		}
		at[st.ID] = len(msgs)
		msgs = append(msgs, st)
	}
	return msgs
}

// findTell returns the message id in msgs.
func findTell(msgs []tellStatus, id string) (tellStatus, bool) {
	for _, st := range msgs {
		if st.ID == id {
			return st, true
		}
	}
	return tellStatus{}, false
}

// writeTellStatus adds st to the log of its area, as one line written at
// once, so that the log holds every change to every message. When the log
// ends in a line cut short, as by a killed writer, a line break is written
// first, so that st is not joined to it.
func writeTellStatus(st tellStatus) error {
	if err := os.MkdirAll(tellDir(), 0o755); err != nil {
		return err
	}
	data, _ := json.Marshal(st)
	f, err := os.OpenFile(tellFile(st.Area, ".log"), os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	line := append(data, '\n')
	if info, err := f.Stat(); err == nil && info.Size() > 0 {
		last := make([]byte, 1)
		if _, err := f.ReadAt(last, info.Size()-1); err == nil && last[0] != '\n' {
			line = append([]byte{'\n'}, line...)
		}
	}
	_, err = f.Write(line)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// pruneTellLog rewrites the area's log without the messages sent more than
// tellKeep before now, when it holds any. It runs under the area's lock.
func pruneTellLog(area string, now time.Time) error {
	msgs := readTellLog(area)
	kept := msgs[:0:0]
	for _, st := range msgs {
		if now.Sub(time.Unix(st.At, 0)) <= tellKeep {
			kept = append(kept, st)
		}
	}
	if len(kept) == len(msgs) {
		return nil
	}
	var buf bytes.Buffer
	for _, st := range kept {
		data, _ := json.Marshal(st)
		buf.Write(append(data, '\n'))
	}
	tmp := tellFile(area, fmt.Sprintf(".log.%d.tmp", os.Getpid()))
	if err := os.WriteFile(tmp, buf.Bytes(), 0o644); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, tellFile(area, ".log")); err != nil {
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
	release, err := holdLock(tellFile(area, ".lock"), tellLockWait)
	if errors.Is(err, errLockHeld) {
		return nil, fmt.Errorf("another message to %s has been in progress for %s", areaLabel(area), tellLockWait)
	}
	return release, err
}

// errLockHeld is holdLock's error when the lock stayed held.
var errLockHeld = errors.New("another line is being given to it")

// holdLock takes the lock file at path, waiting at most wait for another
// holder, and returns the function that lets it go.
func holdLock(path string, wait time.Duration) (func(), error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	until := time.Now().Add(wait)
	for {
		if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err == nil {
			return func() { f.Close() }, nil
		}
		if time.Now().After(until) {
			f.Close()
			return nil, errLockHeld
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
// progress and its outcome in the area's log. Holding the lock means that
// no other run is giving a message to the area, so a message in the log
// that is not done was stopped part-way; those are settled first.
//
// A message whose id is in the log is given again only when its outcome
// is that it was not given, and then with text in place of its old text.
// A message that may have arrived, or that was given, is not given again.
func runTell(t areaTeller, area, text, from, id string) (tellResult, error) {
	release, err := holdTellLock(area)
	if err != nil {
		return tellResult{}, err
	}
	defer release()
	removeStaleTemps(area)
	now := t.now()
	if err := pruneTellLog(area, now); err != nil {
		return tellResult{}, fmt.Errorf("the log of messages to %s cannot be written: %w", areaLabel(area), err)
	}
	var settled *tellResult
	for _, st := range readTellLog(area) {
		if st.Done {
			continue
		}
		r, err := settleTell(t, st, now)
		if st.ID == id {
			if err != nil {
				return r, err
			}
			settled = &r
		}
	}
	if settled != nil {
		return *settled, nil
	}
	if st, ok := findTell(readTellLog(area), id); ok && (st.OK || st.Unsure) {
		when := " (given earlier)"
		if st.Unsure {
			when = " (seen by an earlier run; nothing was given now)"
		}
		return tellResult{OK: st.OK, Unsure: st.Unsure, Note: st.Note + when}, nil
	}
	return giveTell(t, tellStatus{ID: id, Area: area, Text: text, From: from, At: now.Unix()}, nil)
}

// settleTell finishes a message whose run stopped part-way. One sent more
// than resumeLimit ago is never typed or started: it is recorded as not
// given when no attempt was written for it, and as possibly arrived when
// one was.
func settleTell(t areaTeller, st tellStatus, now time.Time) (tellResult, error) {
	sent := time.Unix(st.At, 0)
	if now.Sub(sent) <= resumeLimit {
		return giveTell(t, st, st.Attempt)
	}
	r := tellResult{Note: "the process giving it stopped " + ago(now, sent) + " ago, before it began, which is too long ago to give it now"}
	if st.Attempt != nil {
		r = tellResult{Unsure: true, Note: "the process giving it stopped part-way " + ago(now, sent) + " ago, which is too long ago to finish it; look at the session before sending it again"}
	}
	st.Done, st.OK, st.Unsure, st.Note, st.Attempt = true, false, r.Unsure, r.Note, nil
	return r, writeTellStatus(st)
}

// giveTell gives the message of st, or settles it from resume, and records
// what it is about to do and the outcome in the area's log.
func giveTell(t areaTeller, st tellStatus, resume *attempt) (tellResult, error) {
	st.PID, st.Done, st.OK, st.Unsure, st.Note = os.Getpid(), false, false, false, ""
	if err := writeTellStatus(st); err != nil {
		return tellResult{}, fmt.Errorf("the progress of the message cannot be written: %w", err)
	}
	t.save = func(a attempt) error {
		st.Attempt = &a
		return writeTellStatus(st)
	}
	r, err := t.tellArea(st.Area, st.Text, st.From, resume)
	st.Done, st.OK, st.Unsure, st.Note, st.Attempt = true, r.OK, r.Unsure, r.Note, nil
	if err != nil {
		st.Note = err.Error()
	}
	_ = writeTellStatus(st)
	return r, err
}

func newDocketTellCmd() *cobra.Command {
	var from, id string
	cmd := &cobra.Command{
		Use:   "tell <area> <text>",
		Short: "Give a line to an area's session, or start a session with it",
		Long: `Tell gives a line to the session of a docket area, or of the desk when
the area is _root. It exits 0 only when exactly one session holds the line.

When Claude runs in a pane of the area's bay, the line is typed into it.
When none runs, a session is started from the area's record with the
line. It never closes a session.

--from says who the line is from: mike (typed by the person), docket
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

// --- The lines the status page shows ---

// areaSessionLines are the lines an area's page or the desk's page shows
// about its session, its last message, the count of other messages not
// delivered, and its reports.
func areaSessionLines(area string, s areaSession, found bool, msgs tellMessages, reports int, now time.Time) []string {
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
		state = "no desk session"
	case s.Pane == "" && s.Ref == "":
		state = "no area session"
	case s.Pane == "":
		state = "no agent in " + s.Ref
	case s.Working:
		state = who + "working"
	case s.Active.IsZero():
		state = who + "waiting"
	default:
		state = who + "waiting, active " + ago(now, s.Active) + " ago"
	}
	lines := []string{state}
	if last := msgs.Last; last.Area == area && last.At > 0 {
		at := time.Unix(last.At, 0).Format("15:04")
		switch {
		case last.stopped():
			lines = append(lines, "message of "+at+": the process giving it stopped part-way; the next bay docket tell to this area settles it")
		case !last.Done:
			lines = append(lines, "message of "+at+": being given")
		case last.OK:
			lines = append(lines, "message of "+at+": "+last.Note)
		case last.Unsure:
			lines = append(lines, "message of "+at+" may not have arrived: "+last.Note)
		default:
			lines = append(lines, "message of "+at+" not given: "+last.Note)
		}
	}
	switch {
	case msgs.Undelivered == 1:
		lines = append(lines, "1 other message of the last day not delivered; it is in "+tellFile(area, ".log"))
	case msgs.Undelivered > 1:
		lines = append(lines, fmt.Sprintf("%d other messages of the last day not delivered; they are in %s", msgs.Undelivered, tellFile(area, ".log")))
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
// it is not an area's page or the desk's.
func pageSessionLines(stateDir string, items map[string]docket.Item, name string) []string {
	item, ok := items[name]
	if !ok || item.Kind != "area" && name != docket.RootItem {
		return nil
	}
	s, found := areaSessions.get(name)
	reports, _ := docket.UnhandledReports(stateDir, item)
	return areaSessionLines(name, s, found, pageMessages(name), reports, time.Now())
}

// tellMessages is what a page shows of the messages to an area.
type tellMessages struct {
	Last tellStatus // the message sent last
	// Undelivered counts the other messages in the log that were not
	// given or may not have arrived.
	Undelivered int
}

// pageMessages reads what a page shows from the area's log.
func pageMessages(area string) tellMessages {
	msgs := readTellLog(area)
	var m tellMessages
	for _, st := range msgs {
		if st.At >= m.Last.At {
			m.Last = st
		}
	}
	for _, st := range msgs {
		if st.Done && !st.OK && st.ID != m.Last.ID {
			m.Undelivered++
		}
	}
	return m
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

// processRecord is what Claude Code writes for a running process in
// <login>/sessions/<pid>.json.
type processRecord struct {
	PID          int    `json:"pid"`
	Status       string `json:"status"`          // "idle", "busy", or "shell" while background shells run
	Conversation string `json:"sessionId"`       // the conversation's id
	Tmux         string `json:"tmux"`            // the pane it runs in, as session:@window.%pane
	StatusAt     int64  `json:"statusUpdatedAt"` // when Status last changed, unix milliseconds
}

// processRecordOf returns the record Claude Code keeps for the process
// pid, from any login folder.
func processRecordOf(pid int) (processRecord, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return processRecord{}, err
	}
	files, _ := filepath.Glob(filepath.Join(home, ".claude*", "sessions", strconv.Itoa(pid)+".json"))
	if len(files) != 1 {
		return processRecord{}, fmt.Errorf("%d process files name pid %d", len(files), pid)
	}
	data, err := os.ReadFile(files[0])
	if err != nil {
		return processRecord{}, err
	}
	var rec processRecord
	if err := json.Unmarshal(data, &rec); err != nil {
		return processRecord{}, err
	}
	return rec, nil
}
