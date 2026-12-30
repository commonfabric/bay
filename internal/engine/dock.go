package engine

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/commonfabric/bay/internal/config"
	"github.com/commonfabric/bay/internal/headless"
	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/running"
)

// DockInfo holds summary information about a dock.
type DockInfo struct {
	Name        string        `json:"name"`
	Agent       string        `json:"agent,omitempty"`
	Path        string        `json:"path,omitempty"`
	WorktreeDir string        `json:"worktree_dir,omitempty"`
	Surfaces    []SurfaceInfo `json:"surfaces,omitempty"` // dock-level surfaces
	Bays        []BayInfo     `json:"bays"`
}

// SurfaceInfo holds runtime information about a tracked surface.
type SurfaceInfo struct {
	ID      int    `json:"id"`
	Name    string `json:"name"`
	Type    string `json:"type"`
	Backend string `json:"backend"`
	Agent   string `json:"agent,omitempty"`
	Account string `json:"account,omitempty"` // the login the agent was started under; empty for the default
	Command string `json:"command,omitempty"`
	Status  string `json:"status"`

	// Running is the agent that runs in the surface's pane, as the newest
	// list of what runs in each pane names it, while its process runs.
	Running *running.Agent `json:"running,omitempty"`
	State   string         `json:"state,omitempty"` // the lifecycle state the agent in the surface set

	// LeftOpen says why the pane is open although its conversation was
	// carried on, or its work moved, in another pane.
	LeftOpen string `json:"left_open,omitempty"`
	// Moved says that the pane's work was moved to another pane of the bay
	// (SurfaceMove), and the pane is still open.
	Moved bool `json:"moved,omitempty"`
}

// BayInfo holds summary information about a bay.
type BayInfo struct {
	ID           string        `json:"id"`
	Name         string        `json:"name"`
	Description  string        `json:"description,omitempty"`
	Item         string        `json:"item,omitempty"`
	Role         string        `json:"role,omitempty"`
	State        string        `json:"state,omitempty"`
	Type         string        `json:"type"`
	Path         string        `json:"path,omitempty"`
	Branch       string        `json:"branch,omitempty"`
	PR           string        `json:"pr,omitempty"`
	Dirty        bool          `json:"dirty"`
	Pending      bool          `json:"pending"`
	Setup        string        `json:"setup,omitempty"`
	Waiting      bool          `json:"waiting,omitempty"`
	Missing      bool          `json:"missing,omitempty"`
	Stale        bool          `json:"stale,omitempty"`
	DefaultAgent string        `json:"default_agent,omitempty"`
	SyncStatus   string        `json:"sync_status"`
	SurfaceCount int           `json:"surface_count"`
	Surfaces     []SurfaceInfo `json:"surfaces,omitempty"`

	// Left are the conversations that went on under another login. Only BayInfoByName gives them.
	Left []manifest.LeftConversation `json:"left,omitempty"`
}

// Label returns the canonical display label for the bay — the same string
// shown in the picker, tmux tabs, and status-line `full` field
// (e.g. "home", "b1", or "b1.auth-fix"). Use this for any user-facing
// reference to a bay so unnamed bays don't render as a blank.
//
// The label is derived from the path-backed dir tag and the optional
// Name; it never depends on the (possibly empty) Name alone. Type is
// forwarded so the home pseudo-bay short-circuits to "home".
func (b BayInfo) Label() string {
	return BayCompactLabel(&manifest.Bay{
		ID:   b.ID,
		Type: manifest.BayType(b.Type),
		Name: b.Name,
		Path: b.Path,
	})
}

