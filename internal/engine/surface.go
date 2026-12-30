package engine

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"slices"
	"time"

	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/panes"
	"github.com/commonfabric/bay/internal/running"
)

// uniqueSurfaceName returns a name that doesn't collide with existing surfaces.
// If "shell" is taken, tries "shell-2", "shell-3", etc.
func uniqueSurfaceName(bay *manifest.Bay, name string) string {
	if bay.FindSurface(name) == nil {
		return name
	}
	for i := 2; ; i++ {
		candidate := fmt.Sprintf("%s-%d", name, i)
		if bay.FindSurface(candidate) == nil {
			return candidate
		}
	}
}

func (e *Engine) preferredSplitTarget(bay *manifest.Bay) *manifest.Surface {
	if paneID, err := e.Panes.CurrentPaneID(); err == nil {
		for i := range bay.Surfaces {
			s := &bay.Surfaces[i]
			if s.Tmux != nil && s.Tmux.PaneID == paneID {
				return s
			}
		}
	}
	if bay.LastFocused != 0 {
		if s := bay.FindSurfaceByID(bay.LastFocused); s != nil && s.Tmux != nil && s.Tmux.WindowID != "" {
			return s
		}
	}
	for i := len(bay.Surfaces) - 1; i >= 0; i-- {
		s := &bay.Surfaces[i]
		if s.Tmux != nil && s.Tmux.WindowID != "" {
			return s
		}
	}
	return nil
}

func closedEntryForSurface(bayID string, s *manifest.Surface, closedAt int64) (manifest.ClosedEntry, bool) {
	if s.Backend != manifest.SurfaceBackendTmux {
		return manifest.ClosedEntry{}, false
	}
	entry := manifest.ClosedEntry{
		ClosedAt: closedAt,
		Kind:     manifest.ClosedKindSurface,
		Surface: &manifest.ClosedSurface{
			Bay:  bayID,
			Name: s.Name,
			Type: s.Type,
		},
	}
	if s.Agent != nil {
		entry.Surface.Agent = *s.Agent
		entry.Surface.Account = s.Account
		entry.Surface.Lead = s.Lead
	}
	if s.Command != nil {
		entry.Surface.Command = *s.Command
	}
	if s.Tmux != nil {
		// Preserve split direction and layout group so restore can rejoin
		// the original tmux window if any siblings survive. SplitDir=""
		// identifies a root pane; restoring into an existing layout group
		// uses split-window -fb to insert at the root position.
		entry.Surface.SplitDir = s.Tmux.SplitDir
		entry.Surface.LayoutGroup = s.Tmux.LayoutGroup
	}
	return entry, true
}

// lastSurfaceInLayoutGroup returns the most-recently-added surviving
// surface in the given layout group, or nil if none. Restore uses this
// as the split target so a re-created pane appends to the end of the
// current tmux pane stack — which matches user expectation for "delete
// the last pane, restore it" (the common case). Splitting against the
// first surface instead would place the new pane next to the root and
// visually insert it into the middle of the stack.
func lastSurfaceInLayoutGroup(bay *manifest.Bay, layoutGroup int) *manifest.Surface {
	if layoutGroup == 0 {
		return nil
	}
	for i := len(bay.Surfaces) - 1; i >= 0; i-- {
		s := &bay.Surfaces[i]
		if s.Tmux != nil && s.Tmux.LayoutGroup == layoutGroup && s.Tmux.PaneID != "" {
			return s
		}
	}
	return nil
}

// inferRestoreAxis picks the split axis ("h" or "v") for a root-pane
// restore into an existing layout group. A root pane's own SplitDir is
// empty by definition, so we consult siblings: if any sibling was
// created with SplitDir="h", the group is horizontally split and the
// restored root pane should be inserted with -h. Defaults to "v" if no
// sibling has a recorded split (single-pane window).
func inferRestoreAxis(bay *manifest.Bay, layoutGroup int) string {
	for i := range bay.Surfaces {
		s := &bay.Surfaces[i]
		if s.Tmux == nil || s.Tmux.LayoutGroup != layoutGroup {
			continue
		}
		if s.Tmux.SplitDir == "h" || s.Tmux.SplitDir == "v" {
			return s.Tmux.SplitDir
		}
	}
	return "v"
}

