package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/commonfabric/bay/internal/docket"
	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/occupant"
	"github.com/commonfabric/bay/internal/transcript"
)

// areaIdle is how long after its last activity an area's session is
// replaced by a new session, started from the record, instead of being
// told.
const areaIdle = 60 * time.Minute

// deskTarget is the tmux window of the desk, the session of the root.
const deskTarget = "_docket-desk:desk"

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

// areaTeller tells the session of an area or the desk a line, and starts
// a session when none can be told.
type areaTeller struct {
	now     func() time.Time
	hasRole func() bool
	find    func(area string) (areaSession, error)
	// tell types line into the session's pane and returns what the page
	// says about it.
	tell func(s areaSession, line string) string
	// startIn starts an agent with prompt in the bay ref, beside what is
	// there.
	startIn func(ref, prompt string) error
	// quiet reports whether the session can be closed: it is doing
	// nothing and holds nothing, as far as can be read. why says what
	// stopped it, or what could not be read.
	quiet func(s areaSession) (ok bool, why string)
	// record writes an event, "end" or "start", for the session's
	// conversation on the area's sessions list, so that a closed
	// conversation can be found and resumed.
	record func(area string, s areaSession, event string) error
	// closeSurface closes the surface of the bay ref.
	closeSurface func(ref, surface string) error
	// startBay creates a bay for the area with an agent given prompt, and
	// returns the bay as dock/bay.
	startBay func(area, prompt string) (string, error)
	// closeDesk closes the desk's window.
	closeDesk func() error
	// startDesk starts the desk with prompt.
	startDesk func(prompt string) error
}

// tellArea gives line to the session of area, which is an area's name or
// docket.RootItem for the desk, and returns what was done, in a line.
func (t areaTeller) tellArea(area, line string) (string, error) {
	line = strings.TrimSpace(line)
	if line == "" {
		return "", errors.New("there is nothing to tell")
	}
	if !t.hasRole() {
		return "", fmt.Errorf("%s is missing, so no area session is told or started; a draft is docs/design/area-session-role.md in the bay repository", areaRoleFile)
	}
	s, err := t.find(area)
	if err != nil {
		return "", err
	}
	now := t.now()
	prompt := areaPrompt(area, line)
	desk := area == docket.RootItem
	if s.Pane != "" {
		if s.Working || s.recent(now) {
			return t.tell(s, line), nil
		}
		// An old session is replaced only when everything that could make
		// closing it lose work can be read and is clear.
		if ok, why := t.quiet(s); !ok {
			return t.tell(s, line) + "; it was last active " + ago(now, s.Active) + " ago but was not replaced: " + why, nil
		}
	}
	// Each sessions-list event is written only once what it records has
	// happened, or before it happens with a correcting event if it then
	// does not.
	switch {
	case desk:
		if s.Pane != "" {
			if err := t.closeDesk(); err != nil {
				return t.tell(s, line) + "; it was not replaced: its window could not be closed: " + err.Error(), nil
			}
		}
		recorded := s.Pane == "" || t.record(area, s, "end") == nil
		if err := t.startDesk(prompt); err != nil {
			return "", err
		}
		switch {
		case s.Pane == "":
			return "started the desk", nil
		case !recorded:
			return fmt.Sprintf("started a new desk session; the old one (conversation %s) is closed, but could not be recorded on the sessions list", s.Conversation), nil
		}
		return fmt.Sprintf("started a new desk session; the old one was last active %s ago and is closed", ago(now, s.Active)), nil
	case s.Ref != "":
		if err := t.startIn(s.Ref, prompt); err != nil {
			return "", err
		}
		if s.Pane == "" {
			return "started a session in " + s.Ref, nil
		}
		if err := t.record(area, s, "end"); err != nil {
			return fmt.Sprintf("started a new session in %s; the old one was left running, because its conversation could not be recorded: %v", s.Ref, err), nil
		}
		// The new agent is started before the old one is closed, so the
		// bay is never left without a surface, which would close it.
		if err := t.closeSurface(s.Ref, s.Surface); err != nil {
			_ = t.record(area, s, "start")
			return fmt.Sprintf("started a new session in %s; the old one could not be closed: %v", s.Ref, err), nil
		}
		return fmt.Sprintf("started a new session in %s; the old one was last active %s ago and is closed", s.Ref, ago(now, s.Active)), nil
	default:
		ref, err := t.startBay(area, prompt)
		if err != nil {
			return "", err
		}
		return "started a session in " + ref, nil
	}
}

// ago writes how long before now a time was, in whole minutes or hours.
func ago(now, then time.Time) string {
	d := now.Sub(then)
	if d < time.Hour {
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}
	return fmt.Sprintf("%dh", int(d.Hours()))
}

