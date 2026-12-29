package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/commonfabric/bay/internal/config"
	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/occupant"
	"github.com/commonfabric/bay/internal/quota"
	"github.com/commonfabric/bay/internal/running"
	"github.com/commonfabric/bay/internal/transcript"
)

// SurfaceMoveOptions names an agent pane and the target agent or login
// to move its work to.
type SurfaceMoveOptions struct {
	Dock, Bay, Surface string
	// Agent names the target agent (for example "codex" or "antigravity").
	// Empty keeps the current agent if a same-program login is available,
	// or falls back via fallback_agents when all same-program logins are
	// at or above quota.FullAt.
	Agent string
	// Account names the target login in [accounts]. Empty lets the chooser
	// pick the best available login of the target program.
	Account string
	// Fresh allows starting a fresh session with a mechanical handoff
	// extract when moving between logins of the same Claude program.
	Fresh bool
	// Force moves a pane even when it is mid-turn or its login is not at
	// a usage limit or at or above quota.FullAt. The pane of a Claude that
	// is mid-turn is closed when its turn ends; that of another program
	// stays open.
	Force bool
	// DataDir is bay's data directory where handoff files are saved.
	// Defaults to config.DefaultDataDir().
	DataDir string
	Now     time.Time
}

// SurfaceMoveResult describes what SurfaceMove did.
type SurfaceMoveResult struct {
	Item        string
	FromAgent   string
	FromAccount string
	ToAgent     string
	ToAccount   string
	HandoffPath string
	SameProgram bool
	// Earlier is the earlier pane's name since the hand-over.
	Earlier string
	// StartErr says why it is not known whether the replacement agent
	// started in the new pane. The earlier pane is then open, and
	// FinishCarryOns ends the move.
	StartErr error
	// LeftOpen says why bay does not close the earlier pane, so that both
	// sessions run. Empty when bay closed it or closes it later.
	LeftOpen string
	// CloseErr says why the earlier pane is not closed yet. FinishCarryOns
	// closes it when it can.
	CloseErr error
}

// SurfaceMove moves the work of an agent pane to another login or agent
// program, seeded from the item record, git state, a mechanical extract
// of the prior conversation (up to 40,000 characters), and the original
// transcript path.
//
// Like SurfaceCarryOn, SurfaceMove takes the carry-on lock (never holding
// the manifest/dock lock during quota queries), starts the replacement
// agent in a new pane beside the old one, confirms it runs before ending
// the earlier session, and undoes the new pane if starting or saving
// bay's record fails.
//
// The save that records the new pane also records the hand-over on the
// earlier one, as a carry-on does (manifest.CarriedOn), so that nothing
// starts the same work again, and FinishCarryOns ends a move that stopped
// part way. The earlier pane is closed only as endMove says.
func (e *Engine) SurfaceMove(opts SurfaceMoveOptions) (*SurfaceMoveResult, error) {
	if opts.DataDir == "" {
		opts.DataDir = config.DefaultDataDir()
	}
	var res *SurfaceMoveResult
	// Serialize with SurfaceCarryOn and concurrent moves on the carry-on
	// lock. Quota queries (e.Logins.Choose) run under this lock rather than
	// the manifest/dock lock so other bay commands and the monitor stay
	// unblocked.
	err := manifest.WithLock(e.carryOnLockPath(), func() error {
		var err error
		res, err = e.moveUnderLock(opts)
		return err
	})
	return res, err
}