// DockNew creates a new dock configuration and tmux session.
func (e *Engine) DockNew(name, path, worktreeDir, agent, terminal string) error {
	if err := ValidateDockName(name); err != nil {
		return err
	}
	if path == "" {
		cwd, err := os.Getwd()
		if err != nil {
			return fmt.Errorf("cannot determine current directory")
		}
		path = cwd
	}
	path = config.NormalizePath(path)
	if worktreeDir != "" {
		worktreeDir = config.NormalizePath(worktreeDir)
	}

	if agent != "" {
		if _, ok := e.Config.ResolveAgent(agent); !ok {
			return fmt.Errorf("unknown agent %q", agent)
		}
	}

	m, err := e.LoadManifest()
	if err != nil {
		return err
	}
	if m.FindDock(name) != nil {
		return fmt.Errorf("dock %q already exists", name)
	}
	if err := validateDockCheckoutPath(m, path); err != nil {
		return err
	}

	exists, err := e.Panes.HasGroup(name)
	if err != nil {
		return fmt.Errorf("checking tmux session: %w", err)
	}
	if exists {
		return fmt.Errorf("tmux session %q already exists and is not a bay dock", name)
	}

	sessionID, err := e.ensureSession(name, "")
	if err != nil {
		return err
	}

	// Roll back tmux/terminal/config side effects if the manifest update
	// fails — otherwise a losing race against a concurrent dock create on
	// the same path leaves a stray session, terminal process, or config entry.
	var host *manifest.GUIAttrs
	var previousDockCfg config.DockConfig
	hadDockCfg := false
	success := false
	defer func() {
		if success {
			return
		}
		_ = e.Panes.CloseGroup(name)
		if host != nil && host.PID != 0 {
			if proc, err := os.FindProcess(host.PID); err == nil {
				_ = proc.Kill()
			}
		}
		if terminal != "" {
			if hadDockCfg {
				e.Config.Docks[name] = previousDockCfg
			} else {
				delete(e.Config.Docks, name)
			}
			if e.configPath != "" {
				_ = config.Save(e.configPath, e.Config)
			}
		}
	}()

	// Save terminal override to config if set.
	if terminal != "" {
		previousDockCfg, hadDockCfg = e.Config.Docks[name]
		e.Config.Docks[name] = config.DockConfig{Terminal: terminal}
		if e.configPath != "" {
			if err := config.Save(e.configPath, e.Config); err != nil {
				return fmt.Errorf("saving config: %w", err)
			}
		}
	}

	// Record host terminal if configured.
	if terminal != "" {
		host = &manifest.GUIAttrs{AppCommand: terminal}
		// Attempt to launch the terminal. Best-effort — don't fail dock creation.
		if pid, err := launchTerminal(terminal, e.Panes.AttachArgs(name)); err == nil {
			host.PID = pid
		}
	}

	if err := e.withManifest(func(m *manifest.Manifest) error {
		if err := validateDockCheckoutPath(m, path); err != nil {
			return err
		}
		return m.AddDock(manifest.Dock{
			Name:        name,
			Path:        path,
			WorktreeDir: worktreeDir,
			Agent:       agent,
			Host:        host,
			SessionID:   sessionID,
		})
	}); err != nil {
		return err
	}
	success = true
	return nil
}

