package engine

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/commonfabric/bay/internal/config"
	"github.com/commonfabric/bay/internal/git"
	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/running"
)

// BayRestore opens the closed bay bayID of the dock again, with its ID, its
// path, the files saved when it closed and its panes. An agent resumes the
// conversation that ran in its pane. The bay leaves the archive. When the
// bay is open and something is missing in it, the error says what, and the
// bay is returned with it. Of several closed bays that had the ID, it is the
// one that closed last.
func (e *Engine) BayRestore(dockName, bayID string) (*manifest.Bay, error) {
	return e.bayRestore(dockName, bayID, nil)
}

// neverRestores is an error of a closed bay that a later try does not open
// either.
type neverRestores struct{ error }

func (n neverRestores) Unwrap() error { return n.error }

// bayRestore is BayRestore for the bay that entry of the undo-close queue
// names, or without one for the bay that closed last. The bay's entry leaves
// the queue when the bay is open, and when it can never open.
func (e *Engine) bayRestore(dockName, bayID string, entry *manifest.ClosedEntry) (*manifest.Bay, error) {
	m, err := e.LoadManifest()
	if err != nil {
		return nil, err
	}
	var bay, closed *manifest.Bay
	if dock := m.FindDock(dockName); dock != nil && dock.FindBayByID(bayID) != nil {
		err = neverRestores{fmt.Errorf("%s:%s is open", dockName, bayID)}
	} else if closed, entry, err = e.closedBay(dockName, bayID, entry); err == nil {
		bay, err = e.reopen(m, dockName, closed)
	}
	if entry != nil && (bay != nil || errors.As(err, new(neverRestores))) {
		if dropErr := e.dropClosedBay(dockName, *entry); err == nil {
			err = dropErr
		}
	}
	return bay, err
}

// closedBay finds a closed bay in the archive, and its entry in the
// undo-close queue, or nil when the queue has none.
func (e *Engine) closedBay(dockName, bayID string, entry *manifest.ClosedEntry) (*manifest.Bay, *manifest.ClosedEntry, error) {
	archive, err := manifest.LoadArchive(e.archivePath)
	if err != nil {
		return nil, entry, e.archiveProblem(err)
	}
	var closed *manifest.Bay
	if archived := archive.FindDock(dockName); archived != nil {
		// The archive has the bay that closed last at its end.
		for _, bay := range slices.Backward(archived.Bays) {
			if bay.ID == bayID && (entry == nil || bay.Saved == entry.Saved) {
				closed = &bay
				break
			}
		}
	}
	if closed == nil {
		return nil, entry, neverRestores{fmt.Errorf("no closed bay %s:%s is recorded", dockName, bayID)}
	}
	if entry == nil {
		entries, err := e.ListClosedEntries(dockName)
		if err != nil {
			return nil, nil, err
		}
		for _, one := range entries {
			if one.Kind == manifest.ClosedKindBay && one.Bay == bayID && one.Saved == closed.Saved {
				entry = &one
			}
		}
	}
	found := *closed
	if entry != nil && entry.Name != "" {
		// The archive gives a name that it has already a number.
		found.Name = entry.Name
	}
	return &found, entry, nil
}

// dropClosedBay removes the entry of a closed bay from the undo-close queue.
func (e *Engine) dropClosedBay(dockName string, entry manifest.ClosedEntry) error {
	return e.withDockMaybe(dockName, func(m *manifest.Manifest) (bool, error) {
		dock := m.FindDock(dockName)
		if dock == nil {
			return false, nil
		}
		before := len(dock.ClosedEntries)
		dock.ClosedEntries = slices.DeleteFunc(dock.ClosedEntries, func(one manifest.ClosedEntry) bool { return sameClosedEntry(one, entry) })
		return len(dock.ClosedEntries) != before, nil
	})
}