func (e *Engine) moveUnderLock(opts SurfaceMoveOptions) (*SurfaceMoveResult, error) {
	nowOf := func() time.Time {
		if !opts.Now.IsZero() {
			return opts.Now
		}
		return time.Now()
	}
	now := nowOf()

	// Phase 1: inspect state, verify not part of an active carry-on, verify
	// idle or stopped at a usage limit, choose target, and write handoff.
	snap, err := e.LoadManifest()
	if err != nil {
		return nil, err
	}
	dock := snap.FindDock(opts.Dock)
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
	if s.Type != manifest.SurfaceTypeAgent || s.Agent == nil || *s.Agent == "" {
		return nil, fmt.Errorf("surface %q is not an agent pane", s.Name)
	}
	if err := checkNoCarryOnInProgress(bay, s, e.emptyMoved(dock, bay, s)); err != nil {
		return nil, err
	}

	fromID := s.ID
	fromName := s.Name
	fromAgent := *s.Agent
	fromAccount := s.Account
	fromProgram := e.Config.AgentProgram(fromAgent)

	pids, err := e.LiveSurfacePanePIDs(dock, bay, s.Name)
	if err != nil {
		return nil, err
	}
	if _, ok := pids[s.Name]; !ok || s.Tmux == nil || s.Tmux.PaneID == "" {
		return nil, fmt.Errorf("surface %q has no live pane; restore the bay's panes first", s.Name)
	}
	paneID := s.Tmux.PaneID
	cwd, ok := recoverBayCWD(dock, bay)
	if !ok {
		return nil, fmt.Errorf("bay %q has no folder on record", bay.ID)
	}

	list := e.freshRunning()
	var runAgent *running.Agent
	if p := paneInList(list, opts.Dock, bay, s); p != nil {
		runAgent = p.Agent
	} else if opts.Force && list == nil {
		if p := paneInList(e.runningNow(), opts.Dock, bay, s); p != nil {
			runAgent = p.Agent
		}
	}
	fromLogin := currentSurfaceLogin(e.Config, fromProgram, s, runAgent)
	transcriptPath := ""
	if runAgent != nil && runAgent.File != "" {
		transcriptPath = runAgent.File
	}
	// The conversation as the handoff has it, or an earlier state of it.
	size, sum := digest(transcriptPath)

	atLimit := false
	if !opts.Force {
		atLimit, err = e.checkMoveIdleOrLimit(opts.Dock, bay, s, fromProgram, list, now)
		if err != nil {
			return nil, err
		}
		if !atLimit {
			if err := e.requireLowQuota(fromProgram, fromLogin, s.Name, now); err != nil {
				return nil, err
			}
		}
	}

	toAgent, toAccount, err := e.resolveMoveTarget(opts.Dock, fromAgent, fromProgram, fromLogin, opts.Agent, opts.Account, e.SurfaceFallbacks(opts.Dock, s), now)
	if err != nil {
		return nil, err
	}
	toProgram := e.Config.AgentProgram(toAgent)
	sameProgram := fromProgram == toProgram
	if sameProgram && fromProgram == "claude" && !opts.Fresh {
		return nil, fmt.Errorf("use bay sf carry-on to resume a Claude conversation under another login, pass --fresh to move with a handoff extract, or --agent <other> to move to another program")
	}
	if !e.takesPrompt(toAgent) {
		return nil, fmt.Errorf("agent %q does not take a first instruction; cannot receive a handoff", toAgent)
	}
	if err := e.checkAccount(toAgent, toAccount); err != nil {
		return nil, err
	}
	toComm := e.agentCommandName(toAgent)

	handoffPath, err := e.writeMoveHandoff(opts.DataDir, opts.Dock, bay, s, cwd, fromAgent, fromLogin, toAgent, toAccount, runAgent, now)
	if err != nil {
		return nil, fmt.Errorf("writing handoff: %w", err)
	}

	// Phase 2: re-read manifest, running state, and usage limit after slow
	// quota queries and handoff writing so a session that resumed or changed
	// in the meantime is never replaced.
	now = nowOf()
	snap2, dock2, bay2, s2, err := e.surfaceByID(opts.Dock, opts.Bay, fromID)
	if err != nil {
		_ = os.Remove(handoffPath)
		return nil, err
	}
	if s2 == nil || s2.Tmux == nil || s2.Tmux.PaneID != paneID ||
		s2.Agent == nil || *s2.Agent != fromAgent || s2.Account != fromAccount {
		_ = os.Remove(handoffPath)
		return nil, fmt.Errorf("surface %q changed while preparing the move; try again", fromName)
	}
	empty := e.emptyMoved(dock2, bay2, s2)
	if err := checkNoCarryOnInProgress(bay2, s2, empty); err != nil {
		_ = os.Remove(handoffPath)
		return nil, err
	}
	list2 := e.freshRunning()
	cur := runAgent
	if list2 != nil {
		cur = nil
		if p := paneInList(list2, opts.Dock, bay2, s2); p != nil {
			cur = p.Agent
		}
	}
	atLimit2, idleErr := e.checkMoveIdleOrLimit(opts.Dock, bay2, s2, fromProgram, list2, now)
	_, sum2 := digest(transcriptPath)
	same := sum2 == sum && sameSession(runAgent, cur)
	if !opts.Force {
		err := idleErr
		switch {
		case err != nil:
		case atLimit && !atLimit2:
			err = fmt.Errorf("surface %q is no longer stopped at a usage limit; try again or give --force", s2.Name)
		case !same:
			err = fmt.Errorf("the session in %q went on while the move was prepared; try again or give --force", s2.Name)
		}
		if err != nil {
			_ = os.Remove(handoffPath)
			return nil, err
		}
	}
	on := manifest.CarriedOn{
		Moved: true,
		Name:  s2.Name, State: s2.State, Listed: now.Unix(),
	}
	if cur != nil {
		on.Conversation, on.File, on.PID = cur.Conversation, cur.File, cur.PID
		if made := listMade(list2); !made.IsZero() {
			on.Listed = made.Unix()
		}
	} else if list2 == nil {
		if p, _, err := e.agentProcess(opts.Dock, opts.Bay, fromID, e.agentCommandName(fromAgent)); err == nil && p != nil {
			on.PID = p.PID
		}
	}
	switch {
	case fromProgram != "claude":
		on.LeftOpen = fmt.Sprintf("bay cannot tell whether %s is idle, so it does not close its pane", fromProgram)
	case idleErr != nil || !same:
		on.Working = true
	default:
		on.Size, on.SHA256 = size, sum
	}

	var left *manifest.LeftConversation
	if fromProgram == "claude" {
		sess := paneClaude(list2, opts.Dock, bay2, s2)
		if sess == nil && opts.Force {
			sess = runAgent
		}
		if sess != nil && sess.Program == running.Claude && sess.Conversation != "" && sess.File != "" && sess.Login != "" {
			if resume, err := e.leftResume(snap2, dock2, bay2, s2, sess); err == nil {
				left = &manifest.LeftConversation{
					ID:     sess.Conversation,
					Login:  filepath.Clean(sess.Login),
					File:   sess.File,
					Since:  s2.CarriedAt,
					LeftAt: now.Unix(),
					Resume: resume,
				}
			}
		}
	}

	// Phase 3: start the replacement agent in a new pane beside the old one
	// via SurfaceAdd (which rolls back the new pane if saving bay's record
	// fails), confirm the new agent runs, and only then close the old pane.
	mv := &moving{
		from:    fromID,
		pane:    paneID,
		agent:   fromAgent,
		account: fromAccount,
		at:      now,
		on:      on,
		left:    left,
		empty:   empty,
	}
	prompt := moveOpeningPrompt(bay2.Item, fromAgent, toAgent, handoffPath)
	if err := e.SurfaceAdd(SurfaceAddOptions{
		DockName: opts.Dock,
		BayName:  opts.Bay,
		Type:     manifest.SurfaceTypeAgent,
		Name:     s2.Name,
		Agent:    toAgent,
		Account:  toAccount,
		SplitDir: "h",
		Prompt:   prompt,
		move:     mv,
		lead:     e.leadAfterMove(opts.Dock, LeadOf(s2), toAgent),
	}); err != nil {
		_ = os.Remove(handoffPath)
		return nil, err
	}

	res := &SurfaceMoveResult{
		Item:        bay2.Item,
		FromAgent:   fromAgent,
		FromAccount: fromAccount,
		ToAgent:     toAgent,
		ToAccount:   toAccount,
		HandoffPath: handoffPath,
		SameProgram: sameProgram,
		Earlier:     mv.oldName,
		LeftOpen:    on.LeftOpen,
	}
	started, startErr := e.agentStarted(opts.Dock, opts.Bay, mv.to, toComm)
	if startErr != nil {
		res.StartErr = startErr
		return res, nil
	}
	if !started {
		// The agent can have started again as another process.
		if p, _, err := e.agentProcess(opts.Dock, opts.Bay, mv.to, toComm); err != nil || p != nil {
			if res.StartErr = err; err == nil {
				res.StartErr = fmt.Errorf("it started again as process %d", p.PID)
			}
			return res, nil
		}
		if undoErr := e.takeBack(opts.Dock, opts.Bay, mv.from); undoErr != nil {
			return nil, fmt.Errorf("the new pane's %s did not start; the earlier pane %s was not given its name back: %w: %w", toAgent, mv.oldName, errNotSaved, undoErr)
		}
		_ = os.Remove(handoffPath)
		return nil, fmt.Errorf("the new pane's %s did not start, or ended at once; the pane %s is left as it was", toAgent, mv.on.Name)
	}
	res.LeftOpen, res.CloseErr = e.endMove(opts.Dock, opts.Bay, mv.from, nowOf())
	return res, nil
}

