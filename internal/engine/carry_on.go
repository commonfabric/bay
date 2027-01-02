package engine

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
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
	// automatic is set when bay carries the conversation on without being
	// asked. The new pane then opens without moving the person to it, the
	// pane must still be one that CarryOnStopped picks, and the login must
	// have a current quota reading.
	automatic bool
}

// CarryOnResult says what SurfaceCarryOn did.
type CarryOnResult struct {
	Account      string // the new pane's login; "" for the program's default one
	Login        string // that login's folder
	Conversation string // the ID of the conversation that was copied
	Surface      string // the new pane's name, which the stopped pane had
	Stopped      string // the stopped pane's name now
	// StartErr says why it is not known whether Claude started in the new
	// pane.
	StartErr error
}

// LoginName is the new pane's login, as a person reads it.
func (r *CarryOnResult) LoginName() string { return loginName(r.Account) }

func loginName(account string) string {
	if account == "" {
		return "the default login"
	}
	return "login " + account
}

// carryOnLockPath is the lock file that serializes carry-on and move
// hand-overs so they cannot race on the same pane or conversation.
func (e *Engine) carryOnLockPath() string {
	return filepath.Join(filepath.Dir(e.manifestPath), "carry-on")
}

// SurfaceCarryOn lets the conversation of a Claude pane go on under another
// login, in a new pane beside it. It copies the conversation into that
// login's folder and starts Claude there, resuming the copy.
//
// The new pane takes over the stopped one's name and its lifecycle state,
// so that what looks for the bay's session finds the one that works. The
// bay keeps the stopped conversation, which is unchanged, and the command
// that resumes it. When Claude does not start in the new pane, that pane is
// closed and the stopped one is as it was.
//
// Claude waits in the new pane until a person agrees to go on, so the
// stopped pane stays open. FinishCarryOns closes it.
//
// The conversation must have stopped at a usage limit that still holds,
// unless Force is set.
func (e *Engine) SurfaceCarryOn(opts CarryOnOptions) (*CarryOnResult, error) {
	if opts.Now.IsZero() {
		opts.Now = time.Now()
	}
	var c *carrying
	var res *CarryOnResult
	// One hand-over begins at a time, so that two do not copy the same
	// conversation.
	if err := manifest.WithLock(e.carryOnLockPath(), func() (err error) {
		c, res, err = e.beginCarryOn(opts)
		return err
	}); err != nil {
		return nil, err
	}
	started, err := e.claudeStarted(opts.Dock, opts.Bay, c.to)
	if err != nil {
		res.StartErr = err
		return res, nil
	}
	if !started {
		if err := e.takeBack(opts.Dock, opts.Bay, c.from); err != nil {
			return nil, fmt.Errorf("the new pane's Claude did not start under %s; the stopped pane %s was not given its name back: %w: %w", res.LoginName(), c.stopped, errNotSaved, err)
		}
		return nil, fmt.Errorf("the new pane's Claude did not start under %s, or ended at once; the pane %s is left as it was", res.LoginName(), c.name)
	}
	return res, nil
}

