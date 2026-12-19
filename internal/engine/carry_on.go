package engine

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/occupant"
	"github.com/commonfabric/bay/internal/quota"
	"github.com/commonfabric/bay/internal/running"
	"github.com/commonfabric/bay/internal/transcript"
)

// CarryOnOptions names the agent pane whose conversation is to go on, and
// the login it goes on under.
type CarryOnOptions struct {
	Dock, Bay, Surface string
	// Account is the login to go on under, a key of the config's accounts.
	// Empty chooses one of the program's other logins.
	Account string
	// Force carries on a conversation that is not stopped at a usage limit.
	Force bool
	Now   time.Time
}

// CarryOnResult says what SurfaceCarryOn did.
type CarryOnResult struct {
	Account      string // the new pane's login; "" for the program's default one
	Login        string // that login's folder
	Conversation string // the ID of the conversation that was copied
	Surface      string // the new pane's name, which the stopped pane had
	Stopped      string // the stopped pane's name now; "" when it is closed
	// LeftErr says why the stopped pane was left open. Its session may go
	// on by itself when its limit resets.
	LeftErr error
}

// LoginName is the new pane's login, as a person reads it.
func (r *CarryOnResult) LoginName() string { return loginName(r.Account) }

func loginName(account string) string {
	if account == "" {
		return "the default login"
	}
	return "login " + account
}

// SurfaceCarryOn lets the conversation of a Claude pane go on under another
// login, in a new pane beside it. It copies the conversation into that
// login's folder and starts Claude there, resuming the copy.
//
// Once Claude runs in the new pane, the stopped pane is closed, because
// Claude goes on by itself when the limit resets, and two sessions would do
// the same work. Its conversation is unchanged, and the bay keeps the
// command that resumes it. The new pane takes over its name and its
// lifecycle state, so that what looks for the bay's session finds the one
// that works. When Claude does not start in the new pane, that pane is
// closed instead and the stopped one is as it was.
//
// The conversation must have stopped at a usage limit that still holds,
// unless Force is set.
func (e *Engine) SurfaceCarryOn(opts CarryOnOptions) (*CarryOnResult, error) {
	if opts.Now.IsZero() {
		opts.Now = time.Now()
	}
	m, err := e.LoadManifest()
	if err != nil {
		return nil, err
	}
	dock := m.FindDock(opts.Dock)
	if dock == nil {
		return nil, fmt.Errorf("unknown dock %q", opts.Dock)
	}
	bay := dock.FindBayByID(opts.Bay)
	if bay == nil {
		return nil, fmt.Errorf("bay %q not found in dock %q", opts.Bay, opts.Dock)
	}
	s := bay.FindSurface(opts.Surface)
	if s == nil {
		return nil, fmt.Errorf("surface %q not found in bay %q", opts.Surface, opts.Bay)
	}
	if s.Type != manifest.SurfaceTypeAgent || s.Agent == nil || e.Config.AgentProgram(*s.Agent) != "claude" {
		return nil, fmt.Errorf("surface %q is not a Claude agent pane", s.Name)
	}
	if next := bay.CarriedOnIn(s); next != nil {
		return nil, alreadyCarriedOn(s, next)
	}
	list := e.runningNow()
	sess := paneClaude(list, opts.Dock, bay, s)
	if sess == nil || sess.Conversation == "" || sess.File == "" || sess.Login == "" {
		return nil, fmt.Errorf("bay's list of what runs in each pane does not name a Claude conversation running in %q", s.Name)
	}
	if !opts.Force && limitOf(sess, s, opts.Now) == nil {
		return nil, fmt.Errorf("the conversation in %q is not stopped at a usage limit; --force carries it on all the same", s.Name)
	}
	to, err := e.carryOnLogin(m, list, *s.Agent, opts.Account, filepath.Clean(sess.Login), opts.Now)
	if err != nil {
		return nil, err
	}
	if err := copyConversation(sess.File, to.Login, opts.Now); err != nil {
		return nil, fmt.Errorf("copying the conversation to %s: %w", loginName(to.Account), err)
	}

	c := &carrying{from: s.ID, pane: s.Tmux.PaneID, conversation: sess.Conversation, login: filepath.Clean(sess.Login), file: sess.File, at: opts.Now}
	if err := e.SurfaceAdd(SurfaceAddOptions{
		DockName: opts.Dock,
		BayName:  opts.Bay,
		Type:     manifest.SurfaceTypeAgent,
		Name:     s.Name,
		Agent:    *s.Agent,
		Account:  to.Account,
		SplitDir: "h",
		Prompt:   carryOnNote(to.Account),
		carry:    c,
	}); err != nil {
		return nil, err
	}
	res := &CarryOnResult{Account: to.Account, Login: to.Login, Conversation: sess.Conversation, Surface: c.name, Stopped: c.stopped}
	started, err := e.claudeStarted(opts.Dock, opts.Bay, c.to)
	if err != nil {
		res.LeftErr = fmt.Errorf("whether Claude started in the new pane is not known: %w", err)
		return res, nil
	}
	if !started {
		if err := e.takeBack(opts.Dock, opts.Bay, c); err != nil {
			return nil, fmt.Errorf("the new pane's Claude did not start under %s; the stopped pane %s is left open, and was not given its name back: %w", res.LoginName(), c.stopped, err)
		}
		return nil, fmt.Errorf("the new pane's Claude did not start under %s, or ended at once; the pane %s is left as it was", res.LoginName(), c.name)
	}
	if res.LeftErr = e.closeStopped(opts.Dock, opts.Bay, s.ID, sess, listMade(list), opts.Now); res.LeftErr == nil {
		res.Stopped = ""
	}
	return res, nil
}