func validateDockCheckoutPath(m *manifest.Manifest, path string) error {
	expanded := config.ExpandPath(path)
	info, err := os.Stat(expanded)
	if err != nil {
		return fmt.Errorf("checkout path %q: %w", expanded, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("checkout path %q is not a directory", expanded)
	}
	gitPath := filepath.Join(expanded, ".git")
	gitInfo, err := os.Stat(gitPath)
	if err != nil {
		return fmt.Errorf("checkout path %q is not a main git checkout (missing .git directory)", expanded)
	}
	if !gitInfo.IsDir() {
		return fmt.Errorf("checkout path %q is a git worktree; create docks from the main checkout", expanded)
	}

	canonical := config.CanonicalPath(expanded)
	for i := range m.Docks {
		dock := &m.Docks[i]
		if dock.Path != "" && config.CanonicalPath(dock.Path) == canonical {
			return fmt.Errorf("checkout path %q is already owned by dock %q", expanded, dock.Name)
		}
		for j := range dock.Bays {
			bay := &dock.Bays[j]
			if bay.Path != "" && config.CanonicalPath(bay.Path) == canonical {
				return fmt.Errorf("checkout path %q is already registered as bay %s:%s", expanded, dock.Name, bay.ID)
			}
		}
	}
	return nil
}

// launchTerminal launches a terminal app that runs attach, the command that
// shows a group of tabs. Returns the PID of the launched process.
var launchTerminal = func(terminal string, attach []string) (int, error) {
	cmd := exec.Command(terminal, append([]string{"-e"}, attach...)...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	return cmd.Process.Pid, nil
}

// DockRename renames a dock in manifest, config overrides, and tmux.
func (e *Engine) DockRename(oldName, newName string) error {
	if err := ValidateDockName(newName); err != nil {
		return err
	}

	// Rename tmux session.
	exists, _ := e.Panes.HasGroup(oldName)
	if exists {
		if err := e.Panes.RenameGroup(oldName, newName); err != nil {
			return fmt.Errorf("renaming tmux session: %w", err)
		}
	}

	// Rename config overrides if any.
	if dockCfg, ok := e.Config.Docks[oldName]; ok {
		e.Config.Docks[newName] = dockCfg
		delete(e.Config.Docks, oldName)
		if e.configPath != "" {
			if err := config.Save(e.configPath, e.Config); err != nil {
				return fmt.Errorf("saving config: %w", err)
			}
		}
	}

	// Rename in manifest.
	return e.withManifest(func(m *manifest.Manifest) error {
		dock := m.FindDock(oldName)
		if dock == nil {
			return fmt.Errorf("dock %q not found", oldName)
		}
		if m.FindDock(newName) != nil {
			return fmt.Errorf("dock %q already exists", newName)
		}
		dock.Name = newName
		return nil
	})
}

// DockClose closes all bays in a dock and kills the tmux session.
func (e *Engine) DockClose(name string, force bool) error {
	if err := e.DockCloseState(name, force); err != nil {
		return err
	}
	e.DockCloseFinish(name)
	return nil
}

// DockCloseState closes all bays in a dock and removes the dock from
// the manifest, without killing any tmux window. DockCloseFinish does
// the kills. A caller running inside one of the dock's windows runs
// DockCloseFinish in a process that killing the window does not stop.
func (e *Engine) DockCloseState(name string, force bool) error {
	if err := e.mayClose(); err != nil {
		return err
	}
	m, _ := e.LoadManifest()
	var dock *manifest.Dock
	if m != nil {
		dock = m.FindDock(name)
	}
	if dock == nil {
		return fmt.Errorf("unknown dock %q", name)
	}

	// Collect bay IDs first to avoid modifying the slice during
	// iteration. Names may be empty; IDs are the stable handle.
	var bayIDs []string
	for _, bay := range dock.Bays {
		if manifest.IsHomeBay(&bay) {
			continue
		}
		bayIDs = append(bayIDs, bay.ID)
	}

	// Every bay is checked before any is closed, so that a refusal leaves
	// the dock as it was. A review running in a bay refuses even a forced
	// close.
	for _, bayID := range bayIDs {
		if err := e.checkWorktreeClose(dock.FindBayByID(bayID), dock); err != nil {
			return fmt.Errorf("bay %q: %w", bayID, err)
		}
	}
	if !force {
		for _, bayID := range bayIDs {
			bay := dock.FindBayByID(bayID)
			if err := e.closeRefusal(dock, bay); err != nil {
				return fmt.Errorf("bay %q: %w", bayID, err)
			}
			if bay.Type != manifest.BayTypeWorktree {
				continue
			}
			if block := e.CloseReason(dock, bay); block != nil {
				return fmt.Errorf("bay %q: %w", bayID, &LossRefusal{block})
			}
		}
	}

	// Manifest pass: archive + remove each bay. On the success
	// path we discard the returned window IDs because DockCloseFinish
	// kills every window in the session. On a
	// failure mid-loop we use them to kill just the windows
	// for bays that *were* removed from the manifest, so we don't
	// leave orphaned tmux windows with no manifest reference.
	var removed []closeBayResult
	var closed []string
	flush := e.batchClosed()
	for _, bayID := range bayIDs {
		result, err := e.closeBayState(name, bayID, force)
		var refused *NotOwnerError
		if force && errors.As(err, &refused) {
			// The session is killed by name below. The bay's worktree
			// and branch are kept.
			e.keepRefused(dock, bayID)
			continue
		}
		if err != nil {
			if !force || errors.Is(err, headless.ErrCloseBlocked) {
				flush()
				// Sync tmux state with the manifest mutations we already
				// did before bailing out — otherwise the bays we
				// closed earlier in the loop would have orphan windows.
				for _, r := range removed {
					e.killWindowsOf(r.owner, r.windowIDs, e.ensurePlaceholderIfLastWindow)
				}
				if len(closed) > 0 {
					return fmt.Errorf("closed %s, then stopped at bay %q: %w", strings.Join(closed, ", "), bayID, err)
				}
				return fmt.Errorf("bay %q: %w", bayID, err)
			}
		}
		removed = append(removed, result)
		closed = append(closed, bayID)
	}
	flush()

	// Remove dock from manifest.
	if err := e.withManifest(func(m *manifest.Manifest) error {
		return m.RemoveDock(name)
	}); err != nil {
		return fmt.Errorf("removing dock from manifest: %w", err)
	}

	// Remove config overrides.
	delete(e.Config.Docks, name)
	if e.configPath != "" {
		if err := config.Save(e.configPath, e.Config); err != nil {
			return fmt.Errorf("saving config: %w", err)
		}
	}

	_ = os.RemoveAll(filepath.Join(filepath.Dir(e.manifestPath), "logs", name))

	return nil
}

// keepRefused archives a bay that a forced dock close could not close, and
// says where its worktree and branch are kept. The dock's removal from the
// record removes the bay.
func (e *Engine) keepRefused(dock *manifest.Dock, bayID string) {
	found := dock.FindBayByID(bayID)
	if found == nil {
		return
	}
	bay := *found
	kept := "is archived"
	if bay.Type == manifest.BayTypeWorktree && bay.Path != "" {
		bay.Kept = true
		bay.KeptHolds = e.Losses(dock.Name, bayID, forceProbe)
		kept = "is archived, and its worktree " + bay.Path + " is kept"
		if bay.Worktree != nil && bay.Worktree.Branch != "" {
			kept += " with the branch " + bay.Worktree.Branch
		}
		if bay.KeptHolds != "" {
			kept += ". It holds " + bay.KeptHolds
		}
	}
	e.archive(dock.Name, &bay, e.freshRunning())
	var w io.Writer = os.Stderr
	if e.Stderr != nil {
		w = e.Stderr
	}
	fmt.Fprintf(w, "bay: %s:%s %s. bay could not tell which tmux panes are its own, so it did not close it as it closes a bay.\n", dock.Name, bayID, kept)
}

// DockCloseFinish kills the dock's tmux session and its windows. Errors
// are ignored: the session may already be gone.
func (e *Engine) DockCloseFinish(name string) {
	_ = e.Panes.CloseGroup(name)
}

// List returns all docks and bays with runtime status.
func (e *Engine) List() ([]DockInfo, error) {
	e.SyncAll()

	m, err := e.LoadManifest()
	if err != nil {
		return nil, err
	}

	var docks []DockInfo
	for i := range m.Docks {
		dock := &m.Docks[i]
		agent := e.resolvedDockAgent(dock.Name, m)
		info := DockInfo{
			Name:        dock.Name,
			Agent:       agent,
			Path:        dock.Path,
			WorktreeDir: dock.EffectiveWorktreeDir(),
		}
		waitingWindows, _ := e.Panes.WaitingTabs(dock.Name)

		for _, s := range dock.Surfaces {
			sInfo := SurfaceInfo{
				ID:      s.ID,
				Name:    s.Name,
				Type:    string(s.Type),
				Backend: string(s.Backend),
				Status:  manifest.SyncStatusOK,
			}
			if s.Command != nil {
				sInfo.Command = *s.Command
			}
			info.Surfaces = append(info.Surfaces, sInfo)
		}
		for j := range dock.Bays {
			bay := &dock.Bays[j]
			if err := validatePersistedHomeBayShape(dock, bay); err != nil {
				return nil, err
			}
			info.Bays = append(info.Bays, e.buildBayInfo(bay, agent, waitingWindows))
		}
		docks = append(docks, info)
	}
	if list := e.runningNow(); list != nil {
		for i := range docks {
			for j := range docks[i].Bays {
				addRunning(list, docks[i].Name, &docks[i].Bays[j])
			}
		}
	}
	return docks, nil
}

// buildBayInfo constructs a BayInfo from a manifest bay,
// checking path existence and tmux liveness for each surface.
func (e *Engine) buildBayInfo(bay *manifest.Bay, agent string, waitingWindows map[string]bool) BayInfo {
	bayPath := config.ExpandPath(bay.Path)
	_, statErr := os.Stat(bayPath)

	branch := ""
	pr := ""
	if !manifest.IsHomeBay(bay) && bay.Worktree != nil {
		branch = bay.Worktree.Branch
		pr = bay.Worktree.PR
	}

	bayInfo := BayInfo{
		ID:           bay.ID,
		Name:         bay.Name,
		Description:  bay.Description,
		Item:         bay.Item,
		Role:         bay.Role,
		State:        bayState(bay),
		Type:         string(bay.Type),
		Path:         bay.Path,
		Branch:       branch,
		PR:           pr,
		Pending:      !manifest.IsHomeBay(bay) && bay.Worktree != nil && bay.Worktree.Branch != "" && !bay.IsMerged(),
		Setup:        manifest.PrepareSetupSummary(bay.Prepare),
		Missing:      !manifest.IsHomeBay(bay) && bay.Path != "" && statErr != nil,
		DefaultAgent: agent,
		SyncStatus:   manifest.SyncStatusOK,
		SurfaceCount: len(bay.Surfaces),
	}

	if bayInfo.Missing {
		bayInfo.SyncStatus = manifest.SyncStatusMissing
	}

	// Compute dirty state from git.
	if !manifest.IsHomeBay(bay) && bay.Path != "" && statErr == nil {
		if dirty, err := e.Git.IsDirty(bayPath); err == nil {
			bayInfo.Dirty = dirty
		}
	}

	for _, s := range bay.Surfaces {
		sInfo := SurfaceInfo{
			ID:      s.ID,
			Name:    s.Name,
			Type:    string(s.Type),
			Backend: string(s.Backend),
			Status:  manifest.SyncStatusOK,
			State:   s.State,
		}
		if s.Agent != nil {
			sInfo.Agent = *s.Agent
			sInfo.Account = s.Account
		}
		if s.CarriedOn != nil {
			sInfo.LeftOpen = s.CarriedOn.LeftOpen
			sInfo.Moved = s.CarriedOn.Moved
		}
		if s.Command != nil {
			sInfo.Command = *s.Command
		}

		if s.Tmux != nil && s.Tmux.WindowID != "" {
			exists, _ := e.Panes.TabExists(s.Tmux.WindowID)
			if !exists {
				sInfo.Status = manifest.SyncStatusStale
				bayInfo.Stale = true
			} else if waitingWindows[s.Tmux.WindowID] {
				bayInfo.Waiting = true
			}
		}

		bayInfo.Surfaces = append(bayInfo.Surfaces, sInfo)
	}

	if bayInfo.Missing {
		bayInfo.Stale = false
	}
	if bayInfo.SyncStatus == manifest.SyncStatusOK && bayInfo.Stale {
		bayInfo.SyncStatus = manifest.SyncStatusStale
	}
	return bayInfo
}

// BayInfoByName returns the runtime view for a single bay.
// This does NOT call List() or SyncAll — it loads the manifest and
// builds info for just the requested bay. Callers that display
// data should call SyncAll first.
func (e *Engine) BayInfoByName(dockName, bayID string) (*BayInfo, error) {
	m, err := e.LoadManifest()
	if err != nil {
		return nil, err
	}
	dock := m.FindDock(dockName)
	if dock == nil {
		return nil, fmt.Errorf("unknown dock %q", dockName)
	}
	bay := dock.FindBayByID(bayID)
	if bay == nil {
		return nil, fmt.Errorf("bay %q not found in dock %q", bayID, dockName)
	}
	if err := validatePersistedHomeBayShape(dock, bay); err != nil {
		return nil, err
	}
	agent := e.resolvedDockAgent(dockName, m)
	waitingWindows, _ := e.Panes.WaitingTabs(dockName)
	info := e.buildBayInfo(bay, agent, waitingWindows)
	addRunning(e.runningNow(), dockName, &info)
	info.Left = bay.Left
	return &info, nil
}

// bayState returns the bay's worked-out lifecycle state.
func bayState(bay *manifest.Bay) string {
	word, _ := bay.WorkState()
	return word
}