// SurfaceAddOptions holds the parameters for adding a surface.
type SurfaceAddOptions struct {
	DockName string
	BayName  string
	Type     manifest.SurfaceType
	Name     string
	Agent    string
	// Account is the login an agent surface starts under, a key of the
	// config's accounts table, or "" for the program's default login.
	Account string
	// AllowFallback permits choosing an alternate agent program when
	// Account is empty and all logins of Agent's program are at or above
	// quota.FullAt.
	AllowFallback bool
	Command       string
	SplitDir      string

	// RestoreLayoutGroup, when non-zero, asks SurfaceAdd to place the new
	// surface in the existing tmux window of that layout group if any
	// sibling survives. Used by undo-close so a restored pane rejoins its
	// original window (splitting against a surviving sibling) rather than
	// creating a new tmux window. When SplitDir is "" and a sibling
	// exists, SurfaceAdd uses `tmux split-window -fb` so the pane lands
	// at the root position (top/left) of the layout group.
	RestoreLayoutGroup int

	// Prompt is the first instruction of an agent surface that takes one,
	// or "" for none.
	Prompt string

	// Resume, when true, launches an agent surface with the agent's
	// configured resume_args (e.g. `claude --continue`) so the prior
	// session is picked up. Used by undo-close so restoring an agent
	// surface continues its previous conversation rather than starting
	// fresh. Ignored for non-agent surfaces.
	Resume bool

	// Conversation, when not nil, is the conversation that an agent surface
	// resumes, under Account. Its program is the one Agent runs.
	Conversation *manifest.Conversation

	// lead is Surface.Lead of an agent surface.
	lead string
	// carry, when not nil, starts the agent on a copy of the conversation
	// of another pane of the bay, beside that pane.
	carry *carrying
	// move, when not nil, starts a replacement agent in a new pane beside
	// the surface being moved, taking over its name and lifecycle state.
	move *moving
	// background opens the pane without making it, or its window, the one
	// that the person types in.
	background bool
}

// errNotSaved means that bay's record could not be written.
var errNotSaved = errors.New("bay's record cannot be saved")

// recorded reports whether bay's record, read again, has the surface s of
// the bay with its tmux pane.
func (e *Engine) recorded(dockName, bayID string, s *manifest.Surface) bool {
	_, _, _, now, err := e.surfaceByID(dockName, bayID, s.ID)
	return err == nil && now != nil && now.Tmux != nil && now.Tmux.PaneID == s.Tmux.PaneID
}