// closeStopped closes the pane of the surface stopped in bay, and with it
// sess, the session in it, whose conversation goes on elsewhere. The bay
// keeps the conversation and the command that resumes it. It closes nothing
// unless the pane is still the bay's and the Claude process in it is sess,
// which ran when the list that names it was made.
func (e *Engine) closeStopped(dockName, bayID string, stopped int, sess *running.Agent, made, now time.Time) error {
	m, dock, bay, s, err := e.surfaceByID(dockName, bayID, stopped)
	if err != nil {
		return err
	}
	if s == nil || s.Agent == nil || s.Tmux == nil {
		return fmt.Errorf("the stopped pane was closed")
	}
	if err := e.runsSession(dock, bay, s, sess, made); err != nil {
		return err
	}
	folder := sess.Folder
	if folder == "" {
		folder = homeSurfaceCWD(dock, bay)
	}
	resume, err := e.agentLine(dockName, *s.Agent, s.Account, folder,
		&resumeTarget{program: running.Claude, login: sess.Login, id: sess.Conversation, folder: folder}, m)
	if err != nil {
		return err
	}
	left := manifest.LeftConversation{
		ID: sess.Conversation, Login: filepath.Clean(sess.Login), File: sess.File,
		Since: s.CarriedAt, LeftAt: now.Unix(),
		Resume: "cd " + shellQuoteAlways(folder) + " && " + resume,
	}
	owner, windowID, paneID := bayOwner(dock, bay), s.Tmux.WindowID, s.Tmux.PaneID
	// Killing the pane this process runs in ends the process, so the record
	// is complete before that.
	own := e.runsIn(nil, paneID)
	remove := func(bay *manifest.Bay) error {
		if s := bay.FindSurfaceByID(stopped); s != nil && s.Tmux != nil && s.Tmux.PaneID == paneID {
			return bay.RemoveSurface(s.Name)
		}
		return nil
	}
	if err := e.withBay(dockName, bayID, func(bay *manifest.Bay) error {
		bay.KeepLeft(left)
		if own {
			return remove(bay)
		}
		return nil
	}); err != nil {
		return err
	}
	if _, err := e.Tmux.KillPaneOf(owner, windowID, paneID); err != nil {
		_ = e.withBay(dockName, bayID, func(bay *manifest.Bay) error {
			bay.DropLeft(left)
			return nil
		})
		return err
	}
	if own {
		return nil
	}
	return e.withBay(dockName, bayID, remove)
}

// surfaceByID reads the manifest and finds the surface with the given ID in
// the bay. The surface is nil when the bay has none.
func (e *Engine) surfaceByID(dockName, bayID string, id int) (*manifest.Manifest, *manifest.Dock, *manifest.Bay, *manifest.Surface, error) {
	m, err := e.LoadManifest()
	if err != nil {
		return nil, nil, nil, nil, err
	}
	dock := m.FindDock(dockName)
	if dock == nil {
		return nil, nil, nil, nil, fmt.Errorf("unknown dock %q", dockName)
	}
	bay := dock.FindBayByID(bayID)
	if bay == nil {
		return nil, nil, nil, nil, fmt.Errorf("bay %q not found in dock %q", bayID, dockName)
	}
	return m, dock, bay, bay.FindSurfaceByID(id), nil
}