// areaSessionLines are the lines an area's page or the desk's page shows
// about its session and its reports. told is when this page last sent the
// session a message; zero when it has not.
func areaSessionLines(s areaSession, reports int, told, now time.Time) []string {
	var state string
	switch {
	case s.Pane == "" && s.Ref == "" && s.Active.IsZero():
		state = "no area session; t starts one"
	case s.Pane == "":
		state = "no agent in " + s.Ref + "; t starts one"
	case !told.IsZero() && !s.Active.After(told) && !s.Working:
		state = "told at " + told.Format("15:04") + ", not started on it yet"
	case !told.IsZero() && s.Working:
		state = "told at " + told.Format("15:04") + ", working"
	case !told.IsZero():
		state = "told at " + told.Format("15:04") + ", answered; waiting for you"
	case s.Working:
		state = "working"
	case s.Active.IsZero():
		state = "waiting"
	case s.recent(now):
		state = "waiting, active " + ago(now, s.Active) + " ago"
	default:
		state = "waiting, active " + ago(now, s.Active) + " ago; t starts a new one"
	}
	if s.Ref == "" && s.Pane != "" {
		state = "desk session: " + state
	} else if !strings.HasPrefix(state, "no ") {
		state = "area session: " + state
	}
	lines := []string{state}
	switch {
	case reports == 1:
		lines = append(lines, "1 report")
	case reports > 1:
		lines = append(lines, fmt.Sprintf("%d reports", reports))
	}
	return lines
}

// findAreaSession finds the session of an area or of the desk.
func findAreaSession(area string) (areaSession, error) {
	if area == docket.RootItem {
		return findDeskSession(), nil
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
	dock, bay, _ := strings.Cut(s.Ref, "/")
	if d := m.FindDock(dock); d != nil {
		if b := d.FindBayByID(bay); b != nil {
			s.State = b.State
		}
	}
	res, err := runWho(eng, occupant.RealSystem{}, dock+":"+bay)
	if err != nil || !res.Occupied || res.Pane == "" {
		return s, nil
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
// active. The desk has no pane when its window does not exist.
func findDeskSession() areaSession {
	out, err := realTmux("display-message", "-p", "-t", "="+deskTarget, "#{pane_id}\t#{window_activity}")
	if err != nil {
		return areaSession{}
	}
	pane, activity, _ := strings.Cut(strings.TrimSpace(out), "\t")
	s := areaSession{Pane: pane}
	if sec, err := strconv.ParseInt(activity, 10, 64); err == nil && sec > 0 {
		s.Active = time.Unix(sec, 0)
	}
	if proc, err := processOf(pane); err == nil {
		s.Login, s.Conversation = proc.Login, proc.Conversation
	}
	return s
}

// tellPane types line into the session's pane with the sender the status
// page uses for answers, then checks that the line left the input box.
func tellPane(s areaSession, line string) string {
	ref := s.Ref
	if ref == "" {
		ref = "the desk"
	}
	note := tellSession(ref, line, func(string) (string, string) { return s.Pane, "" }, realTmux)
	if !strings.HasPrefix(note, "told ") {
		return note
	}
	time.Sleep(1500 * time.Millisecond)
	if screen, err := realTmux("capture-pane", "-p", "-e", "-t", s.Pane); err == nil {
		if box, typed := inputBox(screen); box && typed {
			return "typed into " + s.name() + ", but the line is still in its input box"
		}
	}
	return "told " + s.name()
}

// realAreaTeller is the teller that acts on bay, tmux and docket.
func realAreaTeller() areaTeller {
	return areaTeller{
		now:     time.Now,
		hasRole: hasAreaRole,
		find:    findAreaSession,
		tell:    tellPane,
		quiet:   quietSession,
		record:  recordSession,
		startIn: func(ref, prompt string) error {
			eng, err := newEngine()
			if err != nil {
				return err
			}
			dock, bay, _ := strings.Cut(ref, "/")
			// A split of the bay's window leaves the window each tmux
			// client shows as it is.
			return runSurfaceNew(eng, dock, bay, surfaceNewOpts{Type: manifest.SurfaceTypeAgent, SplitDir: "h", Prompt: prompt})
		},
		closeSurface: func(ref, surface string) error {
			eng, err := newEngine()
			if err != nil {
				return err
			}
			dock, bay, _ := strings.Cut(ref, "/")
			// Without force, a bay this would leave empty is given bay's
			// grace period before it closes, not closed at once.
			return eng.SurfaceClose(dock, bay, surface, false)
		},
		startBay: func(area, prompt string) (string, error) {
			var out strings.Builder
			s, err := newStarter(&out)
			if err != nil {
				return "", err
			}
			dock := s.offeredDock(area)
			if dock == "" {
				return "", fmt.Errorf("no dock is offered for %s; start its session with bay start %s --dock <dock>", area, area)
			}
			if err := s.startWith(area, dock, "", "", prompt); err != nil {
				return "", err
			}
			if ref := startedBay(out.String()); ref != "" {
				return ref, nil
			}
			return "a new bay in " + dock, nil
		},
		closeDesk: func() error {
			_, err := realTmux("kill-window", "-t", "="+deskTarget)
			return err
		},
		startDesk: func(prompt string) error {
			out, err := exec.Command("docket", "desk", "--no-switch", "--command", "claude "+shellQuote(prompt)).CombinedOutput()
			if err != nil {
				return fmt.Errorf("docket desk: %s", strings.TrimSpace(string(out)))
			}
			return nil
		},
	}
}

func newDocketTellCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "tell <area> <text>",
		Short: "Tell an area's session a line, or start a session with it",
		Long: `Tell gives a line to the session of a docket area, or of the desk when
the area is _root. A session that is working, or was active in the last
60 minutes, has the line typed into it. Otherwise a new session is
started from the area's record, with the line as Mike's message, and an
old session is closed.`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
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
			note, err := realAreaTeller().tellArea(area, args[1])
			if err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), note)
			return nil
		},
	}
}