// SurfaceAdd adds a new surface to a bay.
func (e *Engine) SurfaceAdd(opts SurfaceAddOptions) error {
	dockName := opts.DockName
	bayID := opts.BayName
	surfaceType := opts.Type
	name := opts.Name
	agent := opts.Agent
	cmd := opts.Command
	splitDir := opts.SplitDir
	accountAgent := agent
	if surfaceType != manifest.SurfaceTypeAgent {
		accountAgent = ""
	}
	if err := e.checkAccount(accountAgent, opts.Account); err != nil {
		return err
	}
	// A resumed conversation stays with the login it was kept under.
	if surfaceType == manifest.SurfaceTypeAgent {
		if err := e.validateAgentName(agent); err != nil {
			return err
		}
		if opts.Account == "" && !opts.Resume && opts.Conversation == nil && opts.carry == nil && opts.move == nil {
			asked := agent
			agent, opts.Account = e.chooseAgentAndAccount(dockName, agent, !opts.AllowFallback && !e.Config.OwnFallbacks(agent), opts.Prompt != "")
			opts.lead = e.leadFor(asked, agent)
		}
	}
	m, err := e.LoadManifest()
	if err != nil {
		return err
	}

	dock := m.FindDock(dockName)
	if dock == nil {
		return fmt.Errorf("unknown dock %q", dockName)
	}
	bay := dock.FindBayByID(bayID)
	if bay == nil {
		if manifest.IsReservedBayID(bayID) {
			if err := validateResolvableHome(dock); err != nil {
				return err
			}
			home, err := newHomeBay(dock)
			if err != nil {
				return err
			}
			bay = &home
		} else {
			return fmt.Errorf("bay %q not found in dock %q", bayID, dockName)
		}
	}
	// Nothing is started in a bay that cleanup is removing. AddSurface
	// refuses it too, for a claim made since.
	if beingClosed(bay) {
		return manifest.ErrBayClosing
	}
	if manifest.IsReservedBayID(bayID) {
		if err := validateResolvableHome(dock); err != nil {
			return err
		}
		if err := e.ensureDockSessionForHomeSurface(dockName, dock); err != nil {
			return err
		}
	}
	cwd := homeSurfaceCWD(dock, bay)

	// Determine the layout group — find an existing tmux window to split into,
	// or create a new one.
	var tmuxWindowID string
	var tmuxSplitTargetID string
	var layoutGroup int
	var splitFromSurface int
	splitBefore := false
	splitAxis := splitDir

	owner := bayOwner(dock, bay)
	canSplit := len(bay.Surfaces) > 0 && (opts.RestoreLayoutGroup > 0 || splitDir != "")

	if opts.RestoreLayoutGroup > 0 && canSplit {
		if sibling := lastSurfaceInLayoutGroup(bay, opts.RestoreLayoutGroup); sibling != nil && sibling.Tmux != nil {
			tmuxWindowID = sibling.Tmux.WindowID
			tmuxSplitTargetID = sibling.Tmux.PaneID
			layoutGroup = sibling.Tmux.LayoutGroup
			if splitDir == "" {
				// Root-pane restore: insert at the root position of the
				// layout group via -fb. Infer axis from any sibling's
				// SplitDir; default "v" if the layout group has no
				// recorded splits yet. SplitFrom stays 0 — the restored
				// surface is the new root.
				splitBefore = true
				splitAxis = inferRestoreAxis(bay, opts.RestoreLayoutGroup)
			} else {
				// Split child: parent is whichever sibling we land against.
				splitFromSurface = sibling.ID
			}
		}
	} else if splitDir != "" && canSplit {
		parent := e.preferredSplitTarget(bay)
		if opts.carry != nil {
			parent = opts.carry.splitTarget(bay)
		} else if opts.move != nil {
			parent = opts.move.splitTarget(bay)
		}
		if parent != nil {
			tmuxWindowID = parent.Tmux.WindowID
			tmuxSplitTargetID = parent.Tmux.PaneID
			layoutGroup = parent.Tmux.LayoutGroup
			splitFromSurface = parent.ID
		}
	}

	var tmuxPaneID string
	rollbackSurface := func() {}

	if tmuxWindowID != "" && (splitDir != "" || splitBefore) {
		// Split an existing window. The surface gets a window of its own
		// when nothing shows the pane to split to be the bay's.
		newPaneID, splitErr := e.Panes.AddPaneOf(owner, tmuxWindowID, tmuxSplitTargetID, splitAxis, cwd, splitBefore, opts.background)
		switch {
		case errors.Is(splitErr, panes.ErrNotOwner):
			tmuxWindowID, splitFromSurface = "", 0
		case splitErr != nil:
			return fmt.Errorf("splitting window: %w", splitErr)
		default:
			tmuxPaneID = newPaneID
			rollbackSurface = func() {
				_ = e.Panes.ClosePane(newPaneID)
			}
		}
	}
	if tmuxPaneID == "" {
		// Create a new tmux window. Secondary windows get a ":surfacename"
		// tab name; the first window keeps the bay compact label.
		windowName := bayWindowLabel(bay)
		if len(bay.Surfaces) > 0 {
			windowName = ":" + name
		}
		newWindow := e.Panes.OpenTab
		if opts.background {
			newWindow = e.Panes.OpenTabInBackground
		}
		winID, err := newWindow(dockName, windowName, cwd)
		if err != nil {
			return fmt.Errorf("creating tmux window: %w", err)
		}
		e.cleanPlaceholders(dockName)
		if bay.Type == manifest.BayTypeHome && len(bay.Surfaces) == 0 {
			_ = e.Panes.MoveTab(dockName, winID, 0)
		} else {
			e.positionNewWindow(dockName, winID, bayID, opts.background, nil)
		}

		tmuxWindowID = winID
		layoutGroup = nextLayoutGroup(bay)

		rollbackSurface = func() {
			e.keepSessionWithout(dockName, winID)
			_ = e.Panes.CloseTab(winID)
		}
		tmuxPaneID, err = e.firstPane(winID)
		if err != nil {
			rollbackSurface()
			return err
		}
	}

	if surfaceType == manifest.SurfaceTypeAgent {
		if err := e.validateAgentName(agent); err != nil {
			rollbackSurface()
			return err
		}
		if opts.Prompt != "" {
			if err := e.checkPrompt(agent); err != nil {
				rollbackSurface()
				return err
			}
		}
	}

	// Resolve agent args.
	m2, _ := e.LoadManifest()
	agentArgs, launchArgs := e.resolvedAgentArgs(dockName, agent, m2)
	if opts.carry != nil {
		// As on any resume, the conversation keeps its own session state.
		agentArgs = append(slices.Clip(agentArgs), "--resume", opts.carry.on.Conversation)
		launchArgs = nil
	}
	if c := opts.Conversation; c != nil {
		agentArgs = append(running.ResumeArgs(c.Program, c.ID), agentArgs...)
		launchArgs = conversationArgs(c, cwd)
	}

	prompt := opts.Prompt
	if opts.carry == nil {
		prompt = e.WithHelpers(prompt, cmp.Or(opts.lead, agent))
	}

	// Launch the surface process.
	surface, err := e.launchSurfaceInTmux(tmuxPaneID, dockName, surfaceType, agent, opts.Account, cmd, cwd, agentArgs, launchArgs, prompt, opts.Resume)
	if err != nil {
		rollbackSurface()
		return err
	}
	surface.Name = uniqueSurfaceName(bay, name)
	surface.Lead = opts.lead
	surface.Conversation = opts.Conversation
	surface.Tmux.PaneID = tmuxPaneID
	surface.Tmux.WindowID = tmuxWindowID
	surface.Tmux.LayoutGroup = layoutGroup
	surface.Tmux.SplitFrom = splitFromSurface
	surface.Tmux.SplitDir = splitDir

	var refused error
	record := func(m *manifest.Manifest) error {
		dock := m.FindDock(dockName)
		if dock == nil {
			return fmt.Errorf("unknown dock %q", dockName)
		}
		bay := dock.FindBayByID(bayID)
		if bay == nil {
			if manifest.IsReservedBayID(bayID) {
				var err error
				bay, err = ensureHomeBay(dock)
				if err != nil {
					return err
				}
			} else {
				return fmt.Errorf("bay %q not found in dock %q", bayID, dockName)
			}
		} else if manifest.IsReservedBayID(bayID) {
			if err := validateResolvableHome(dock); err != nil {
				return err
			}
		}

		if opts.carry != nil {
			if err := opts.carry.handOver(bay, &surface); err != nil {
				return err
			}
		} else if opts.move != nil {
			if err := opts.move.handOver(bay, &surface); err != nil {
				return err
			}
		}
		surface.Name = uniqueSurfaceName(bay, name)
		id, err := bay.AddSurface(surface)
		if err != nil {
			return err
		}
		surface.ID = id
		if opts.carry != nil {
			opts.carry.record(bay, &surface)
		} else if opts.move != nil {
			opts.move.record(bay, &surface)
		}
		bay.LastActive = time.Now().Unix()
		// Adding a surface cancels any scheduled auto-close — the user
		// clearly wants this bay to live.
		bay.PendingCloseAt = 0
		return nil
	}
	err = e.withDock(dockName, func(m *manifest.Manifest) error {
		refused = record(m)
		return refused
	})
	switch {
	case err == nil:
	case refused == nil && e.recorded(dockName, bayID, &surface):
		// The save can fail after the pane's part is written.
		fmt.Fprintf(e.stderr(), "bay: warning: the pane %s is recorded, but saving bay's record did not finish: %v\n", surface.Name, err)
	default:
		// Nothing records the pane, so it does not stay.
		rollbackSurface()
		if refused == nil {
			return fmt.Errorf("%w: %w", errNotSaved, err)
		}
		return err
	}

	// If this is a secondary window and the name was uniquified (e.g.,
	// "shell" → "shell-2"), update the tmux window name to match.
	e.stampPane(bayID, &surface)
	if layoutGroup > 1 && surface.Name != name {
		made := panes.Owner{Group: dockName, Panes: surfacePanes(bayID, []manifest.Surface{surface})}
		_, _ = e.Panes.RenameTabOf(made, tmuxWindowID, ":"+surface.Name)
	}
	return nil
}

