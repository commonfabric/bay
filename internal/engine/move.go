package engine

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/commonfabric/bay/internal/config"
	"github.com/commonfabric/bay/internal/manifest"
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
	// a usage limit or at or above quota.FullAt.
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
	// StartErr says why it is not known whether the replacement agent
	// started in the new pane. When non-nil, the earlier pane is left open.
	StartErr error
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
	if err := checkNoCarryOnInProgress(bay, s); err != nil {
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

	toAgent, toAccount, err := e.resolveMoveTarget(opts.Dock, fromAgent, fromProgram, fromLogin, opts.Agent, opts.Account, now)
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

	handoffPath, err := e.writeMoveHandoff(opts.DataDir, opts.Dock, bay, s, cwd, fromAgent, fromLogin, toAgent, toAccount, transcriptPath, now)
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
	if err := checkNoCarryOnInProgress(bay2, s2); err != nil {
		_ = os.Remove(handoffPath)
		return nil, err
	}
	list2 := e.freshRunning()
	if !opts.Force {
		atLimit2, err := e.checkMoveIdleOrLimit(opts.Dock, bay2, s2, fromProgram, list2, now)
		if err != nil {
			_ = os.Remove(handoffPath)
			return nil, err
		}
		if atLimit && !atLimit2 {
			_ = os.Remove(handoffPath)
			return nil, fmt.Errorf("surface %q is no longer stopped at a usage limit; try again or give --force", s2.Name)
		}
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
		name:    s2.Name,
		left:    left,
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
	}
	started, startErr := e.agentStarted(opts.Dock, opts.Bay, mv.to, toComm)
	if startErr != nil {
		res.StartErr = startErr
		return res, nil
	}
	if !started {
		if undoErr := e.undoMove(opts.Dock, opts.Bay, mv); undoErr != nil {
			return nil, fmt.Errorf("the new pane's %s did not start; the earlier pane %s was not given its name back: %w: %w", toAgent, mv.oldName, errNotSaved, undoErr)
		}
		_ = os.Remove(handoffPath)
		return nil, fmt.Errorf("the new pane's %s did not start, or ended at once; the pane %s is left as it was", toAgent, mv.name)
	}
	if err := e.closeMovedPane(opts.Dock, opts.Bay, mv); err != nil {
		return nil, err
	}
	return res, nil
}

// moving tracks an in-flight SurfaceMove between the old surface and the
// replacement surface opened beside it.
type moving struct {
	from    int    // the ID of the old surface
	pane    string // the old surface's tmux pane
	agent   string // the old surface's agent name
	account string // the old surface's account
	name    string // the old surface's original name
	state   string // the old surface's lifecycle state
	left    *manifest.LeftConversation
	to      int    // the new surface's ID, once recorded
	oldName string // the old surface's temporary name during the move
}

func (mv *moving) splitTarget(bay *manifest.Bay) *manifest.Surface {
	if s := bay.FindSurfaceByID(mv.from); s != nil && s.Tmux != nil && s.Tmux.WindowID != "" {
		return s
	}
	return nil
}

func (mv *moving) handOver(bay *manifest.Bay, to *manifest.Surface) error {
	s := bay.FindSurfaceByID(mv.from)
	if s == nil || s.Tmux == nil || s.Tmux.PaneID != mv.pane ||
		s.Agent == nil || *s.Agent != mv.agent || s.Account != mv.account {
		return fmt.Errorf("surface %q changed while preparing the move; try again", mv.name)
	}
	if err := checkNoCarryOnInProgress(bay, s); err != nil {
		return err
	}
	mv.state = s.State
	s.Name = uniqueSurfaceName(bay, s.Name+"-moving")
	mv.oldName = s.Name
	to.State, s.State = s.State, ""
	return nil
}

func (mv *moving) record(bay *manifest.Bay, to *manifest.Surface) {
	if mv.left != nil {
		bay.KeepLeft(*mv.left)
	}
	mv.to = to.ID
}

// undoMove rolls back a move whose replacement agent did not start: it
// closes the new pane when still open, removes its surface, restores the
// earlier surface's name and lifecycle state, and drops the Left entry.
func (e *Engine) undoMove(dockName, bayID string, mv *moving) error {
	_, dock, bay, next, err := e.surfaceByID(dockName, bayID, mv.to)
	if err != nil {
		return err
	}
	if next != nil && next.Tmux != nil && next.Tmux.PaneID != "" {
		if _, err := e.Tmux.KillPaneOf(bayOwner(dock, bay), next.Tmux.WindowID, next.Tmux.PaneID); err != nil {
			return err
		}
	}
	return e.withBay(dockName, bayID, func(bay *manifest.Bay) error {
		if mv.left != nil {
			bay.DropLeft(mv.left.File)
		}
		if next := bay.FindSurfaceByID(mv.to); next != nil {
			if err := bay.RemoveSurface(next.Name); err != nil {
				return err
			}
		}
		if old := bay.FindSurfaceByID(mv.from); old != nil {
			if bay.FindSurface(mv.name) == nil {
				old.Name = mv.name
			}
			if old.State == "" {
				old.State = mv.state
			}
		}
		return nil
	})
}