// pageSessionLines are the session lines of the page of name, or nil when
// it is not an area's page or the desk's. told is when this page last sent
// the session a message.
func pageSessionLines(stateDir string, items map[string]docket.Item, name string, told time.Time) []string {
	if item, ok := items[name]; !ok || item.Kind != "area" && name != docket.RootItem {
		return nil
	}
	s, err := areaSessions.find(name)
	if err != nil {
		return nil
	}
	reports, _ := docket.UnhandledReports(stateDir, name)
	return areaSessionLines(s, reports, told, time.Now())
}

// areaSessionCache keeps what was last found of each area's session for a
// few seconds, so that a page built every two seconds does not look for
// the session each time.
type areaSessionCache struct {
	at    map[string]time.Time
	found map[string]areaSession
}

var areaSessions areaSessionCache

const areaSessionFresh = 10 * time.Second

func (c *areaSessionCache) find(area string) (areaSession, error) {
	if at, ok := c.at[area]; ok && time.Since(at) < areaSessionFresh {
		return c.found[area], nil
	}
	s, err := findAreaSession(area)
	if err != nil {
		return s, err
	}
	if c.at == nil {
		c.at, c.found = map[string]time.Time{}, map[string]areaSession{}
	}
	c.at[area], c.found[area] = time.Now(), s
	return s, nil
}

// forget makes the next find look for the area's session again.
func (c *areaSessionCache) forget(area string) { delete(c.at, area) }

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

// busyStates are the bay lifecycle states in which the person is judging
// or trying the work, so its session must stay.
var busyStates = map[string]bool{"judging": true, "trying": true}

// quietSession reports whether the session can be closed without losing
// work: its bay is not being judged or tried, its process says it is idle,
// and its screen shows an empty input box with no background work in the
// footer. Anything that cannot be read counts against closing.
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
	return screenQuiet(screen)
}

// backgroundWork matches what Claude Code's footer shows while work runs
// beside the conversation: background tasks, shells, and the list of
// agents, which begins with the main conversation's line.
var backgroundWork = regexp.MustCompile(`\b\d+ (background tasks?|shells?)\b|⏺ main|◯ |waiting on|still running`)

// screenQuiet reports whether a session's screen, captured with its
// styles, shows an empty input box and a footer with no background work.
func screenQuiet(screen string) (bool, string) {
	box, typed, below := inputBoxLines(screen)
	switch {
	case !box:
		return false, "it shows no input box, so it may be asking something"
	case typed:
		return false, "its input box holds typed text"
	}
	footer := ""
	for _, l := range below {
		footer += strings.TrimSpace(stripStyles(l)) + "\n"
	}
	if strings.TrimSpace(footer) == "" {
		return false, "its footer cannot be read"
	}
	if m := backgroundWork.FindString(footer); m != "" {
		return false, "its footer shows background work (" + strings.TrimSpace(m) + ")"
	}
	return true, ""
}

// processRecord is what Claude Code writes for a running process in
// <login>/sessions/<pid>.json.
type processRecord struct {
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
	out, err := exec.Command("docket", args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("docket session: %s", strings.TrimSpace(string(out)))
	}
	return nil
}