// DockSurfaceClose removes a dock-level surface and kills its tmux pane/window.
func (e *Engine) DockSurfaceClose(dockName, surfaceName string) error {
	var windowIDToKill string
	var owner panes.Owner
	what := fmt.Sprintf("the surface %q of dock %s", surfaceName, dockName)

	killed, err := e.killDockSurfaceFirst(dockName, surfaceName, what)
	if err != nil {
		return err
	}
	err = e.withDock(dockName, func(m *manifest.Manifest) error {
		dock := m.FindDock(dockName)
		if dock == nil {
			return fmt.Errorf("unknown dock %q", dockName)
		}
		s := dock.FindDockSurface(surfaceName)
		if s == nil {
			if killed {
				return nil
			}
			return fmt.Errorf("dock surface %q not found in dock %q", surfaceName, dockName)
		}
		owner = dockSurfaceOwner(dock, s)
		if !killed && s.Tmux != nil && s.Tmux.WindowID != "" {
			windowIDToKill = s.Tmux.WindowID
			if state := e.standing(owner, owner.Panes); state.refused() {
				return refusal(what, dock, state)
			}
		}
		return dock.RemoveDockSurface(surfaceName)
	})
	if err != nil {
		return err
	}

	if windowIDToKill != "" {
		e.warnLeftOpen(what, dockName, e.killWindowsOf(owner, []string{windowIDToKill}, nil))
	}
	return nil
}

// killDockSurfaceFirst kills the window of a dock-level surface before the
// record changes, so that nothing changes when tmux finds it not to be the
// surface's. It does not kill a window that this process runs in, because
// the kill ends this process; the close then kills it after the record
// changes. killed reports whether the window was killed.
func (e *Engine) killDockSurfaceFirst(dockName, surfaceName, what string) (killed bool, err error) {
	m, err := e.LoadManifest()
	if err != nil {
		return false, err
	}
	dock := m.FindDock(dockName)
	if dock == nil {
		return false, nil
	}
	s := dock.FindDockSurface(surfaceName)
	if s == nil || s.Tmux == nil || s.Tmux.WindowID == "" {
		return false, nil
	}
	owner := dockSurfaceOwner(dock, s)
	switch state := e.standing(owner, owner.Panes); state {
	case idsOfAnotherSession, idsUnanswered:
		return false, refusal(what, dock, state)
	case idsOfNoSession:
		return false, nil
	}
	if e.runsIn([]string{s.Tmux.WindowID}, "") {
		return false, nil
	}
	if why := e.killWindowsOf(owner, []string{s.Tmux.WindowID}, nil); why != leftNone {
		return false, stopped(what, dock, why, nil)
	}
	return true, nil
}