// moving is the work of a pane on its way to a new pane of the same bay.
type moving struct {
	from    int    // the ID of the old surface
	pane    string // the old surface's tmux pane
	agent   string // the old surface's agent name
	account string // the old surface's account
	at      time.Time
	on      manifest.CarriedOn         // what the old surface records, but for the new one's ID
	left    *manifest.LeftConversation // what the bay keeps; nil for nothing
	empty   map[int]bool               // as checkNoCarryOnInProgress takes it
	to      int                        // the new surface's ID, once recorded
	oldName string                     // the old surface's name, once recorded
}

func (mv *moving) splitTarget(bay *manifest.Bay) *manifest.Surface {
	if s := bay.FindSurfaceByID(mv.from); s != nil && s.Tmux != nil && s.Tmux.WindowID != "" {
		return s
	}
	return nil
}

// handOver gives the old surface's name and lifecycle state to to, which is
// not in the bay yet.
func (mv *moving) handOver(bay *manifest.Bay, to *manifest.Surface) error {
	s := bay.FindSurfaceByID(mv.from)
	if s == nil || s.Tmux == nil || s.Tmux.PaneID != mv.pane ||
		s.Agent == nil || *s.Agent != mv.agent || s.Account != mv.account {
		return fmt.Errorf("surface %q changed while preparing the move; try again", mv.on.Name)
	}
	if err := checkNoCarryOnInProgress(bay, s, mv.empty); err != nil {
		return err
	}
	s.Name = uniqueSurfaceName(bay, s.Name+"-moving")
	mv.oldName = s.Name
	mv.on.State = s.State
	to.State, s.State = s.State, ""
	to.CarriedAt = mv.at.Unix()
	return nil
}

