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
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/commonfabric/bay/internal/docket"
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
	Ref     string // dock/bay
	Surface string
	Pane    string
}

// areaTeller tells the session of an area or the desk a line, and starts
// a session when none can be told. Each of its steps can fail, and a
// failure never closes a session or records one as ended.
type areaTeller struct {
	now     func() time.Time
	hasRole func() bool
	// find returns the area's session. An error means it cannot be known
	// whether the area has one.
	find func(area string) (areaSession, error)
	// tell types line into the session and reports whether the line left
	// its input box, and why not when it did not.
	tell func(s areaSession, line string) (why string, ok bool)
	// startIn starts an agent with prompt in the bay ref, beside what is
	// there, and returns it.
	startIn func(ref, prompt string) (newSession, error)
	// startBay creates a bay for the area with an agent given prompt, and
	// returns it.
	startBay func(area, prompt string) (newSession, error)
	// startDesk starts the desk with prompt, when it has no window.
	startDesk func(prompt string) (newSession, error)
	// alive waits until the new session runs and its conversation holds
	// text, and says why not when it does not.
	alive func(n newSession, text string) error
	// quiet reports whether the session can be closed: it is doing nothing
	// and holds nothing, as far as can be read. why says what stopped it,
	// or what could not be read.
	quiet func(s areaSession) (ok bool, why string)
	// record writes an event, "end" or "start", for the session's
	// conversation on the area's sessions list.
	record func(area string, s areaSession, event string) error
	// closeSurface closes a surface of the bay ref and confirms its pane
	// is gone.
	closeSurface func(ref, surface, pane string) error
	// rename gives the new surface the old one's name, so that the area's
	// session is found by the same name.
	rename func(ref, from, to string) error
}

// tellArea gives line, from from, to the session of area, which is an
// area's name or docket.RootItem for the desk.
func (t areaTeller) tellArea(area, line, from string) (tellResult, error) {
	line = strings.TrimSpace(line)
	if err := checkMessage(line); err != nil {
		return tellResult{}, err
	}
	if !t.hasRole() {
		return tellResult{}, fmt.Errorf("%s is missing, so no area session is told or started; a draft is docs/design/area-session-role.md in the bay repository", areaRoleFile)
	}
	s, err := t.find(area)
	if err != nil {
		return tellResult{}, fmt.Errorf("it cannot be known whether %s has a session, so none was told or started: %w", areaLabel(area), err)
	}
	now := t.now()
	prompt := areaPrompt(area, line, from)
	if err := checkOpening(prompt); err != nil {
		return tellResult{}, err
	}
	told := func(note string) tellResult {
		why, ok := t.tell(s, line)
		if !ok {
			return tellResult{Note: note + s.name() + " was not told, because " + why}
		}
		return tellResult{OK: true, Note: note + "told " + s.name()}
	}
	desk := area == docket.RootItem
	switch {
	case s.Pane != "" && (desk || s.Working || s.recent(now)):
		// The desk is never replaced: it is Mike's own session.
		return told(""), nil
	case s.Pane != "":
		return t.replace(area, s, line, prompt, now), nil
	case desk:
		n, err := t.startDesk(prompt)
		if err != nil {
			return tellResult{}, err
		}
		if err := t.alive(n, line); err != nil {
			return tellResult{Note: "the desk was started, but " + err.Error()}, nil
		}
		return tellResult{OK: true, Note: "started the desk"}, nil
	case s.Ref != "":
		n, err := t.startIn(s.Ref, prompt)
		if err != nil {
			return tellResult{}, err
		}
		if err := t.alive(n, line); err != nil {
			return tellResult{Note: "a session was started in " + s.Ref + ", but " + err.Error()}, nil
		}
		return tellResult{OK: true, Note: "started a session in " + s.Ref}, nil
	default:
		n, err := t.startBay(area, prompt)
		if err != nil {
			return tellResult{}, err
		}
		if err := t.alive(n, line); err != nil {
			return tellResult{Note: "a session was started in " + n.Ref + ", but " + err.Error()}, nil
		}
		return tellResult{OK: true, Note: "started a session in " + n.Ref}, nil
	}
}