// startWait is how long a carry-on waits for Claude to start in the new
// pane. Claude has started once the same process has run for settle: one
// that cannot resume the conversation ends within seconds.
type startWait struct {
	limit, settle, every time.Duration
}

var carryOnWait = startWait{limit: 45 * time.Second, settle: 5 * time.Second, every: 500 * time.Millisecond}

// claudeStarted waits until Claude has started in the pane of the surface
// with the given ID. It reports false when Claude ended, or the pane is
// gone, or the wait is over. An error says that tmux or the processes could
// not be read at the end of the wait.
func (e *Engine) claudeStarted(dockName, bayID string, id int) (bool, error) {
	w := e.carryWait
	var pid int
	var since time.Time
	for end := time.Now().Add(w.limit); ; time.Sleep(w.every) {
		now, gone, err := e.claudePID(dockName, bayID, id)
		switch {
		case err != nil:
		case gone, pid != 0 && now != pid:
			return false, nil
		case now != 0 && pid == 0:
			pid, since = now, time.Now()
		}
		if err == nil && pid != 0 && time.Since(since) >= w.settle {
			return true, nil
		}
		if (err != nil || pid == 0) && !time.Now().Before(end) {
			return false, err
		}
	}
}

// claudePID is the Claude process in the pane of the surface with the given
// ID, or 0. gone reports that the surface or its pane is gone. A pane that
// is not shown to be the bay's is an error.
func (e *Engine) claudePID(dockName, bayID string, id int) (pid int, gone bool, err error) {
	_, dock, bay, s, err := e.surfaceByID(dockName, bayID, id)
	if err != nil {
		return 0, false, err
	}
	if s == nil {
		return 0, true, nil
	}
	pids, err := e.LiveSurfacePanePIDs(dock, bay, s.Name)
	if err != nil {
		return 0, false, err
	}
	root, ok := pids[s.Name]
	if !ok {
		exists, err := e.Tmux.PaneExists(s.Tmux.PaneID)
		if err == nil && exists {
			err = fmt.Errorf("its pane %s is not the bay's", s.Tmux.PaneID)
		}
		return 0, err == nil, err
	}
	procs, err := e.processes()
	if err != nil {
		return 0, false, err
	}
	if p := occupant.FindClaude(procs, root); p != nil {
		return p.PID, false, nil
	}
	return 0, false, nil
}

// takeBack undoes the hand-over of c to the surface with the ID to: it
// closes that pane, and gives the stopped one its name and lifecycle state
// back.
func (e *Engine) takeBack(dockName, bayID string, c *carrying) error {
	_, dock, bay, s, err := e.surfaceByID(dockName, bayID, c.to)
	if err != nil {
		return err
	}
	if s != nil && s.Tmux != nil {
		if _, err := e.Tmux.KillPaneOf(bayOwner(dock, bay), s.Tmux.WindowID, s.Tmux.PaneID); err != nil {
			return err
		}
	}
	return e.withBay(dockName, bayID, func(bay *manifest.Bay) error {
		if s := bay.FindSurfaceByID(c.to); s != nil {
			if err := bay.RemoveSurface(s.Name); err != nil {
				return err
			}
		}
		if s := bay.FindSurfaceByID(c.from); s != nil {
			s.CarriedOn = nil
			s.Name = uniqueSurfaceName(bay, c.name)
			s.State = c.state
		}
		return nil
	})
}

// runsSession returns nil when the Claude process in the pane of s is
// sess, and started before made, when the list that names sess was made.
// Otherwise it says why it is not.
func (e *Engine) runsSession(dock *manifest.Dock, bay *manifest.Bay, s *manifest.Surface, sess *running.Agent, made time.Time) error {
	pids, err := e.LiveSurfacePanePIDs(dock, bay, s.Name)
	if err != nil {
		return err
	}
	pid, ok := pids[s.Name]
	if !ok {
		return fmt.Errorf("its pane %s is not the bay's", s.Tmux.PaneID)
	}
	procs, err := e.processes()
	if err != nil {
		return err
	}
	p := occupant.FindClaude(procs, pid)
	if p == nil {
		return fmt.Errorf("no Claude runs in its pane")
	}
	if p.PID != sess.PID || made.IsZero() || p.Start.After(made) {
		return fmt.Errorf("the Claude in its pane (process %d) is not the session bay's list names (process %d)", p.PID, sess.PID)
	}
	return nil
}