// record notes on the old surface that its work goes on in to, and that the
// bay keeps its conversation. A pane that had handed its work to the old one
// waits for to as well.
func (mv *moving) record(bay *manifest.Bay, to *manifest.Surface) {
	if s := bay.FindSurfaceByID(mv.from); s != nil {
		repoint(bay, s.ID, to.ID)
		mv.on.Surface = to.ID
		s.CarriedOn = &mv.on
		if mv.left != nil {
			bay.KeepLeft(*mv.left)
		}
	}
	mv.to = to.ID
}

// errStillWorks means that the session of a pane whose work was moved with
// force has not ended its turn.
var errStillWorks = errors.New("its session is not known to be idle yet")

// endMove closes the pane of the surface from, whose work goes on in an
// agent that runs in another pane, and removes the surface.
//
// The pane is closed only when a Claude runs in it and movedOn finds that its
// session is the one that was moved and does nothing. Otherwise the pane
// stays open, the record says why, and so does leftOpen. An error means that
// the pane is open and can be closed later: the session cannot be read now,
// or it was moved with force while it worked and has not ended its turn
// (errStillWorks).
func (e *Engine) endMove(dockName, bayID string, from int, now time.Time) (leftOpen string, err error) {
	_, dock, bay, s, err := e.surfaceByID(dockName, bayID, from)
	if err != nil || s == nil || s.CarriedOn == nil || s.Tmux == nil {
		return "", err
	}
	if exists, err := e.Tmux.PaneExists(s.Tmux.PaneID); err != nil {
		return s.CarriedOn.LeftOpen, err
	} else if !exists {
		return "", e.removeMoved(dockName, bayID, from)
	}
	if s.CarriedOn.LeftOpen != "" {
		return s.CarriedOn.LeftOpen, nil
	}
	why, err := e.movedOn(dock, bay, s, now)
	if err != nil {
		return "", err
	}
	if why != "" {
		return why, e.leaveOpen(dockName, bayID, from, why)
	}
	if _, err := e.Tmux.KillPaneOf(bayOwner(dock, bay), s.Tmux.WindowID, s.Tmux.PaneID); err != nil {
		return "", err
	}
	return "", e.removeMoved(dockName, bayID, from)
}