// replace starts a new session for the area in the old session's bay,
// with the message in its first instruction, and closes the old one. The
// old session is closed, and recorded as ended, only once the new one
// runs and holds the message and the old one is still quiet. At any doubt
// before that, the old session keeps running and is told.
func (t areaTeller) replace(area string, s areaSession, line, prompt string, now time.Time) tellResult {
	told := func(why string) tellResult {
		r := tellResult{Note: fmt.Sprintf("%s was last active %s ago and was kept, because %s; ", s.name(), ago(now, s.Active), why)}
		if tellWhy, ok := t.tell(s, line); ok {
			r.OK, r.Note = true, r.Note+"told it"
		} else {
			r.Note += "it was not told either, because " + tellWhy
		}
		return r
	}
	if ok, why := t.quiet(s); !ok {
		return told(why)
	}
	n, err := t.startIn(s.Ref, prompt)
	if err != nil {
		return told("a new session could not be started: " + err.Error())
	}
	if err := t.alive(n, line); err != nil {
		if cerr := t.closeSurface(n.Ref, n.Surface, n.Pane); cerr != nil {
			r := told("the new session " + n.Surface + " did not start: " + err.Error())
			r.Note += "; the new surface " + n.Surface + " could not be closed: " + cerr.Error()
			return r
		}
		return told("the new session did not start: " + err.Error())
	}
	// From here the new session holds the message.
	both := fmt.Sprintf("started a new session in %s; the old one (%s) was kept, because ", s.Ref, s.Surface)
	if ok, why := t.quiet(s); !ok {
		return tellResult{OK: true, Note: both + why}
	}
	if err := t.record(area, s, "end"); err != nil {
		return tellResult{OK: true, Note: both + "its conversation could not be recorded: " + err.Error()}
	}
	if err := t.closeSurface(s.Ref, s.Surface, s.Pane); err != nil {
		_ = t.record(area, s, "start")
		return tellResult{OK: true, Note: both + "it could not be closed: " + err.Error()}
	}
	note := fmt.Sprintf("started a new session in %s; the old one was last active %s ago and is closed", s.Ref, ago(now, s.Active))
	if s.Surface != "" && n.Surface != s.Surface {
		if err := t.rename(s.Ref, n.Surface, s.Surface); err != nil {
			note += "; the new surface keeps the name " + n.Surface + ": " + err.Error()
		}
	}
	return tellResult{OK: true, Note: note}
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
	agents := 0
	for _, sf := range bay.Surfaces {
		if sf.Type == manifest.SurfaceTypeAgent {
			agents++
		}
	}
	if agents == 0 {
		return s, nil
	}
	res, err := runWho(eng, occupant.RealSystem{}, dock+":"+bayID)
	switch {
	case err != nil:
		return areaSession{}, fmt.Errorf("bay who %s: %w", s.Ref, err)
	case !res.Occupied || res.Pane == "":
		return areaSession{}, fmt.Errorf("bay %s has an agent surface, but bay who finds no session in it: %s", s.Ref, res.Reason)
	case res.Agent != "" && res.Agent != "claude":
		return areaSession{}, fmt.Errorf("the agent in %s is %s, not Claude", s.Ref, res.Agent)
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
		startIn:  startAgentIn,
		startBay: startAreaBay,
		startDesk: func(prompt string) (newSession, error) {
			command := os.Getenv("DOCKET_DESK_COMMAND")
			if command == "" {
				command = "claude"
			}
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			out, err := exec.CommandContext(ctx, "docket", "desk", "--no-switch", "--command", command+" "+shellQuote(prompt)).CombinedOutput()
			if err != nil {
				return newSession{}, fmt.Errorf("docket desk: %s", strings.TrimSpace(string(out)))
			}
			s, err := findDeskSession()
			if err != nil {
				return newSession{}, err
			}
			if s.Pane == "" {
				return newSession{}, errors.New("docket desk ran, but no desk window exists")
			}
			return newSession{Pane: s.Pane}, nil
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
	}
}

// startAgentIn adds an agent surface with prompt to the bay ref, as a
// split of its window, so that no tmux client changes window, and returns
// the surface bay added.
func startAgentIn(ref, prompt string) (newSession, error) {
	eng, err := newEngine()
	if err != nil {
		return newSession{}, err
	}
	dock, bay, _ := strings.Cut(ref, "/")
	before, err := surfaceNames(ref)
	if err != nil {
		return newSession{}, err
	}
	if err := runSurfaceNew(eng, dock, bay, surfaceNewOpts{Type: manifest.SurfaceTypeAgent, SplitDir: "h", Prompt: prompt}); err != nil {
		return newSession{}, err
	}
	after, err := surfaceNames(ref)
	if err != nil {
		return newSession{}, err
	}
	for name, pane := range after {
		if _, ok := before[name]; !ok {
			return newSession{Ref: ref, Surface: name, Pane: pane}, nil
		}
	}
	return newSession{}, fmt.Errorf("bay added no surface to %s", ref)
}

// surfaceNames returns the agent surfaces of the bay ref and their panes.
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
		if s.Type != manifest.SurfaceTypeAgent {
			continue
		}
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
func startAreaBay(area, prompt string) (newSession, error) {
	var out strings.Builder
	s, err := newStarter(&out)
	if err != nil {
		return newSession{}, err
	}
	dock := s.offeredDock(area)
	if dock == "" {
		return newSession{}, fmt.Errorf("no dock is offered for %s; start its session with bay start %s --dock <dock>", area, area)
	}
	if err := s.startWith(area, dock, "", "", prompt); err != nil {
		return newSession{}, err
	}
	ref := startedBay(out.String())
	if ref == "" {
		return newSession{}, fmt.Errorf("bay start did not say which bay it made: %s", strings.TrimSpace(out.String()))
	}
	names, err := surfaceNames(ref)
	if err != nil {
		return newSession{}, err
	}
	for name, pane := range names {
		return newSession{Ref: ref, Surface: name, Pane: pane}, nil
	}
	return newSession{}, fmt.Errorf("bay %s has no agent surface", ref)
}

// waitAlive waits until the new session's Claude process runs in its pane
// and its conversation's file holds text.
func waitAlive(n newSession, text string) error {
	want := jsonText(text)
	until := time.Now().Add(aliveWait)
	why := "no Claude process has reported itself in its pane"
	for time.Now().Before(until) {
		if n.Pane != "" {
			if out, err := realTmux("display-message", "-p", "-t", n.Pane, "#{pane_id}"); err != nil || strings.TrimSpace(out) != n.Pane {
				return errors.New("its pane closed")
			}
		}
		if proc, err := processOf(n.Pane); err == nil && proc.Conversation != "" {
			why = "its conversation does not hold the message yet"
			if processRunning(proc.PID) {
				if home, err := os.UserHomeDir(); err == nil {
					if path, err := transcript.FindClaudeSession(home, proc.Conversation); err == nil {
						if data, err := os.ReadFile(path); err == nil && bytes.Contains(data, want) {
							return nil
						}
					}
				}
			} else {
				why = "its Claude process exited"
			}
		}
		time.Sleep(time.Second)
	}
	return fmt.Errorf("after %s %s", aliveWait, why)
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
}

// tellDir is where the status of each area's last message and its lock
// are kept.
func tellDir() string { return filepath.Join(bayPaths().DataDir, "area-tell") }

// tellFile is the file of name ("<area>.json" or "<area>.lock").
func tellFile(area, ext string) string { return filepath.Join(tellDir(), area+ext) }

// readTellStatus returns the status of the last message to area.
func readTellStatus(area string) (tellStatus, bool) {
	data, err := os.ReadFile(tellFile(area, ".json"))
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
	if err := os.MkdirAll(tellDir(), 0o755); err != nil {
		return err
	}
	data, _ := json.Marshal(st)
	tmp := tellFile(st.Area, fmt.Sprintf(".json.%d", os.Getpid()))
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, tellFile(st.Area, ".json"))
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
// is already done is not given again.
func runTell(t areaTeller, area, text, from, id string) (tellResult, error) {
	release, err := holdTellLock(area)
	if err != nil {
		return tellResult{}, err
	}
	defer release()
	if st, ok := readTellStatus(area); ok && st.ID == id && st.Done {
		return tellResult{OK: st.OK, Note: st.Note + " (given earlier)"}, nil
	}
	st := tellStatus{ID: id, Area: area, Text: text, From: from, At: time.Now().Unix(), PID: os.Getpid()}
	_ = writeTellStatus(st)
	r, err := t.tellArea(area, text, from)
	st.Done, st.OK, st.Note = true, r.OK, r.Note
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

// sendTell starts bay docket tell for a message typed on a status page, in
// a process of its own that the page's ending does not stop.
func sendTell(area, text, id string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(self, "docket", "tell", "--from", fromMike, "--id", id, "--", area, text)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

// --- The lines the status page shows ---

// areaSessionLines are the lines an area's page or the desk's page shows
// about its session, its last message and its reports.
func areaSessionLines(area string, s areaSession, found bool, last tellStatus, reports int, now time.Time) []string {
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
		case !last.Done:
			lines = append(lines, "message of "+at+": being given")
		case last.OK:
			lines = append(lines, "message of "+at+": "+last.Note)
		default:
			lines = append(lines, "message of "+at+" not given: "+last.Note+"; t types it again")
		}
	}
	switch {
	case reports == 1:
		lines = append(lines, "1 report")
	case reports > 1:
		lines = append(lines, fmt.Sprintf("%d reports", reports))
	}
	return lines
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
	return areaSessionLines(name, s, found, lastMessage(name, sent, time.Now()), reports, time.Now())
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
	if !st.Done && st.PID > 0 && !processRunning(st.PID) {
		st.Done, st.OK, st.Note = true, false, "the process giving it ended before it finished"
	}
	return st
}

// unsentMessage is the last message typed on a status page to area that
// was not given, or "".
func unsentMessage(area string, sent tellStatus) string {
	if st := lastMessage(area, sent, time.Now()); st.Done && !st.OK && st.From == fromMike {
		return st.Text
	}
	return ""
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