// surfaceKill returns what a close of the bay's surface kills: the window,
// or the pane of it when the window has other panes and stays.
func (e *Engine) surfaceKill(bay *manifest.Bay, s *manifest.Surface) (windowID, paneID string, err error) {
	if countSurfacesInLayoutGroup(bay, s.Tmux.LayoutGroup) <= 1 {
		return s.Tmux.WindowID, "", nil
	}
	if s.Tmux.PaneID == "" {
		return "", "", nil
	}
	if exists, _ := e.Panes.PaneExists(s.Tmux.PaneID); !exists {
		return "", "", nil
	}
	panes, err := e.Panes.ListPanes(s.Tmux.WindowID)
	if err != nil {
		return "", "", fmt.Errorf("checking panes: %w", err)
	}
	if len(panes) > 1 {
		return s.Tmux.WindowID, s.Tmux.PaneID, nil
	}
	return s.Tmux.WindowID, "", nil
}

// killSurfaceFirst kills the pane or window of a surface before its close
// changes the record, and reports whether it did, so that a close changes
// nothing when tmux finds the pane not to be the surface's. It leaves to the
// close a home surface, whose close may end the dock's session, and a pane or
// window that this process runs in, because the kill ends this process.
func (e *Engine) killSurfaceFirst(dockName, bayID, surfaceName, what string) (killed bool, err error) {
	m, err := e.LoadManifest()
	if err != nil {
		return false, nil
	}
	dock := m.FindDock(dockName)
	if dock == nil {
		return false, nil
	}
	bay := dock.FindBayByID(bayID)
	if bay == nil || manifest.IsHomeBay(bay) {
		return false, nil
	}
	s := bay.FindSurface(surfaceName)
	if s == nil || s.Tmux == nil || s.Tmux.WindowID == "" {
		return false, nil
	}
	owner := bayOwner(dock, bay)
	switch state := e.standing(owner, surfacePanes(bayID, []manifest.Surface{*s})); state {
	case idsOfNoSession:
		return false, nil
	case idsOfAnotherSession, idsUnanswered:
		return false, refusal(what, dock, state)
	}
	windowID, paneID, err := e.surfaceKill(bay, s)
	if err != nil {
		return false, err
	}
	if windowID == "" {
		return false, nil
	}
	if paneID != "" {
		if e.runsIn(nil, paneID) {
			return false, nil
		}
		if _, err := e.Panes.ClosePaneOf(owner, windowID, paneID); leftBy(err) != leftNone {
			return false, stopped(what, dock, leftBy(err), nil)
		}
		return true, nil
	}
	if e.runsIn([]string{windowID}, "") {
		return false, nil
	}
	if why := e.killWindowsOf(owner, []string{windowID}, e.ensureHomeIfLastWindow); why != leftNone {
		return false, stopped(what, dock, why, nil)
	}
	return true, nil
}