// movedOn says why the pane of s, whose work was moved, is not to be closed,
// or returns "" when it is. An error says that this is not known yet.
//
// It is for the pane of a Claude, which names its status. The record of a
// pane of another program says from the hand-over on that it stays open.
func (e *Engine) movedOn(dock *manifest.Dock, bay *manifest.Bay, s *manifest.Surface, now time.Time) (string, error) {
	on := s.CarriedOn
	if why, err := e.notSession(dock, bay, s, on); err != nil || why != "" {
		return why, err
	}
	if !on.Working && on.SHA256 == "" {
		return "its conversation could not be read when its work was moved", nil
	}
	a := paneClaude(e.freshRunning(), dock.Name, bay, s)
	if a == nil || a.Conversation == "" {
		return "", fmt.Errorf("bay cannot read now which conversation runs in %q", s.Name)
	}
	if a.PID != on.PID || a.Conversation != on.Conversation {
		return "its session is not known to be in the conversation that was moved", nil
	}
	works := a.Status == "busy" || a.Status == "shell"
	switch {
	case a.Status == "idle" || (!works && limitOf(a, s, now) != nil):
	case on.Working:
		return "", errStillWorks
	case works:
		return "its session began to work after its work was moved", nil
	case a.Status == "waiting":
		return "its session waits for an answer", nil
	default:
		return "", fmt.Errorf("it is not known whether %q is idle (Claude status %q)", s.Name, a.Status)
	}
	if !on.Working {
		if _, sum := digest(on.File); sum != on.SHA256 {
			return "its conversation changed after its work was moved", nil
		}
	}
	return "", nil
}

// removeMoved removes the closed surface from, whose work was moved. The
// surface that took its work over takes its place in the window's layout.
func (e *Engine) removeMoved(dockName, bayID string, from int) error {
	return e.withBay(dockName, bayID, func(bay *manifest.Bay) error {
		old := bay.FindSurfaceByID(from)
		if old == nil {
			return nil
		}
		if next := bay.CarriedOnIn(old); next != nil && old.Tmux != nil && next.Tmux != nil && next.Tmux.SplitFrom == old.ID {
			next.Tmux.SplitFrom = old.Tmux.SplitFrom
			next.Tmux.SplitDir = old.Tmux.SplitDir
		}
		return bay.RemoveSurface(old.Name)
	})
}

// finishMove ends a move that its command did not finish, where it can end
// now: the surface s handed its work to another surface of bay.
//
//   - When the agent runs in the other pane, endMove ends the move.
//   - When it does not run there after the time that a move waits, both
//     panes stay open, and the record says why. The agent may have run and
//     ended, so this does not show that the work was not taken over.
//
// It does nothing while a move or a carry-on is under way.
func (e *Engine) finishMove(dock *manifest.Dock, bay *manifest.Bay, s *manifest.Surface) error {
	dockName, bayID, from := dock.Name, bay.ID, s.ID
	err := manifest.TryLock(e.carryOnLockPath(), func() error {
		_, _, bay, s, err := e.surfaceByID(dockName, bayID, from)
		if err != nil || s == nil || s.CarriedOn == nil || s.Tmux == nil {
			return err
		}
		next := bay.CarriedOnIn(s)
		if next == nil || next.Agent == nil {
			return nil
		}
		comm := e.agentCommandName(*next.Agent)
		if comm == "" {
			return nil
		}
		p, gone, err := e.agentProcess(dockName, bayID, next.ID, comm)
		if err != nil || gone {
			return err
		}
		if p == nil {
			if time.Since(time.Unix(next.CarriedAt, 0)) <= e.carryWait.limit {
				return nil
			}
			return e.leaveOpen(dockName, bayID, from, fmt.Sprintf("no %s runs in the pane that has its work", comm))
		}
		if time.Since(p.Start) < e.carryWait.settle {
			return nil
		}
		if _, err := e.endMove(dockName, bayID, from, time.Now()); !errors.Is(err, errStillWorks) {
			return err
		}
		return nil
	})
	if errors.Is(err, manifest.ErrLocked) {
		return nil
	}
	return err
}

// digest is the size and the SHA-256 of the file at path, or 0 and "" when
// it cannot be read.
func digest(path string) (int64, string) {
	if path == "" {
		return 0, ""
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, ""
	}
	return int64(len(data)), sumOf(data)
}

// sameSession reports whether a and b, either of which can be nil for no
// agent, are the same process with the same conversation.
func sameSession(a, b *running.Agent) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.PID == b.PID && a.Conversation == b.Conversation && a.File == b.File
}