// paneClaude is the Claude that list names in the pane of surface s of
// bay, while its process runs, or nil.
func paneClaude(list *running.List, dock string, bay *manifest.Bay, s *manifest.Surface) *running.Agent {
	p := list.Find(dock, bay.ID, s.Name)
	if p == nil || p.Agent == nil || p.Agent.Program != running.Claude || s.Tmux == nil || p.PaneID != s.Tmux.PaneID {
		return nil
	}
	return p.Agent
}

// listMade is when list was made, or zero.
func listMade(list *running.List) time.Time {
	if list == nil {
		return time.Time{}
	}
	made, _ := time.Parse(time.RFC3339, list.Made)
	return made
}

func alreadyCarriedOn(s, next *manifest.Surface) error {
	return fmt.Errorf("the conversation in %q already goes on in %q; to carry it on again, close that pane first", s.Name, next.Name)
}

// limitOf is the usage limit that a, the Claude in surface s, is stopped
// at. It is nil when there is none, when it no longer holds, when the
// notice is not Claude's notice of a usage limit, and when the notice is
// from before s took the conversation over.
func limitOf(a *running.Agent, s *manifest.Surface, now time.Time) *transcript.Limit {
	if a == nil || a.Program != running.Claude || a.File == "" {
		return nil
	}
	limit := transcript.LastLimit(a.File, now)
	if !limit.Holds(now) || limit.Kind == "" || (s.CarriedAt != 0 && limit.At.Before(time.Unix(s.CarriedAt, 0))) {
		return nil
	}
	return limit
}

// carryOnLogin is the login a conversation goes on under, when it ran under
// the login folder current. It is the account requested, or one of the
// other logins of the agent's program. A login that another pane shows to
// be at a usage limit is chosen only when it is requested.
func (e *Engine) carryOnLogin(m *manifest.Manifest, list *running.List, agent, requested, current string, now time.Time) (quota.Candidate, error) {
	if requested != "" {
		if err := e.checkAccount(agent, requested); err != nil {
			return quota.Candidate{}, err
		}
		_, dir, _ := e.Config.AccountFolder(requested)
		if filepath.Clean(dir) == current {
			return quota.Candidate{}, fmt.Errorf("the conversation already runs under login %q", requested)
		}
		return quota.Candidate{Account: requested, Login: dir}, nil
	}
	limited := limitedLogins(m, list, now)
	var free []quota.Candidate
	var full []string
	for _, cand := range LoginCandidates(e.Config, "claude") {
		switch {
		case filepath.Clean(cand.Login) == current:
		case limited[filepath.Clean(cand.Login)]:
			full = append(full, loginName(cand.Account))
		default:
			free = append(free, cand)
		}
	}
	switch {
	case len(free) == 1:
		return free[0], nil
	case len(free) > 1:
		if e.Logins != nil {
			if ch, ok := e.Logins.Choose(context.Background(), free); ok {
				return ch.Candidate, nil
			}
		}
		return free[0], nil
	case len(full) > 0:
		return quota.Candidate{}, fmt.Errorf("every other Claude login is at a usage limit too: %s", strings.Join(full, ", "))
	}
	return quota.Candidate{}, fmt.Errorf("there is no other Claude login; name one in [accounts] in the config")
}

// limitedLogins returns the login folders that a pane of any bay shows to
// be at a usage limit: the Claude that runs in it, or the session that
// stopped in it and was carried on. A conversation that a bay keeps after
// its pane was closed counts too.
func limitedLogins(m *manifest.Manifest, list *running.List, now time.Time) map[string]bool {
	limited := map[string]bool{}
	for i := range m.Docks {
		for j := range m.Docks[i].Bays {
			for _, c := range m.Docks[i].Bays[j].Left {
				if limitOf(&running.Agent{Program: running.Claude, Login: c.Login, File: c.File}, &manifest.Surface{CarriedAt: c.Since}, now) != nil {
					limited[c.Login] = true
				}
			}
			for k := range m.Docks[i].Bays[j].Surfaces {
				s := &m.Docks[i].Bays[j].Surfaces[k]
				if c := s.CarriedOn; c != nil && c.Login != "" && limitOf(&running.Agent{Program: running.Claude, Login: c.Login, File: c.File}, s, now) != nil {
					limited[filepath.Clean(c.Login)] = true
				}
			}
		}
	}
	if list == nil {
		return limited
	}
	for _, p := range list.Panes {
		if p.Agent == nil || p.Agent.Login == "" {
			continue
		}
		s := &manifest.Surface{}
		if dock := m.FindDock(p.Dock); dock != nil {
			if bay := dock.FindBayByID(p.Bay); bay != nil {
				if found := bay.FindSurface(p.Surface); found != nil && found.Tmux != nil && found.Tmux.PaneID == p.PaneID {
					s = found
				}
			}
		}
		if limitOf(p.Agent, s, now) != nil {
			limited[filepath.Clean(p.Agent.Login)] = true
		}
	}
	return limited
}