// beginCarryOn is the part of SurfaceCarryOn up to the new pane.
func (e *Engine) beginCarryOn(opts CarryOnOptions) (*carrying, *CarryOnResult, error) {
	m, err := e.LoadManifest()
	if err != nil {
		return nil, nil, err
	}
	dock := m.FindDock(opts.Dock)
	if dock == nil {
		return nil, nil, fmt.Errorf("unknown dock %q", opts.Dock)
	}
	bay := dock.FindBayByID(opts.Bay)
	if bay == nil {
		return nil, nil, fmt.Errorf("bay %q not found in dock %q", opts.Bay, opts.Dock)
	}
	s := bay.FindSurface(opts.Surface)
	if s == nil {
		return nil, nil, fmt.Errorf("surface %q not found in bay %q", opts.Surface, opts.Bay)
	}
	if s.Type != manifest.SurfaceTypeAgent || s.Agent == nil || e.Config.AgentProgram(*s.Agent) != "claude" {
		return nil, nil, fmt.Errorf("surface %q is not a Claude agent pane", s.Name)
	}
	if next := bay.CarriedOnIn(s); next != nil {
		return nil, nil, alreadyCarriedOn(s, next)
	}
	// A saved list can name a conversation that the pane's Claude has left
	// since, so only a list made now will do.
	list := e.freshRunning()
	if list == nil {
		return nil, nil, fmt.Errorf("bay cannot make a list of what runs in each pane now, so it is not known which conversation runs in %q; try again", s.Name)
	}
	sess := paneClaude(list, opts.Dock, bay, s)
	if sess == nil || sess.Conversation == "" || sess.File == "" || sess.Login == "" {
		return nil, nil, fmt.Errorf("bay's list of what runs in each pane does not name a Claude conversation running in %q", s.Name)
	}
	limit := limitOf(sess, s, opts.Now)
	if !opts.Force && limit == nil {
		return nil, nil, fmt.Errorf("the conversation in %q is not stopped at a usage limit; --force carries it on all the same", s.Name)
	}
	if opts.automatic {
		if len(waitingCarryOns(m)) >= maxWaitingCarryOns {
			return nil, nil, errCarryOnsWait
		}
		items, err := e.itemWork()
		if err != nil {
			return nil, nil, err
		}
		if why := leftAlone(bay, s, sess, limit, items, opts.Now); why != "" {
			return nil, nil, fmt.Errorf("the conversation in %q is not carried on: %s", s.Name, why)
		}
	}
	to, err := e.carryOnLogin(m, list, *s.Agent, opts, filepath.Clean(sess.Login))
	if err != nil {
		return nil, nil, err
	}
	resume, err := e.leftResume(m, dock, bay, s, sess)
	if err != nil {
		return nil, nil, err
	}
	size, sum, undo, err := copyConversation(sess.File, to.Login, opts.Now)
	if err != nil {
		return nil, nil, fmt.Errorf("copying the conversation to %s: %w", loginName(to.Account), err)
	}

	c := &carrying{
		from: s.ID, pane: s.Tmux.PaneID, agent: *s.Agent, account: s.Account, at: opts.Now,
		on: manifest.CarriedOn{
			Conversation: sess.Conversation, File: sess.File, Size: size, SHA256: sum,
			Name: s.Name, State: s.State, PID: sess.PID, Listed: listMade(list).Unix(),
		},
		left: manifest.LeftConversation{
			ID: sess.Conversation, Login: filepath.Clean(sess.Login), File: sess.File,
			Since: s.CarriedAt, LeftAt: opts.Now.Unix(), Resume: resume,
		},
	}
	if limit != nil && !limit.At.IsZero() {
		c.notice = limit.At.Unix()
	}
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
		lead:     s.Lead,

		Background: opts.automatic,
	}); err != nil {
		undo()
		return nil, nil, err
	}
	res := &CarryOnResult{Account: to.Account, Login: to.Login, Conversation: sess.Conversation, Surface: c.name, Stopped: c.stopped}
	return c, res, nil
}

// leftResume is the shell command that resumes sess, the session in the
// pane of s, under its own login.
func (e *Engine) leftResume(m *manifest.Manifest, dock *manifest.Dock, bay *manifest.Bay, s *manifest.Surface, sess *running.Agent) (string, error) {
	folder := sess.Folder
	if folder == "" {
		folder = homeSurfaceCWD(dock, bay)
	}
	line, err := e.agentLine(dock.Name, *s.Agent, s.Account, folder,
		&resumeTarget{program: running.Claude, login: sess.Login, id: sess.Conversation, folder: folder}, false, m)
	if err != nil {
		return "", err
	}
	return "cd " + shellQuoteAlways(folder) + " && " + line, nil
}