// emptyMoved returns the IDs of the surfaces that handed their work to s by a
// move and in whose panes no agent runs, such as the shell that recovery
// leaves there. A pane that cannot be read is not among them.
func (e *Engine) emptyMoved(dock *manifest.Dock, bay *manifest.Bay, s *manifest.Surface) map[int]bool {
	empty := map[int]bool{}
	for i := range bay.Surfaces {
		old := &bay.Surfaces[i]
		if old.CarriedOn == nil || !old.CarriedOn.Moved || old.CarriedOn.Surface != s.ID {
			continue
		}
		pids, err := e.LiveSurfacePanePIDs(dock, bay, old.Name)
		pid, live := pids[old.Name]
		if err != nil || !live {
			continue
		}
		procs, err := e.processes()
		if err != nil || !slices.ContainsFunc(procs, func(p occupant.Process) bool { return p.PID == pid }) {
			continue
		}
		names := map[string]bool{running.Claude: true, running.Codex: true, running.Antigravity: true}
		if old.Agent != nil {
			names[e.agentCommandName(*old.Agent)] = true
		}
		empty[old.ID] = occupant.FindProgram(procs, pid, names) == nil
	}
	return empty
}

// checkNoCarryOnInProgress refuses both panes of a hand-over, by a carry-on
// or a move, while both are open. The surfaces in empty, from which s took
// its work over and which run no agent, do not count.
func checkNoCarryOnInProgress(bay *manifest.Bay, s *manifest.Surface, empty map[int]bool) error {
	kind := func(on *manifest.CarriedOn) string {
		if on.Moved {
			return "move"
		}
		return "carry-on"
	}
	if next := bay.CarriedOnIn(s); next != nil {
		return fmt.Errorf("surface %q is part of a %s that is under way (continues in %q); finish or close %q first", s.Name, kind(s.CarriedOn), next.Name, next.Name)
	}
	for i := range bay.Surfaces {
		prev := &bay.Surfaces[i]
		if prev.CarriedOn == nil || prev.CarriedOn.Surface != s.ID || empty[prev.ID] {
			continue
		}
		if prev.CarriedOn.LeftOpen != "" {
			return fmt.Errorf("surface %q took its work over from %q, which is still open; close %q first", s.Name, prev.Name, prev.Name)
		}
		k := kind(prev.CarriedOn)
		return fmt.Errorf("surface %q is part of a %s that is under way (from %q); wait for the %s to finish or close %q first", s.Name, k, prev.Name, k, prev.Name)
	}
	return nil
}

// paneInList returns the pane entry of list matching surface s by tmux pane
// ID, or nil.
func paneInList(list *running.List, dock string, bay *manifest.Bay, s *manifest.Surface) *running.Pane {
	if list == nil || s.Tmux == nil || s.Tmux.PaneID == "" {
		return nil
	}
	for i := range list.Panes {
		p := &list.Panes[i]
		if p.Dock == dock && p.Bay == bay.ID && p.PaneID == s.Tmux.PaneID {
			return p
		}
	}
	return nil
}

// checkMoveIdleOrLimit verifies that surface s is safe to move without
// --force: for Claude it reads the fresh running list's Status and limitOf
// (ignoring tmux bells and @bay-waiting marks, which fail both ways); for
// other programs without a session Status it falls back to tmux waiting state.
// atLimit is that of StoppedAtLimit.
func (e *Engine) checkMoveIdleOrLimit(dock string, bay *manifest.Bay, s *manifest.Surface, program string, list *running.List, now time.Time) (atLimit bool, err error) {
	if program == "claude" {
		if list == nil {
			return false, fmt.Errorf("bay cannot make a list of what runs in each pane now, so it is not known whether %q is idle; try again or give --force", s.Name)
		}
		p := paneInList(list, dock, bay, s)
		if p == nil {
			return false, fmt.Errorf("bay's list of what runs in each pane does not name %q; try again or give --force", s.Name)
		}
		if p.Agent == nil {
			return false, nil
		}
		if p.Agent.Program != running.Claude {
			return false, fmt.Errorf("surface %q is running %s instead of Claude; wait or give --force", s.Name, p.Agent.Program)
		}
		if p.Agent.Status == "busy" || p.Agent.Status == "shell" {
			return false, fmt.Errorf("surface %q appears to be mid-turn (Claude status %q); wait for its turn to finish or give --force", s.Name, p.Agent.Status)
		}
		if limitOf(p.Agent, s, now) != nil {
			return true, nil
		}
		if p.Agent.Status == "idle" || p.Agent.Status == "waiting" {
			return false, nil
		}
		return false, fmt.Errorf("surface %q is not known to be idle (Claude status %q); wait for its turn to finish or give --force", s.Name, p.Agent.Status)
	}
	p := paneInList(list, dock, bay, s)
	if p != nil && p.Agent == nil {
		return false, nil
	}
	waiting, err := e.Tmux.WaitingOrBellPaneIDs(dock)
	if err != nil {
		return false, fmt.Errorf("it is not known whether %q waits for input: %w", s.Name, err)
	}
	if !waiting[s.Tmux.PaneID] {
		return false, fmt.Errorf("surface %q appears to be mid-turn (not waiting for input); wait for its turn to finish or give --force", s.Name)
	}
	return p != nil && StoppedAtLimit(p.Agent, s, now), nil
}