// copyConversation copies the conversation file from, and the folder of the
// same name beside it when there is one, into the same project under the
// login folder login. What that login already has under those names is kept,
// renamed. It copies nothing when the file that login has holds more than
// the start of the conversation: that copy went on, and has turns the
// conversation lacks.
func copyConversation(from, login string, now time.Time) error {
	data, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	dir := filepath.Join(login, "projects", filepath.Base(filepath.Dir(from)))
	if dir == filepath.Dir(from) {
		return fmt.Errorf("the conversation is already in %s", dir)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	to := filepath.Join(dir, filepath.Base(from))
	folder := strings.TrimSuffix(from, filepath.Ext(from))
	toFolder := strings.TrimSuffix(to, filepath.Ext(to))
	if had, err := os.ReadFile(to); err == nil && !bytes.HasPrefix(data, had) {
		return fmt.Errorf("%s already has this conversation, with turns the stopped one lacks; resume it there, or move that file aside to copy the stopped one over it", to)
	} else if err != nil && !os.IsNotExist(err) {
		return err
	}
	for _, path := range []string{to, toFolder} {
		if _, err := os.Lstat(path); err == nil {
			if err := os.Rename(path, fmt.Sprintf("%s.replaced-%d", path, now.UnixNano())); err != nil {
				return err
			}
		}
	}
	if info, err := os.Stat(folder); err == nil && info.IsDir() {
		if err := os.CopyFS(toFolder, os.DirFS(folder)); err != nil {
			return err
		}
	}
	return os.WriteFile(to, data, 0o600)
}

// carryOnNote is the message the copied conversation goes on with.
func carryOnNote(account string) string {
	return fmt.Sprintf("Bay copied this conversation to %s, in a new pane of the same bay, because the login it ran under hit a usage limit. "+
		"Bay closes the earlier session, so this one does the work now. "+
		"Background tasks, monitors and scheduled wakeups did not come along, so start again those you still need. "+
		"Carry on with the work from where it stopped.", loginName(account))
}

// carrying is a conversation on its way from one pane of a bay to a new one.
type carrying struct {
	from         int    // the ID of the stopped surface
	pane         string // the stopped surface's tmux pane
	login, file  string // the login folder the conversation ran under, and its file there
	conversation string // the conversation's ID
	at           time.Time
	to           int    // the new surface's ID, once recorded
	name         string // the new surface's name, once recorded
	state        string // the lifecycle state the new surface took over
	stopped      string // the stopped surface's name, once recorded
}

// splitTarget is the surface the new pane opens beside: the stopped one.
func (c *carrying) splitTarget(bay *manifest.Bay) *manifest.Surface {
	if s := bay.FindSurfaceByID(c.from); s != nil && s.Tmux != nil && s.Tmux.WindowID != "" {
		return s
	}
	return nil
}

// handOver gives the stopped surface's name and lifecycle state to to,
// which is not in the bay yet. It is an error when the stopped surface is
// gone, or its conversation has changed or been carried on since.
func (c *carrying) handOver(bay *manifest.Bay, to *manifest.Surface) error {
	s := bay.FindSurfaceByID(c.from)
	if s == nil || s.Tmux == nil || s.Tmux.PaneID != c.pane {
		return fmt.Errorf("the stopped pane was closed, or made again")
	}
	if next := bay.CarriedOnIn(s); next != nil {
		return alreadyCarriedOn(s, next)
	}
	s.Name = uniqueSurfaceName(bay, s.Name+"-stopped")
	to.State, s.State = s.State, ""
	c.state = to.State
	to.CarriedAt = c.at.Unix()
	c.stopped = s.Name
	return nil
}

// record notes on the stopped surface that its conversation goes on in to.
func (c *carrying) record(bay *manifest.Bay, to *manifest.Surface) {
	if s := bay.FindSurfaceByID(c.from); s != nil {
		s.CarriedOn = &manifest.CarriedOn{Conversation: c.conversation, Surface: to.ID, Login: c.login, File: c.file}
	}
	c.to, c.name = to.ID, to.Name
}