// FinishCarryOns ends the hand-overs that SurfaceCarryOn began, where they
// can end now. The monitor calls it at every check.
//
//   - When Claude has answered in the new pane, the stopped pane is closed.
//   - When the new pane is gone before that, the stopped one gets its name
//     and lifecycle state back.
//   - When the stopped session went on after it was copied, or its pane
//     does not run it any more, the pane stays open, and the record says
//     why.
//
// A move that its command did not finish ends as finishMove says.
//
// A hand-over that cannot be judged now is left for the next call.
func (e *Engine) FinishCarryOns() error {
	m, err := e.LoadManifest()
	if err != nil {
		return err
	}
	var errs []error
	for i := range m.Docks {
		dock := &m.Docks[i]
		for j := range dock.Bays {
			bay := &dock.Bays[j]
			for k := range bay.Surfaces {
				s := &bay.Surfaces[k]
				if s.CarriedOn == nil || (s.CarriedOn.LeftOpen != "" && bay.CarriedOnIn(s) != nil) {
					continue
				}
				finish := e.finishCarryOn
				if s.CarriedOn.Moved && bay.CarriedOnIn(s) != nil {
					finish = e.finishMove
				}
				if err := finish(dock, bay, s); err != nil {
					errs = append(errs, fmt.Errorf("%s/%s:%s: %w", dock.Name, bay.ID, s.Name, err))
				}
			}
		}
	}
	return errors.Join(errs...)
}

// finishCarryOn is FinishCarryOns for the stopped surface s.
func (e *Engine) finishCarryOn(dock *manifest.Dock, bay *manifest.Bay, s *manifest.Surface) error {
	next := bay.CarriedOnIn(s)
	if next == nil {
		return e.takeBack(dock.Name, bay.ID, lastBefore(bay, s.CarriedOn.Surface).ID)
	}
	if s.Tmux == nil || s.Tmux.PaneID == "" {
		return nil
	}
	on := s.CarriedOn
	if info, err := os.Stat(on.File); err != nil || info.Size() != on.Size {
		return e.leaveOpen(dock.Name, bay.ID, s.ID, "its conversation changed after it was copied")
	}
	answered, err := e.answered(dock.Name, bay.ID, next, on)
	if err != nil || !answered {
		return err
	}
	if why, err := e.notSession(dock, bay, s, on); err != nil {
		return err
	} else if why != "" {
		return e.leaveOpen(dock.Name, bay.ID, s.ID, why)
	}
	if data, err := os.ReadFile(on.File); err != nil || sumOf(data) != on.SHA256 {
		return e.leaveOpen(dock.Name, bay.ID, s.ID, "its conversation changed after it was copied")
	}
	if _, err := e.Panes.ClosePaneOf(bayOwner(dock, bay), s.Tmux.WindowID, s.Tmux.PaneID); err != nil {
		return err
	}
	return e.withBay(dock.Name, bay.ID, func(bay *manifest.Bay) error {
		if now := bay.FindSurfaceByID(s.ID); now != nil {
			return bay.RemoveSurface(now.Name)
		}
		return nil
	})
}

// repoint makes the surfaces whose conversation went on in the surface with
// the ID from wait for the one with the ID to.
func repoint(bay *manifest.Bay, from, to int) {
	for i := range bay.Surfaces {
		if c := bay.Surfaces[i].CarriedOn; c != nil && c.Surface == from {
			c.Surface = to
		}
	}
}

// lastBefore is the surface that handed its conversation to the one with
// the given ID. Where the conversation was carried on more than once, it is
// the surface that had it last, and the others wait for the same one. Nil
// when there is none.
func lastBefore(bay *manifest.Bay, id int) *manifest.Surface {
	var last *manifest.Surface
	for i := range bay.Surfaces {
		s := &bay.Surfaces[i]
		if s.CarriedOn != nil && s.CarriedOn.Surface == id && (last == nil || s.CarriedAt > last.CarriedAt) {
			last = s
		}
	}
	return last
}

// answered reports whether the Claude in the pane of next, which has the
// conversation that on names, has answered there since the hand-over. A
// notice of an error, such as a usage limit, is no answer.
func (e *Engine) answered(dockName, bayID string, next *manifest.Surface, on *manifest.CarriedOn) (bool, error) {
	pid, _, err := e.claudePID(dockName, bayID, next.ID)
	if err != nil || pid == 0 {
		return false, err
	}
	a, err := e.claudeAgent(pid)
	if err != nil || a == nil || a.File == "" {
		return false, err
	}
	at := transcript.LastAnswer(a.File)
	return at.Unix() >= next.CarriedAt && at.After(transcript.LastAnswer(on.File)), nil
}