// agentCommandName returns the executable base name for agentName, as
// ps reports it in Comm.
func (e *Engine) agentCommandName(agentName string) string {
	info, ok := e.Config.ResolveAgent(agentName)
	if !ok {
		return ""
	}
	fields := strings.Fields(info.Command)
	if len(fields) == 0 {
		return ""
	}
	return filepath.Base(fields[0])
}

func currentSurfaceLogin(cfg *config.Config, program string, s *manifest.Surface, runAgent *running.Agent) string {
	if runAgent != nil && runAgent.Login != "" {
		return runAgent.Login
	}
	if s.Account != "" {
		if _, dir, ok := cfg.AccountFolder(s.Account); ok {
			return dir
		}
	}
	return config.ProgramDefaultFolder(program)
}

func (e *Engine) requireLowQuota(program, login, surface string, now time.Time) error {
	if e.Logins != nil && login != "" {
		ch, ok := e.Logins.Choose(context.Background(), []quota.Candidate{{Program: program, Login: login}})
		if ok && ch.Reading.UsedAt(now) >= quota.FullAt {
			return nil
		}
	}
	return fmt.Errorf("surface %q is not stopped at a usage limit or at %.0f%%+ quota; give --force to move it anyway", surface, quota.FullAt)
}

// otherLogin is the account of the best login of program that is below
// quota.FullAt and is not the one in folder login. ok is false when there
// is none, and when no such login has a usage reading.
func (e *Engine) otherLogin(program, login string, now time.Time) (account string, ok bool) {
	if e.Logins == nil {
		return "", false
	}
	var others []quota.Candidate
	for _, c := range LoginCandidates(e.Config, program) {
		if filepath.Clean(c.Login) != filepath.Clean(login) {
			others = append(others, c)
		}
	}
	if len(others) == 0 {
		return "", false
	}
	ch, ok := e.Logins.Choose(context.Background(), others)
	if !ok || !ch.Reading.HasRoom(now) {
		return "", false
	}
	return ch.Account, true
}

// resolveMoveTarget is the agent and account that a pane's work moves to.
// With neither named, it chooses among the pane's program and fallbacks.
// It never returns the program and login that the pane already runs.
func (e *Engine) resolveMoveTarget(dockName, fromAgent, fromProgram, fromLogin, reqAgent, reqAccount string, fallbacks []quota.FallbackAgent, now time.Time) (string, string, error) {
	toProgram := fromProgram
	if reqAgent != "" {
		toProgram = e.Config.AgentProgram(reqAgent)
	}
	if reqAccount != "" {
		if prog, dir, ok := e.Config.AccountLogin(reqAccount, toProgram); ok && prog == fromProgram && filepath.Clean(dir) == filepath.Clean(fromLogin) {
			return "", "", fmt.Errorf("the pane already runs under account %q; give another --account, or --agent for another program", reqAccount)
		}
	}
	if reqAgent != "" {
		if err := e.validateAgentName(reqAgent); err != nil {
			return "", "", err
		}
		account := reqAccount
		switch {
		case account != "":
		case toProgram == fromProgram:
			var ok bool
			if account, ok = e.otherLogin(fromProgram, fromLogin, now); !ok {
				return "", "", fmt.Errorf("no other %s login with quota below %.0f%% found; give --account, or --agent for another program", fromProgram, quota.FullAt)
			}
		default:
			_, account = e.chooseAgentAndAccount(dockName, reqAgent, true, true)
		}
		return reqAgent, account, nil
	}
	if reqAccount != "" {
		prog, _, ok := e.Config.AccountLogin(reqAccount, toProgram)
		if !ok {
			return "", "", fmt.Errorf("account %q is not configured; add [accounts.%s] to the config", reqAccount, reqAccount)
		}
		if prog == fromProgram {
			return fromAgent, reqAccount, nil
		}
		return prog, reqAccount, nil
	}
	// Neither --agent nor --account specified: prefer another login of the
	// same program below FullAt, then walk the fallbacks.
	if e.Logins != nil {
		if account, ok := e.otherLogin(fromProgram, fromLogin, now); ok {
			return fromAgent, account, nil
		}
		for _, fb := range fallbacks {
			cands := LoginCandidates(e.Config, fb.Program)
			if len(cands) == 0 {
				continue
			}
			if ch, ok := e.Logins.Choose(context.Background(), cands); ok && ch.Reading.HasRoom(now) {
				return fb.Agent, ch.Account, nil
			}
		}
	}
	return "", "", fmt.Errorf("no alternate login or fallback agent with quota below %.0f%% found; specify --agent or --account", quota.FullAt)
}