// reopen opens a bay of the archive again. See BayRestore.
func (e *Engine) reopen(m *manifest.Manifest, dockName string, closed *manifest.Bay) (*manifest.Bay, error) {
	bayID := closed.ID
	dock := m.FindDock(dockName)
	if dock == nil {
		return nil, fmt.Errorf("unknown dock %q", dockName)
	}
	bay := reopened(closed)
	if err := e.checkItemFree(m, &bay); err != nil {
		return nil, neverRestores{fmt.Errorf("%s:%s stays closed: %w", dockName, bayID, err)}
	}

	repoPath := config.ExpandPath(dock.Path)
	made := false
	var restored git.Restored
	var missing []string
	if bay.Type == manifest.BayTypeWorktree && !(closed.Kept && pathExists(bay.Path)) {
		if closed.Saved == "" {
			return nil, neverRestores{fmt.Errorf("the files of %s:%s were not saved when it closed", dockName, bayID)}
		}
		branch := ""
		if bay.Worktree != nil {
			branch = bay.Worktree.Branch
		}
		if err := os.MkdirAll(dock.EffectiveWorktreeDir(), 0o755); err != nil {
			return nil, err
		}
		var err error
		restored, err = e.Git.RestoreWorktree(repoPath, bay.Path, closed.Saved, branch)
		if err != nil {
			err = fmt.Errorf("the worktree of %s:%s could not be made again: %w", dockName, bayID, err)
			if errors.Is(err, git.ErrNoSave) {
				err = neverRestores{err}
			}
			return nil, err
		}
		made = true
		if branch != "" && !restored.OnBranch {
			bay.Worktree.Branch = ""
			missing = append(missing, fmt.Sprintf("the branch %s is at another commit or in another worktree, so the worktree is on no branch", branch))
		}
		include, err := e.resolveWorktreeInclude(repoPath)
		if err == nil {
			// A file that the save brought back stays.
			include = slices.DeleteFunc(include, func(name string) bool {
				_, err := os.Lstat(filepath.Join(bay.Path, name))
				return err == nil
			})
			err = copyWorktreeIncludeFiles(repoPath, bay.Path, include)
		}
		if err != nil {
			missing = append(missing, err.Error())
		}
	} else if !pathExists(bay.Path) {
		return nil, neverRestores{fmt.Errorf("the folder of %s:%s, %s, does not exist", dockName, bayID, bay.Path)}
	}

	fail := func(err error) (*manifest.Bay, error) {
		if made {
			if removeErr := e.Git.RemoveWorktree(repoPath, bay.Path, true); removeErr != nil {
				err = fmt.Errorf("%w; and %s was not removed: %w", err, bay.Path, removeErr)
			} else if restored.MadeBranch {
				if branchErr := e.Git.DeleteBranch(repoPath, bay.Worktree.Branch); branchErr != nil {
					err = fmt.Errorf("%w; and the branch %s was not removed: %w", err, bay.Worktree.Branch, branchErr)
				}
			}
		}
		return nil, err
	}
	startNew, notResumed := e.notResumable(&bay)
	missing = append(missing, notResumed...)
	adopt := !dockHasRecordedTmuxSurfaces(dock)
	if _, err := e.ensureSessionForBay(dockName, adopt); err != nil {
		return fail(err)
	}
	var one manifest.Dock
	if err := e.withDockAndItems(dockName, func(m *manifest.Manifest) error {
		dock := m.FindDock(dockName)
		if dock == nil {
			return fmt.Errorf("unknown dock %q", dockName)
		}
		for i := range m.Docks {
			if m.Docks[i].FindBayByID(bay.ID) != nil {
				return fmt.Errorf("bay ID %s is already in use in dock %q", bay.ID, m.Docks[i].Name)
			}
		}
		if err := checkPrimaryFree(m, bay.Item, bay.Role, "", ""); err != nil {
			return err
		}
		if adopt {
			if err := e.adoptSession(dock); err != nil {
				return err
			}
		}
		bay.Name = uniqueBayName(dock, nil, bay.Name)
		if err := dock.AddBay(bay); err != nil {
			return err
		}
		one = *dock
		return nil
	}); err != nil {
		return fail(err)
	}

	// Recovery opens the windows, for a dock with this bay only.
	bay.Surfaces = cloneSurfaces(bay.Surfaces)
	one.Bays, one.Surfaces, one.Host = []manifest.Bay{bay}, nil, nil
	m, err := e.LoadManifest()
	if err != nil {
		return &bay, err
	}
	read := recordedPanesOf(&one)
	outcome := e.recoverDockBaysWith(&one, m, startNew)
	if outcome.changed {
		if err := e.mergeRecoveredDockState(&one, read); err != nil {
			outcome.errs = append(outcome.errs, err.Error())
		}
	}
	missing = append(append(missing, outcome.errs...), outcome.warnings...)
	if !slices.ContainsFunc(one.Bays[0].Surfaces, func(s manifest.Surface) bool { return s.Tmux != nil && s.Tmux.PaneID != "" }) {
		if err := e.SurfaceAdd(SurfaceAddOptions{DockName: dockName, BayName: bayID, Type: manifest.SurfaceTypeShell, Name: "shell"}); err != nil {
			missing = append(missing, err.Error())
		}
	}
	e.cleanPlaceholders(dockName)
	e.refreshDockWindowNamesByName(dockName)

	if err := manifest.UpdateDock(e.archivePath, dockName, func(_ *manifest.Manifest, dock *manifest.Dock) (bool, error) {
		if dock == nil {
			return false, nil
		}
		for i, one := range slices.Backward(dock.Bays) {
			if one.ID == bayID && one.Saved == closed.Saved {
				dock.Bays = slices.Delete(dock.Bays, i, i+1)
				return true, nil
			}
		}
		return false, nil
	}); err != nil {
		missing = append(missing, fmt.Sprintf("the record of closed bays still has it: %v", err))
	}
	now, err := e.BayShow(dockName, bayID)
	if err != nil {
		now = &bay
	}
	if len(missing) > 0 {
		return now, fmt.Errorf("%s:%s is open again, but: %s", dockName, bayID, strings.Join(missing, "; "))
	}
	return now, nil
}