// SurfaceClose removes a surface from a bay.
//
// The manifest update happens BEFORE the destructive tmux kill so that
// when bay is invoked from inside the pane being closed, the user-visible
// state is already correct by the time tmux SIGHUPs bay. See also
// SurfaceRestart and the closeBayState helper for the same pattern.
//
// Records an undo-close entry on the dock's queue so `bay sf restore`
// (Option+Z) can recreate the surface. Skipped for non-tmux-backed surfaces.
func (e *Engine) SurfaceClose(dockName, bayID, surfaceName string, force bool) error {
	// paneIDToKill, when set, is a pane of windowIDToKill, and the window
	// stays.
	var windowIDToKill, paneIDToKill string
	var owner panes.Owner
	what := fmt.Sprintf("the surface %q of %s:%s", surfaceName, dockName, bayID)
	why := leftNone
	bayEmpty := false
	homeSurface := false
	dismissDock := false

	killed, err := e.killSurfaceFirst(dockName, bayID, surfaceName, what)
	if err != nil {
		return err
	}

	err = e.withDock(dockName, func(m *manifest.Manifest) error {
		dock := m.FindDock(dockName)
		if dock == nil {
			return fmt.Errorf("unknown dock %q", dockName)
		}
		bay := dock.FindBayByID(bayID)
		if bay == nil {
			return fmt.Errorf("bay %q not found in dock %q", bayID, dockName)
		}
		homeSurface = manifest.IsHomeBay(bay)
		if homeSurface {
			if err := validateHomeBayLifecycleShape(dock, bay); err != nil {
				return err
			}
		}
		s := bay.FindSurface(surfaceName)
		if s == nil && killed {
			// Another command removed it after its pane was killed.
			return nil
		}
		if s == nil {
			return fmt.Errorf("surface %q not found in bay %q", surfaceName, bayID)
		}

		// Capture what we'll kill before the surface is removed from
		// the in-memory manifest (RemoveSurface invalidates s). Nothing
		// is changed when the recorded pane cannot be shown to be the
		// surface's.
		owner = bayOwner(dock, bay)
		if s.Tmux != nil && s.Tmux.WindowID != "" && !killed {
			switch state := e.standing(owner, surfacePanes(bayID, []manifest.Surface{*s})); state {
			case idsOfAnotherSession, idsUnanswered:
				return refusal(what, dock, state)
			case idsHold:
				var err error
				if windowIDToKill, paneIDToKill, err = e.surfaceKill(bay, s); err != nil {
					return err
				}
			}
		}
		if homeSurface {
			wouldDismiss, err := e.homeSurfaceCloseWouldDismissDock(dock, bay, s)
			if err != nil {
				return err
			}
			if wouldDismiss && !force {
				return lastHomeCloseError(dockName)
			}
			dismissDock = wouldDismiss
		}

		// Queue an undo entry (tmux-backed surfaces only).
		if entry, ok := closedEntryForSurface(bayID, s, time.Now().Unix()); ok {
			dock.PushClosedEntry(entry)
		}

		if err := bay.RemoveSurface(s.Name); err != nil {
			return err
		}
		bay.LastActive = time.Now().Unix()
		bayEmpty = len(bay.Surfaces) == 0
		if dismissDock {
			if err := dock.RemoveBay(bayID); err != nil {
				return err
			}
			dock.SessionID = ""
			bayEmpty = true
		} else if homeSurface && bayEmpty {
			removeHomeBayIfEmpty(dock)
		}
		return nil
	})
	if err != nil {
		return err
	}

	// Manifest is saved. A pane that this process runs in is killed now,
	// after the record: the kill may end this process.
	if dismissDock {
		e.warnLeftOpen(what, dockName, e.killSessionOf(owner))
		return nil
	}
	if paneIDToKill != "" {
		_, err := e.Panes.ClosePaneOf(owner, windowIDToKill, paneIDToKill)
		why = leftBy(err)
	} else if windowIDToKill != "" {
		keep := e.ensureHomeIfLastWindow
		if homeSurface {
			keep = nil
		}
		why = e.killWindowsOf(owner, []string{windowIDToKill}, keep)
	}
	e.warnLeftOpen(what, dockName, why)

	// Bay became empty. With force, close immediately; without,
	// schedule the grace-windowed auto-close (see orphan-hygiene.md).
	if bayEmpty {
		if homeSurface {
			return nil
		}
		if force {
			if err := e.BayClose(dockName, bayID, force); err != nil {
				return fmt.Errorf("surface closed, but bay %q not removed: %w", bayID, err)
			}
			return nil
		}
		_ = e.withDock(dockName, func(m *manifest.Manifest) error {
			dock := m.FindDock(dockName)
			if dock == nil {
				return nil
			}
			bay := dock.FindBayByID(bayID)
			if bay == nil {
				return nil
			}
			if bay.PendingCloseAt == 0 {
				bay.PendingCloseAt = time.Now().Unix() + orphanGraceSeconds
			}
			return nil
		})
	}
	return nil
}

// ErrNothingToRestore indicates the undo-close queue is empty for the dock.
// Callers (CLI/keybinding) treat this as informational, not a failure.
var ErrNothingToRestore = errors.New("nothing to restore")