// ownConversation is the file of the conversation that a, the agent of a
// pane, has. It is empty when bay found the conversation only as the newest
// one in the pane's folder, which can be that of another pane.
func ownConversation(a *running.Agent) string {
	if a == nil || (a.Found != running.FoundRecord && a.Found != running.FoundOpenFile) {
		return ""
	}
	return a.File
}

// handoffExtract is the extract of the conversation in path, which agent a
// has. When there is none, why says the reason.
func handoffExtract(a *running.Agent, path string) (ext transcript.HandoffExtract, why string) {
	if path == "" {
		return ext, "bay does not know which conversation ran in this pane"
	}
	var err error
	switch a.Program {
	case running.Claude:
		ext, err = transcript.ExtractClaudeHandoff(path, transcript.MaxHandoffChars)
	case running.Codex:
		ext, err = transcript.ExtractCodexHandoff(path, transcript.MaxHandoffChars)
	default:
		return ext, fmt.Sprintf("bay does not read the conversations of %s", a.Program)
	}
	if err != nil {
		return ext, "bay could not read the conversation log"
	}
	if len(ext.Messages) == 0 && ext.Summary == "" {
		return ext, "bay found no messages in the conversation log"
	}
	return ext, ""
}

func (e *Engine) writeMoveHandoff(dataDir, dockName string, bay *manifest.Bay, s *manifest.Surface, cwd, fromAgent, fromLogin, toAgent, toAccount string, from *running.Agent, now time.Time) (string, error) {
	transcriptPath := ownConversation(from)
	extract, noExtract := handoffExtract(from, transcriptPath)

	branch, _ := e.Git.CurrentBranch(cwd)
	head, _ := e.Git.Head(cwd)
	dirty, _ := e.Git.IsDirty(cwd)
	changed, _ := e.Git.StatusCount(cwd)

	doc := transcript.FormatHandoffDoc(transcript.HandoffDocInput{
		Dock:           dockName,
		BayID:          bay.ID,
		Surface:        s.Name,
		Item:           bay.Item,
		CWD:            cwd,
		FromAgent:      fromAgent,
		FromLogin:      fromLogin,
		ToAgent:        toAgent,
		ToAccount:      toAccount,
		Branch:         branch,
		Head:           head,
		Dirty:          dirty,
		ChangedFiles:   changed,
		TranscriptPath: transcriptPath,
		Extract:        extract,
		NoExtract:      noExtract,
	})

	dir := filepath.Join(dataDir, "handoffs")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	safeName := strings.NewReplacer("/", "-", ":", "-", " ", "-").Replace(fmt.Sprintf("%s-%s-%s-%d.md", dockName, bay.ID, s.Name, now.Unix()))
	path := filepath.Join(dir, safeName)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(doc), 0o600); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, path); err != nil {
		return "", err
	}
	return path, nil
}

func moveOpeningPrompt(item, fromAgent, toAgent, handoffPath string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Continue the work in this bay (moved from %s to %s because of quota). Read the handoff file %s first — it has the git state, and an extract of the earlier conversation and the path of its log when bay knows them.", fromAgent, toAgent, handoffPath)
	if item != "" {
		fmt.Fprintf(&b, " Then run `docket show %s` and continue from its record.", item)
	}
	return b.String()
}