// closeMovedPane ends the earlier pane once the replacement agent has been
// confirmed running, and removes its surface entry while preserving the
// layout root relationship on the replacement surface.
func (e *Engine) closeMovedPane(dockName, bayID string, mv *moving) error {
	_, dock, bay, old, err := e.surfaceByID(dockName, bayID, mv.from)
	if err != nil || old == nil {
		return err
	}
	if old.Tmux != nil && old.Tmux.PaneID != "" {
		if _, err := e.Tmux.KillPaneOf(bayOwner(dock, bay), old.Tmux.WindowID, old.Tmux.PaneID); err != nil {
			return err
		}
	}
	return e.withBay(dockName, bayID, func(bay *manifest.Bay) error {
		oldNow := bay.FindSurfaceByID(mv.from)
		if oldNow == nil {
			return nil
		}
		if nextNow := bay.FindSurfaceByID(mv.to); nextNow != nil && oldNow.Tmux != nil && nextNow.Tmux != nil && nextNow.Tmux.SplitFrom == oldNow.ID {
			nextNow.Tmux.SplitFrom = oldNow.Tmux.SplitFrom
			nextNow.Tmux.SplitDir = oldNow.Tmux.SplitDir
		}
		return bay.RemoveSurface(oldNow.Name)
	})
}

// checkNoCarryOnInProgress refuses both panes of a carry-on hand-over that
// is still under way (both the stopped pane and the new pane carrying it on).
func checkNoCarryOnInProgress(bay *manifest.Bay, s *manifest.Surface) error {
	if next := bay.CarriedOnIn(s); next != nil {
		return fmt.Errorf("surface %q is part of a carry-on that is under way (continues in %q); finish or close %q first", s.Name, next.Name, next.Name)
	}
	if prev := lastBefore(bay, s.ID); prev != nil {
		return fmt.Errorf("surface %q is part of a carry-on that is under way (from %q); wait for the carry-on to finish or close %q first", s.Name, prev.Name, prev.Name)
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
	if p := paneInList(list, dock, bay, s); p != nil && p.Agent == nil {
		return false, nil
	}
	waiting, err := e.Tmux.WaitingOrBellPaneIDs(dock)
	if err != nil || !waiting[s.Tmux.PaneID] {
		return false, fmt.Errorf("surface %q appears to be mid-turn (not waiting for input); wait for its turn to finish or give --force", s.Name)
	}
	return false, nil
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

func (e *Engine) resolveMoveTarget(dockName, fromAgent, fromProgram, fromLogin, reqAgent, reqAccount string, now time.Time) (string, string, error) {
	if reqAgent != "" {
		if err := e.validateAgentName(reqAgent); err != nil {
			return "", "", err
		}
		account := reqAccount
		if account == "" {
			_, account = e.chooseAgentAndAccount(dockName, reqAgent, true, true)
		}
		return reqAgent, account, nil
	}
	if reqAccount != "" {
		prog, _, ok := e.Config.AccountFolder(reqAccount)
		if !ok {
			return "", "", fmt.Errorf("account %q is not configured; add [accounts.%s] to the config", reqAccount, reqAccount)
		}
		if prog == fromProgram {
			return fromAgent, reqAccount, nil
		}
		return prog, reqAccount, nil
	}
	// Neither --agent nor --account specified: prefer another login of the
	// same program below FullAt, then walk fallback_agents.
	if e.Logins != nil {
		var otherSame []quota.Candidate
		for _, c := range LoginCandidates(e.Config, fromProgram) {
			if c.Login != fromLogin {
				otherSame = append(otherSame, c)
			}
		}
		if len(otherSame) > 0 {
			if ch, ok := e.Logins.Choose(context.Background(), otherSame); ok && ch.Reading.UsedAt(now) < quota.FullAt {
				return fromAgent, ch.Account, nil
			}
		}
		for _, fb := range e.Config.ResolvedFallbackAgents(dockName, fromAgent) {
			if !e.takesPrompt(fb) {
				continue
			}
			cands := LoginCandidates(e.Config, e.Config.AgentProgram(fb))
			if len(cands) == 0 {
				continue
			}
			if ch, ok := e.Logins.Choose(context.Background(), cands); ok && ch.Reading.UsedAt(now) < quota.FullAt {
				return fb, ch.Account, nil
			}
		}
	}
	return "", "", fmt.Errorf("no alternate login or fallback agent with quota below %.0f%% found; specify --agent or --account", quota.FullAt)
}

func (e *Engine) writeMoveHandoff(dataDir, dockName string, bay *manifest.Bay, s *manifest.Surface, cwd, fromAgent, fromLogin, toAgent, toAccount, transcriptPath string, now time.Time) (string, error) {
	var extract transcript.HandoffExtract
	if transcriptPath != "" {
		if ext, err := transcript.ExtractClaudeHandoff(transcriptPath, transcript.MaxHandoffChars); err == nil {
			extract = ext
		}
	}
	if len(extract.Messages) == 0 && extract.Summary == "" {
		conv := transcript.Reader{}.Gather(cwd)
		if !conv.IsEmpty() {
			extract = transcript.ExtractConversationHandoff(conv, transcript.MaxHandoffChars)
		}
	}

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
	fmt.Fprintf(&b, "Continue the work in this bay (moved from %s to %s because of quota). Read the handoff file %s first — it has the git state, an extract of the earlier conversation, and the full transcript path.", fromAgent, toAgent, handoffPath)
	if item != "" {
		fmt.Fprintf(&b, " Then run `docket show %s` and continue from its record.", item)
	}
	return b.String()
}
