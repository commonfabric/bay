package cli

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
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
	// closeSurface closes the surface of the bay ref.
	closeSurface func(ref, surface string) error
	// startBay creates a bay for the area with an agent given prompt, and
	// returns the bay as dock/bay.
	startBay func(area, prompt string) (string, error)
	// startDesk starts the desk with prompt, replacing any desk window.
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
	switch {
	case s.Pane != "" && (s.Working || s.recent(now)):
		return t.tell(s, line), nil
	case desk:
		if err := t.startDesk(prompt); err != nil {
			return "", err
		}
		if s.Pane != "" {
			return fmt.Sprintf("started a new desk session; the old one was last active %s ago and is closed", ago(now, s.Active)), nil
		}
		return "started the desk", nil
	case s.Ref != "":
		if err := t.startIn(s.Ref, prompt); err != nil {
			return "", err
		}
		if s.Pane == "" {
			return "started a session in " + s.Ref, nil
		}
		// The new agent is started before the old one is closed, so the
		// bay is never left without a surface, which would close it.
		if err := t.closeSurface(s.Ref, s.Surface); err != nil {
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
	res, err := runWho(eng, occupant.RealSystem{}, dock+":"+bay)
	if err != nil || !res.Occupied || res.Pane == "" {
		return s, nil
	}
	s.Surface, s.Pane, s.Working = res.Surface, res.Pane, res.Status == "busy"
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
		startDesk: func(prompt string) error {
			_, _ = realTmux("kill-window", "-t", "="+deskTarget)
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