// leaveOpen records why the pane of the stopped surface with the given ID
// is not closed.
func (e *Engine) leaveOpen(dockName, bayID string, id int, why string) error {
	return e.withBay(dockName, bayID, func(bay *manifest.Bay) error {
		if s := bay.FindSurfaceByID(id); s != nil && s.CarriedOn != nil {
			s.CarriedOn.LeftOpen = why
		}
		return nil
	})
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
	return e.agentStarted(dockName, bayID, id, "claude")
}

// agentStarted waits until an agent whose executable base name is comm has
// started in the pane of the surface with the given ID and stayed alive for
// carryWait.settle. It reports false when the process ended, or the pane is
// gone, or the wait is over. An error says that tmux or the processes could
// not be read at the end of the wait.
func (e *Engine) agentStarted(dockName, bayID string, id int, comm string) (bool, error) {
	if comm == "" {
		return false, nil
	}
	w := e.carryWait
	var pid int
	var since time.Time
	for end := time.Now().Add(w.limit); ; time.Sleep(w.every) {
		now, gone, err := e.agentPID(dockName, bayID, id, comm)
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
	return e.agentPID(dockName, bayID, id, "claude")
}

// agentPID is the ID of agentProcess, or 0.
func (e *Engine) agentPID(dockName, bayID string, id int, comm string) (pid int, gone bool, err error) {
	p, gone, err := e.agentProcess(dockName, bayID, id, comm)
	if p == nil {
		return 0, gone, err
	}
	return p.PID, gone, err
}

// agentProcess is the process whose executable base name is comm in the
// pane of the surface with the given ID, or nil. gone reports that the
// surface or its pane is gone. A pane that is not shown to be the bay's is
// an error.
func (e *Engine) agentProcess(dockName, bayID string, id int, comm string) (p *occupant.Process, gone bool, err error) {
	_, dock, bay, s, err := e.surfaceByID(dockName, bayID, id)
	if err != nil {
		return nil, false, err
	}
	if s == nil {
		return nil, true, nil
	}
	pids, err := e.LiveSurfacePanePIDs(dock, bay, s.Name)
	if err != nil {
		return nil, false, err
	}
	root, ok := pids[s.Name]
	if !ok {
		exists, err := e.Panes.PaneExists(s.Tmux.PaneID)
		if err == nil && exists {
			err = fmt.Errorf("its pane %s is not the bay's", s.Tmux.PaneID)
		}
		return nil, err == nil, err
	}
	procs, err := e.processes()
	if err != nil {
		return nil, false, err
	}
	if p := occupant.FindProgram(procs, root, map[string]bool{comm: true}); p != nil {
		return p, false, nil
	}
	return nil, false, nil
}

// takeBack undoes the hand-over from the surface with the given ID: it
// closes the pane that took over, when it is open, and gives the stopped
// one its name and lifecycle state back. It does nothing to a surface that
// handed nothing over.
func (e *Engine) takeBack(dockName, bayID string, from int) error {
	_, dock, bay, s, err := e.surfaceByID(dockName, bayID, from)
	if err != nil || s == nil || s.CarriedOn == nil {
		return err
	}
	if next := bay.CarriedOnIn(s); next != nil && next.Tmux != nil {
		if _, err := e.Panes.ClosePaneOf(bayOwner(dock, bay), next.Tmux.WindowID, next.Tmux.PaneID); err != nil {
			return err
		}
	}
	return e.withBay(dockName, bayID, func(bay *manifest.Bay) error {
		s := bay.FindSurfaceByID(from)
		if s == nil || s.CarriedOn == nil {
			return nil
		}
		on := s.CarriedOn
		s.CarriedOn = nil
		repoint(bay, on.Surface, s.ID)
		bay.DropLeft(on.File)
		if s.State == "" {
			s.State = on.State
		}
		next := bay.FindSurfaceByID(on.Surface)
		if next == nil && bay.FindSurface(on.Name) == nil {
			s.Name = on.Name
		}
		if next != nil {
			free := next.Name == on.Name
			if err := bay.RemoveSurface(next.Name); err != nil {
				return err
			}
			if s := bay.FindSurfaceByID(from); free {
				s.Name = on.Name
			}
		}
		return nil
	})
}

// notSession says why the Claude process in the pane of s is not the
// session that on names, which ran when bay's list was made, or returns ""
// when it is. An error says that this could not be read.
func (e *Engine) notSession(dock *manifest.Dock, bay *manifest.Bay, s *manifest.Surface, on *manifest.CarriedOn) (string, error) {
	pids, err := e.LiveSurfacePanePIDs(dock, bay, s.Name)
	if err != nil {
		return "", err
	}
	pid, ok := pids[s.Name]
	if !ok {
		return fmt.Sprintf("its pane %s is not shown to be the bay's", s.Tmux.PaneID), nil
	}
	procs, err := e.processes()
	if err != nil {
		return "", err
	}
	p := occupant.FindClaude(procs, pid)
	if p == nil {
		return "no Claude runs in its pane", nil
	}
	if p.PID != on.PID || p.Start.After(time.Unix(on.Listed, 0)) {
		taken := "copied"
		if on.Moved {
			taken = "moved"
		}
		return fmt.Sprintf("the Claude in its pane (process %d) is not the session that was %s (process %d)", p.PID, taken, on.PID), nil
	}
	return "", nil
}

// paneClaude is the Claude that list names in the pane of surface s of
// bay, or nil. The pane is found by its tmux ID, because a hand-over changes
// its name.
func paneClaude(list *running.List, dock string, bay *manifest.Bay, s *manifest.Surface) *running.Agent {
	if list == nil || s.Tmux == nil || s.Tmux.PaneID == "" {
		return nil
	}
	for _, p := range list.Panes {
		if p.Dock == dock && p.Bay == bay.ID && p.PaneID == s.Tmux.PaneID {
			if p.Agent != nil && p.Agent.Program == running.Claude {
				return p.Agent
			}
			return nil
		}
	}
	return nil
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

// StoppedAtLimit reports whether a, the agent in surface s, is stopped at a
// usage limit that still holds: a Claude as limitOf says, and a Codex whose
// own session file says so. It is false for other programs.
func StoppedAtLimit(a *running.Agent, s *manifest.Surface, now time.Time) bool {
	if a != nil && a.Program == running.Codex {
		return transcript.LastCodexLimit(ownConversation(a), now).Holds(now)
	}
	return limitOf(a, s, now) != nil
}

// errNoLogin means that no other login can take a conversation over now.
var errNoLogin = errors.New("no login to carry on under")

// carryOnLogin is the login a conversation goes on under, when it ran under
// the login folder current. It is the account requested, or one of the
// other logins of the agent's program. A login that another pane shows to
// be at a usage limit is chosen only when it is requested.
func (e *Engine) carryOnLogin(m *manifest.Manifest, list *running.List, agent string, opts CarryOnOptions, current string) (quota.Candidate, error) {
	requested, now := opts.Account, opts.Now
	if requested != "" {
		if err := e.checkAccount(agent, requested); err != nil {
			return quota.Candidate{}, err
		}
		_, dir, _ := e.Config.AccountLogin(requested, e.Config.AgentProgram(agent))
		if filepath.Clean(dir) == current {
			return quota.Candidate{}, fmt.Errorf("the conversation already runs under login %q", requested)
		}
		return quota.Candidate{Account: requested, Login: dir}, nil
	}
	limited := e.LimitedLogins(list, now, m)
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
	case len(free) > 0:
		var ch quota.Choice
		ok := false
		if e.Logins != nil {
			ch, ok = e.Logins.Choose(context.Background(), free)
		}
		if opts.automatic && (!ok || now.Sub(ch.Reading.ReadAt) >= quota.FreshFor) {
			return quota.Candidate{}, fmt.Errorf("%w: no other Claude login has a current quota reading", errNoLogin)
		}
		if !ok {
			return free[0], nil
		}
		if !ch.Reading.HasRoom(now) {
			return quota.Candidate{}, fmt.Errorf("%w: no other Claude login has quota to spare; the best one is %s (%s), and --account uses it all the same", errNoLogin, loginName(ch.Account), describeReading(ch.Reading, now))
		}
		return ch.Candidate, nil
	case len(full) > 0:
		return quota.Candidate{}, fmt.Errorf("%w: every other Claude login is at a usage limit too: %s", errNoLogin, strings.Join(full, ", "))
	}
	return quota.Candidate{}, fmt.Errorf("there is no other Claude login; name one in [accounts] in the config")
}

// LimitedLogins returns the login folders that are shown to be at a usage
// limit, as a carry-on leaves them out: by an agent that list names, and by
// the record of the open bays in m and of the closed ones.
func (e *Engine) LimitedLogins(list *running.List, now time.Time, m *manifest.Manifest) map[string]bool {
	return limitedLogins(list, now, m, e.archivedBays())
}

// limitedLogins returns the login folders that are shown to be at a usage
// limit: by the agent that runs in a pane that list names, or by a Claude
// conversation that went on under another login, in a bay of one of the
// manifests. The first manifest is that of the open bays.
func limitedLogins(list *running.List, now time.Time, open *manifest.Manifest, closed *manifest.Manifest) map[string]bool {
	limited := map[string]bool{}
	for _, m := range []*manifest.Manifest{open, closed} {
		for i := range m.Docks {
			for j := range m.Docks[i].Bays {
				for _, c := range m.Docks[i].Bays[j].Left {
					if now.Sub(time.Unix(c.LeftAt, 0)) > transcript.LongestLimit {
						continue
					}
					if limitOf(&running.Agent{Program: running.Claude, Login: c.Login, File: c.File}, &manifest.Surface{CarriedAt: c.Since}, now) != nil {
						limited[c.Login] = true
					}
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
		if dock := open.FindDock(p.Dock); dock != nil {
			if bay := dock.FindBayByID(p.Bay); bay != nil {
				if found := bay.FindSurface(p.Surface); found != nil && found.Tmux != nil && found.Tmux.PaneID == p.PaneID {
					s = found
				}
			}
		}
		if StoppedAtLimit(p.Agent, s, now) {
			limited[filepath.Clean(p.Agent.Login)] = true
		}
	}
	return limited
}

// archivedBays is the record of closed bays. It is empty when there is
// none. A warning says when it cannot be read.
func (e *Engine) archivedBays() *manifest.Manifest {
	m, err := manifest.LoadArchive(e.archivePath)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			fmt.Fprintf(e.stderr(), "bay: warning: the record of closed bays cannot be read, so a login that is out of quota in one of them may be chosen: %v\n", err)
		}
		return manifest.New()
	}
	return m
}

// sumOf is the SHA-256 of data, in hexadecimal.
func sumOf(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// copyConversation copies the conversation file from, and the folder of the
// same name beside it when there is one, into the same project under the
// login folder login. What that login already has under those names is kept,
// renamed, unless it is the same. It copies nothing when the file that login
// has holds more than the start of the conversation: that copy went on, and
// has turns the conversation lacks. It returns the size and the SHA-256 of
// the conversation, and undo, which removes what was copied and gives what
// was renamed its name back. After an error nothing is left to undo.
func copyConversation(from, login string, now time.Time) (size int64, sum string, undo func(), err error) {
	none := func() {}
	data, err := os.ReadFile(from)
	if err != nil {
		return 0, "", none, err
	}
	dir := filepath.Join(login, "projects", filepath.Base(filepath.Dir(from)))
	if dir == filepath.Dir(from) {
		return 0, "", none, fmt.Errorf("the conversation is already in %s", dir)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return 0, "", none, err
	}
	to := filepath.Join(dir, filepath.Base(from))
	had, err := os.ReadFile(to)
	if err != nil && !os.IsNotExist(err) {
		return 0, "", none, err
	}
	if err == nil && !bytes.HasPrefix(data, had) {
		return 0, "", none, fmt.Errorf("%s already has this conversation, with turns the stopped one lacks; resume it there, or move that file aside to copy the stopped one over it", to)
	}
	haveFile := err == nil && len(had) == len(data)
	folder := strings.TrimSuffix(from, filepath.Ext(from))
	toFolder := strings.TrimSuffix(to, filepath.Ext(to))
	info, err := os.Stat(folder)
	haveFolder := err != nil || !info.IsDir() || sameFiles(folder, toFolder)

	var undos []func()
	undo = func() {
		for _, u := range slices.Backward(undos) {
			u()
		}
	}
	// replace makes path with write, after it renames what is there.
	replace := func(path string, write func() error) error {
		if _, err := os.Lstat(path); err == nil {
			kept := fmt.Sprintf("%s.replaced-%d", path, now.UnixNano())
			if err := os.Rename(path, kept); err != nil {
				return err
			}
			undos = append(undos, func() { _ = os.Rename(kept, path) })
		}
		undos = append(undos, func() { _ = os.RemoveAll(path) })
		return write()
	}
	if !haveFolder {
		err = replace(toFolder, func() error { return os.CopyFS(toFolder, os.DirFS(folder)) })
		if err != nil {
			undo()
			return 0, "", none, err
		}
	}
	if !haveFile {
		if err := replace(to, func() error { return os.WriteFile(to, data, 0o600) }); err != nil {
			undo()
			return 0, "", none, err
		}
	}
	return int64(len(data)), sumOf(data), undo, nil
}

// sameFiles reports whether the folders a and b hold the same files with
// the same contents.
func sameFiles(a, b string) bool {
	read := func(root string) (map[string]string, error) {
		files := map[string]string{}
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(root, path)
			files[rel] = sumOf(data)
			return err
		})
		return files, err
	}
	// The folder to compare with is often not there, which costs no reading.
	if _, err := os.Stat(b); err != nil {
		return false
	}
	fa, errA := read(a)
	fb, errB := read(b)
	return errA == nil && errB == nil && maps.Equal(fa, fb)
}

// carryOnNote is the message the copied conversation goes on with.
func carryOnNote(account string) string {
	return fmt.Sprintf("Bay copied this conversation to %s, in a new pane of the same bay, because the login it ran under hit a usage limit. "+
		"Bay closes the earlier session once you have answered here, so this one does the work now. "+
		"Background tasks, monitors and scheduled wakeups did not come along, so start again those you still need. "+
		"Carry on with the work from where it stopped.", loginName(account))
}

// carrying is a conversation on its way from one pane of a bay to a new one.
type carrying struct {
	from    int    // the ID of the stopped surface
	pane    string // the stopped surface's tmux pane
	agent   string // the stopped surface's agent name
	account string // the stopped surface's account
	at      time.Time
	on      manifest.CarriedOn        // what the stopped surface records, but for the new one's ID
	left    manifest.LeftConversation // what the bay keeps
	to      int                       // the new surface's ID, once recorded
	name    string                    // the new surface's name, once recorded
	notice  int64                     // when Claude wrote the usage-limit notice, unix seconds; 0 for none
	stopped string                    // the stopped surface's name, once recorded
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
// gone, or its agent, account or conversation has changed or been carried on since.
func (c *carrying) handOver(bay *manifest.Bay, to *manifest.Surface) error {
	s := bay.FindSurfaceByID(c.from)
	if s == nil || s.Tmux == nil || s.Tmux.PaneID != c.pane ||
		s.Agent == nil || *s.Agent != c.agent || s.Account != c.account {
		return fmt.Errorf("the stopped pane was closed, or made again")
	}
	if next := bay.CarriedOnIn(s); next != nil {
		return alreadyCarriedOn(s, next)
	}
	s.Name = uniqueSurfaceName(bay, s.Name+"-stopped")
	c.on.State = s.State
	to.State, s.State = s.State, ""
	to.CarriedAt = c.at.Unix()
	if c.notice != 0 {
		s.CarriedLimit = c.notice
	}
	c.stopped = s.Name
	return nil
}

// record notes on the stopped surface that its conversation goes on in to,
// and that the bay keeps the conversation. A pane that had handed its own
// conversation to the stopped one waits for to as well.
func (c *carrying) record(bay *manifest.Bay, to *manifest.Surface) {
	if s := bay.FindSurfaceByID(c.from); s != nil {
		repoint(bay, s.ID, to.ID)
		c.on.Surface = to.ID
		s.CarriedOn = &c.on
		bay.KeepLeft(c.left)
	}
	c.to, c.name = to.ID, to.Name
}