// ListClosedEntries returns the dock's undo-close queue in most-recent-first
// order after pruning expired entries. The prune is persisted.
func (e *Engine) ListClosedEntries(dockName string) ([]manifest.ClosedEntry, error) {
	var out []manifest.ClosedEntry
	err := e.withDockMaybe(dockName, func(m *manifest.Manifest) (bool, error) {
		dock := m.FindDock(dockName)
		if dock == nil {
			return false, fmt.Errorf("unknown dock %q", dockName)
		}
		changed := dock.PruneClosedEntries(time.Now().Unix())
		for i := len(dock.ClosedEntries) - 1; i >= 0; i-- {
			out = append(out, dock.ClosedEntries[i])
		}
		return changed, nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// MoveClosedEntriesBelowKnown moves entries discovered by a restore-triggered
// sync below the queue entries that were already known before that sync. This
// keeps known bay-initiated closes in LIFO order while still allowing the sync
// to strip dead panes before restore. Entries added concurrently by other
// commands are left where they are.
func (e *Engine) MoveClosedEntriesBelowKnown(dockName string, discovered []manifest.ClosedEntry, knownNewestFirst []manifest.ClosedEntry) error {
	if len(discovered) == 0 {
		return nil
	}
	return e.withDockMaybe(dockName, func(m *manifest.Manifest) (bool, error) {
		dock := m.FindDock(dockName)
		if dock == nil {
			return false, fmt.Errorf("unknown dock %q", dockName)
		}
		remove := make([]bool, len(dock.ClosedEntries))
		for _, target := range discovered {
			for i := len(dock.ClosedEntries) - 1; i >= 0; i-- {
				if remove[i] || !sameClosedEntry(dock.ClosedEntries[i], target) {
					continue
				}
				remove[i] = true
				break
			}
		}

		var remaining, moved []manifest.ClosedEntry
		for i, entry := range dock.ClosedEntries {
			if remove[i] {
				moved = append(moved, entry)
				continue
			}
			remaining = append(remaining, entry)
		}
		if len(moved) == 0 {
			return false, nil
		}

		changed := false
		if len(knownNewestFirst) > 0 {
			insertAt := -1
			for i, entry := range remaining {
				for _, known := range knownNewestFirst {
					if sameClosedEntry(entry, known) {
						insertAt = i
						break
					}
				}
				if insertAt >= 0 {
					break
				}
			}
			if insertAt >= 0 {
				next := make([]manifest.ClosedEntry, 0, len(dock.ClosedEntries))
				next = append(next, remaining[:insertAt]...)
				next = append(next, moved...)
				next = append(next, remaining[insertAt:]...)
				dock.ClosedEntries = next
				changed = true
			}
		}

		// If the restore-triggered sync appended entries uncapped, enforce
		// the queue limit only after discovered entries have been moved
		// below known entries. This prevents old discovered exits from
		// evicting known user closes when the queue was already full.
		if len(dock.ClosedEntries) > manifest.ClosedQueueMax {
			dock.ClosedEntries = dock.ClosedEntries[len(dock.ClosedEntries)-manifest.ClosedQueueMax:]
			changed = true
		}
		return changed, nil
	})
}

func sameClosedEntry(a, b manifest.ClosedEntry) bool {
	if a.ClosedAt != b.ClosedAt || a.Kind != b.Kind {
		return false
	}
	if a.Surface == nil || b.Surface == nil {
		return a.Surface == nil && b.Surface == nil && a.Bay == b.Bay && a.Saved == b.Saved
	}
	return *a.Surface == *b.Surface
}

// SurfaceRestore pops the most recent undo-close entry from the dock's
// queue and opens the closed surface or bay again. Returns the restored entry
// on success so the caller can render user-visible feedback. Returns
// ErrNothingToRestore (with nil entry) if the queue is empty after pruning.
//
// An entry that can never be restored leaves the queue, and the next one is
// tried. Those are a surface whose bay no longer exists (typical when the
// grace window elapsed and the bay was closed), which is passed over
// silently, and a bay that BayRestore refuses for good. Why such a bay was
// refused is the error when nothing else is restored, and is printed when
// something is.
//
// On any other restore failure, the entry stays queued so the user can
// retry after fixing the underlying issue.
func (e *Engine) SurfaceRestore(dockName string) (*manifest.ClosedEntry, error) {
	var refused error
	var last *manifest.ClosedEntry
	for {
		entry, err := e.nextClosedEntry(dockName)
		if errors.Is(err, ErrNothingToRestore) && refused != nil {
			return nil, refused
		}
		if err != nil {
			return nil, err
		}
		if last != nil && sameClosedEntry(*last, *entry) {
			return nil, fmt.Errorf("%w; and its entry could not be removed from the queue", refused)
		}
		err = e.restoreEntry(dockName, entry)
		if errors.As(err, new(neverRestores)) {
			refused, last = errors.Join(refused, err), entry
			continue
		}
		var opened openedBay
		if err != nil && !errors.As(err, &opened) {
			return nil, err
		}
		if refused != nil {
			fmt.Fprintf(os.Stderr, "bay: passed over: %v\n", refused)
		}
		// The bay is open, also when something in it is missing.
		return entry, opened.missing
	}
}

// openedBay is the error of a bay that is open again with something missing.
type openedBay struct{ missing error }

func (o openedBay) Error() string { return o.missing.Error() }

// restoreEntry opens again what entry names.
func (e *Engine) restoreEntry(dockName string, entry *manifest.ClosedEntry) error {
	switch entry.Kind {
	case manifest.ClosedKindSurface:
		return e.restoreSurfaceEntry(dockName, entry)
	case manifest.ClosedKindBay:
		bay, err := e.bayRestore(dockName, entry.Bay, entry)
		if bay != nil && err != nil {
			return openedBay{err}
		}
		return err
	default:
		// Unknown kind — drop it so we don't get stuck.
		_ = e.dropClosedEntry(dockName, entry.ClosedAt)
		return fmt.Errorf("unknown closed-entry kind %q", entry.Kind)
	}
}

// nextClosedEntry is the newest entry of the dock's undo-close queue, which
// keeps it, or ErrNothingToRestore. Newer surfaces whose bay is gone leave
// the queue in the same pass over the manifest.
func (e *Engine) nextClosedEntry(dockName string) (*manifest.ClosedEntry, error) {
	var entry *manifest.ClosedEntry
	err := e.withDockMaybe(dockName, func(m *manifest.Manifest) (bool, error) {
		dock := m.FindDock(dockName)
		if dock == nil {
			return false, fmt.Errorf("unknown dock %q", dockName)
		}
		before := len(dock.ClosedEntries)
		for {
			entry = dock.PeekClosedEntry(time.Now().Unix())
			if entry == nil || entry.Kind != manifest.ClosedKindSurface || entry.Surface == nil || dock.FindBayByID(entry.Surface.Bay) != nil {
				break
			}
			dock.ClosedEntries = dock.ClosedEntries[:len(dock.ClosedEntries)-1]
		}
		return len(dock.ClosedEntries) != before, nil
	})
	if err == nil && entry == nil {
		err = ErrNothingToRestore
	}
	return entry, err
}

// dropClosedEntry removes the entry with the given ClosedAt timestamp from
// the dock's undo-close queue. Used to discard stale/unrestorable entries
// so the queue doesn't get stuck.
func (e *Engine) dropClosedEntry(dockName string, closedAt int64) error {
	return e.withDockMaybe(dockName, func(m *manifest.Manifest) (bool, error) {
		dock := m.FindDock(dockName)
		if dock == nil {
			return false, nil
		}
		return dock.RemoveClosedEntryAt(closedAt), nil
	})
}

// restoreSurfaceEntry handles Kind == ClosedKindSurface. It recreates the
// surface via SurfaceAdd (which also clears any pending bay
// auto-close from orphan-hygiene) and drops the entry on success.
// The parent-bay check has already happened in SurfaceRestore.
func (e *Engine) restoreSurfaceEntry(dockName string, entry *manifest.ClosedEntry) error {
	cs := entry.Surface
	if cs == nil {
		_ = e.dropClosedEntry(dockName, entry.ClosedAt)
		return fmt.Errorf("closed-surface entry has no payload")
	}

	// Place the restored surface back in its original tmux window when a
	// sibling in the recorded layout group still exists (via
	// RestoreLayoutGroup). For a root pane, SurfaceAdd uses
	// split-window -fb so it lands at the top/left of the layout group.
	// If the entire layout group is gone, SurfaceAdd creates a new window.
	if addErr := e.SurfaceAdd(SurfaceAddOptions{
		DockName:           dockName,
		BayName:            cs.Bay,
		Type:               cs.Type,
		Name:               cs.Name,
		Agent:              cs.Agent,
		Account:            cs.Account,
		lead:               cs.Lead,
		Command:            cs.Command,
		SplitDir:           cs.SplitDir,
		RestoreLayoutGroup: cs.LayoutGroup,
		Resume:             true,
	}); addErr != nil {
		// Leave the entry queued so the user can retry after fixing the
		// underlying issue (per design "Restore is atomic from the user's
		// perspective... leave the entry in the queue").
		return fmt.Errorf("restoring surface %q: %w", cs.Name, addErr)
	}

	return e.dropClosedEntry(dockName, entry.ClosedAt)
}

// SurfaceRename renames a surface within a bay.
func (e *Engine) SurfaceRename(dockName, bayID, oldName, newName string) error {
	if err := ValidateName(newName); err != nil {
		return err
	}

	return e.withDock(dockName, func(m *manifest.Manifest) error {
		dock := m.FindDock(dockName)
		if dock == nil {
			return fmt.Errorf("unknown dock %q", dockName)
		}
		bay := dock.FindBayByID(bayID)
		if bay == nil {
			return fmt.Errorf("bay %q not found in dock %q", bayID, dockName)
		}
		s := bay.FindSurface(oldName)
		if s == nil {
			return fmt.Errorf("surface %q not found in bay %q", oldName, bayID)
		}
		if existing := bay.FindSurface(newName); existing != nil {
			return fmt.Errorf("surface name %q already in use in bay %q", newName, bayID)
		}
		s.Name = newName
		bay.LastActive = time.Now().Unix()

		// Update tmux window names if this surface could be a tab owner
		// (i.e. it lives in a secondary layout group).
		if s.Tmux != nil && s.Tmux.LayoutGroup > 1 {
			e.updateWindowNames(bayOwner(dock, bay), bay, "")
		}
		return nil
	})
}

// nextLayoutGroup returns the next layout group number for a bay.
func nextLayoutGroup(bay *manifest.Bay) int {
	max := 0
	for _, s := range bay.Surfaces {
		if s.Tmux != nil && s.Tmux.LayoutGroup > max {
			max = s.Tmux.LayoutGroup
		}
	}
	return max + 1
}

// countSurfacesInLayoutGroup counts surfaces sharing a layout group.
func countSurfacesInLayoutGroup(bay *manifest.Bay, group int) int {
	count := 0
	for _, s := range bay.Surfaces {
		if s.Tmux != nil && s.Tmux.LayoutGroup == group {
			count++
		}
	}
	return count
}