// notResumable takes from bay, a closed bay, the conversations that must not
// be resumed: one that runs in another pane now, or may, as what runs cannot
// be read, one that went on as a copy under another login, and one whose file
// is gone. It says why for each. It returns the IDs of the surfaces that had
// them, and of the agent panes with no conversation recorded: resuming the
// newest one in the folder could take one that runs elsewhere.
func (e *Engine) notResumable(bay *manifest.Bay) (startNew map[int]bool, why []string) {
	var list *running.List
	asked := false
	startNew = map[int]bool{}
	for i := range bay.Surfaces {
		s := &bay.Surfaces[i]
		c := s.Conversation
		if c == nil || c.ID == "" {
			if s.Type == manifest.SurfaceTypeAgent {
				startNew[s.ID] = true
			}
			continue
		}
		same := func(id, file string) bool { return id == c.ID && (file == c.File || file == "" || c.File == "") }
		if !asked {
			list, asked = e.runningNow(), true
		}
		reason := ""
		if list == nil {
			reason = "may run in another pane, as what runs now could not be read"
		} else if slices.ContainsFunc(list.Panes, func(p running.Pane) bool { return p.Agent != nil && same(p.Agent.Conversation, p.Agent.File) }) {
			reason = "runs in another pane"
		} else if slices.ContainsFunc(bay.Left, func(l manifest.LeftConversation) bool { return same(l.ID, l.File) }) {
			reason = "went on under another login"
		} else if c.File != "" && !pathExists(c.File) {
			reason = "has no file any more"
		}
		if reason == "" {
			continue
		}
		s.Conversation = nil
		startNew[s.ID] = true
		why = append(why, fmt.Sprintf("the conversation of %s %s, so it was not resumed", s.Name, reason))
	}
	return startNew, why
}

// reopened is a closed bay as it is recorded when it opens again, before
// its windows are made.
func reopened(closed *manifest.Bay) manifest.Bay {
	bay := *closed
	bay.PendingCloseAt, bay.ClosingSince, bay.RemovingSince, bay.CloseBlocked = 0, 0, 0, nil
	bay.Kept, bay.KeptHolds, bay.Saved = false, "", ""
	bay.LastActive = time.Now().Unix()
	if closed.Worktree != nil {
		worktree := *closed.Worktree
		bay.Worktree = &worktree
	}
	bay.Surfaces = cloneSurfaces(closed.Surfaces)
	for i := range bay.Surfaces {
		if t := bay.Surfaces[i].Tmux; t != nil {
			t.WindowID, t.PaneID = "", ""
		}
	}
	return bay
}

// cloneSurfaces copies surfaces, and what each records of its tmux pane.
func cloneSurfaces(surfaces []manifest.Surface) []manifest.Surface {
	copied := slices.Clone(surfaces)
	for i := range copied {
		if t := copied[i].Tmux; t != nil {
			attrs := *t
			copied[i].Tmux = &attrs
		}
	}
	return copied
}

// checkItemFree refuses to open a bay again on a docket item that is closed,
// or that has another bay in its place.
func (e *Engine) checkItemFree(m *manifest.Manifest, bay *manifest.Bay) error {
	if bay.Item == "" {
		return nil
	}
	if e.ItemOpen != nil {
		if err := e.ItemOpen(bay.Item, ""); err != nil {
			return err
		}
	}
	return checkPrimaryFree(m, bay.Item, bay.Role, "", "")
}
