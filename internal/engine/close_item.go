package engine

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/commonfabric/bay/internal/config"
	"github.com/commonfabric/bay/internal/git"
	"github.com/commonfabric/bay/internal/manifest"
)

// beingClosed reports whether cleanup has a claim on the bay.
func beingClosed(bay *manifest.Bay) bool { return bay.BeingClosed(time.Now().Unix()) }

// surfacesOf names a bay's windows and panes as the manifest records them.
func surfacesOf(bay *manifest.Bay) string {
	var b strings.Builder
	for _, s := range bay.Surfaces {
		fmt.Fprintf(&b, "%d %s", s.ID, s.Name)
		if s.Tmux != nil {
			fmt.Fprintf(&b, " %s %s", s.Tmux.WindowID, s.Tmux.PaneID)
		}
		b.WriteString("\n")
	}
	fmt.Fprintf(&b, "%d starting", len(bay.PendingSurfaces))
	return b.String()
}

// maxNames is how many names a reason holds.
const maxNames = 30

// lineOf lists names one to a line, and counts those left out.
func lineOf(names []string) string {
	if len(names) > maxNames {
		names = append(append([]string{}, names[:maxNames]...), fmt.Sprintf("and %d more", len(names)-maxNames))
	}
	return strings.Join(names, "\n")
}

// Ignored finds what git ignores in the bay's worktree, apart from what
// can be made again.
func (e *Engine) Ignored(dock *manifest.Dock, bay *manifest.Bay) (git.Ignored, error) {
	dirs, err := config.Rebuildable(e.Config, dock.Name, config.ExpandPath(dock.Path))
	if err != nil {
		return git.Ignored{}, err
	}
	return e.Git.IgnoredFiles(bay.Path, git.Rebuildable{
		Dirs: dirs,
		// What ensureBayAwareness writes in a file that was not there.
		Files: map[string]string{"CLAUDE.local.md": bayAwarenessBlock + "\n"},
	})
}

// ContentOf names the whole content of the bay's worktree, what git ignores
// included, apart from what can be made again.
func (e *Engine) ContentOf(dock *manifest.Dock, bay *manifest.Bay) (string, error) {
	snapshot, err := e.Git.Snapshot(bay.Path)
	if err != nil {
		return "", err
	}
	ignored, err := e.Ignored(dock, bay)
	if err != nil {
		return "", err
	}
	return snapshot + " " + ignored.Hash, nil
}

// InspectClose says what closing the bay would lose, from git alone: its
// uncommitted files, its commits that are not merged, and the files that
// git ignores and that cannot be made again. It returns nil
// when there is nothing. A check that cannot be made is a BlockError.
func (e *Engine) InspectClose(dock *manifest.Dock, bay *manifest.Bay) *manifest.CloseBlock {
	if bay.Type != manifest.BayTypeWorktree {
		return nil
	}
	failed := func(err error) *manifest.CloseBlock {
		return &manifest.CloseBlock{Kind: manifest.BlockError, Detail: err.Error()}
	}
	if _, err := os.Stat(bay.Path); err != nil {
		return failed(err)
	}
	branch, err := e.Git.CurrentBranch(bay.Path)
	if err != nil {
		return failed(err)
	}
	dirty, err := e.Git.DirtyNames(bay.Path)
	if err != nil {
		return failed(err)
	}
	commits, err := e.Git.UnmergedCommits(bay.Path)
	if err != nil {
		return failed(err)
	}
	ignored, err := e.Ignored(dock, bay)
	if err != nil {
		return failed(err)
	}
	files := len(dirty)
	block := &manifest.CloseBlock{Files: files, FileNames: lineOf(dirty), Commits: commits, Branch: branch,
		Ignored: ignored.Count, IgnoredNames: lineOf(ignored.Names)}
	if bay.Worktree != nil {
		block.PR = bay.Worktree.PR
	}
	switch {
	case files > 0:
		block.Kind = manifest.BlockFiles
	case commits > 0:
		block.Kind = manifest.BlockCommits
	case ignored.Count > 0:
		block.Kind = manifest.BlockIgnored
	default:
		return nil
	}
	return block
}

// CheckClose says what stops the bay from being closed with its item, or
// nil when nothing in its worktree does. The worktree must be clean. Its
// commits must be on the default branch or in a merged PR; for a dropped
// item it is enough that they are pushed.
func (e *Engine) CheckClose(dock *manifest.Dock, bay *manifest.Bay, dropped bool) *manifest.CloseBlock {
	if bay.Type != manifest.BayTypeWorktree {
		return nil
	}
	if bay.Path != "" {
		if err := e.Git.Fetch(bay.Path); err != nil {
			return &manifest.CloseBlock{Kind: manifest.BlockError, Detail: err.Error()}
		}
	}
	// Closing a bay deletes the branch the manifest records. One that is
	// not checked out has not been checked.
	if bay.Worktree != nil && bay.Worktree.Branch != "" {
		branch, err := e.Git.CurrentBranch(bay.Path)
		if err != nil {
			return &manifest.CloseBlock{Kind: manifest.BlockError, Detail: err.Error()}
		}
		if branch != bay.Worktree.Branch {
			return &manifest.CloseBlock{Kind: manifest.BlockError, Branch: branch,
				Detail: "the branch " + bay.Worktree.Branch + " is recorded and is not checked out"}
		}
	}
	block := e.InspectClose(dock, bay)
	if block == nil || block.Kind != manifest.BlockCommits {
		return block
	}
	failed := func(err error) *manifest.CloseBlock {
		block.Kind, block.Detail = manifest.BlockError, err.Error()
		return block
	}
	// landed is the reason that is left when the commits are none.
	landed := func() *manifest.CloseBlock {
		if block.Ignored == 0 {
			return nil
		}
		block.Kind, block.Commits = manifest.BlockIgnored, 0
		return block
	}
	// When GitHub cannot be asked about the PR, commits that are not
	// pushed still need the person.
	var lookup error
	if block.PR == "" && block.Branch != "" {
		block.PR, lookup = e.Git.PRForBranch(bay.Path, block.Branch)
	}
	if block.PR != "" {
		merged, err := e.Git.LocalHeadInMergedPR(bay.Path, block.PR)
		if err == nil && merged {
			// A PR merged into another feature branch has not landed.
			onDefault, baseErr := e.Git.PRBaseIsDefault(bay.Path, block.PR)
			if baseErr != nil {
				return failed(baseErr)
			}
			if onDefault {
				return landed()
			}
		}
		lookup = err
	}
	unpushed, err := e.Git.HasUnpushedCommits(bay.Path)
	if err != nil {
		return failed(err)
	}
	if unpushed {
		if lookup != nil {
			block.Detail = lookup.Error()
		}
		return block
	}
	if dropped {
		// The local copy of a remote branch outlives the branch.
		pushed, err := e.Git.RemoteHasHead(bay.Path)
		if err != nil {
			return failed(err)
		}
		if pushed {
			return landed()
		}
		return block
	}
	if lookup != nil {
		return failed(lookup)
	}
	if block.PR != "" {
		state, err := e.Git.PRState(bay.Path, block.PR)
		if err != nil {
			return failed(err)
		}
		if state == "OPEN" {
			block.Kind = manifest.BlockPR
		}
	}
	return block
}

// SetCloseBlock records why a bay could not be closed, or clears the
// record when block is nil. A bay that no longer names item is left
// alone; an empty item matches any bay.
func (e *Engine) SetCloseBlock(dockName, bayID, item string, block *manifest.CloseBlock) error {
	return e.withManifestMaybe(func(m *manifest.Manifest) (bool, error) {
		dock := m.FindDock(dockName)
		if dock == nil {
			return false, nil
		}
		bay := dock.FindBayByID(bayID)
		if bay == nil || (item != "" && bay.Item != item) || bay.CloseBlocked.Same(block) {
			return false, nil
		}
		bay.CloseBlocked = block
		return true, nil
	})
}

// CloseForItem closes a bay because its item was closed. The close is not
// forced. still is called twice, each time with the bay as the manifest
// has it then: before the bay is claimed, and immediately before anything
// is removed. The claim, taken under the manifest's lock, keeps the bay
// from being given to another item and from getting a window in between.
// An error from still, a bay that no longer names item, a HEAD other than
// the given one, a new uncommitted file, or a window that was not there
// when still last looked stops the close.
func (e *Engine) CloseForItem(dockName, bayID, item, path, head string, still func(*manifest.Dock, *manifest.Bay) error) error {
	// look reads the bay anew, asks still, and returns its windows.
	look := func(claimed bool) (string, error) {
		m, err := e.LoadManifest()
		if err != nil {
			return "", err
		}
		bay, err := namedBay(m, dockName, bayID, item, path)
		if err != nil {
			return "", err
		}
		// A bay made anew with the same id, path and item has no claim.
		if claimed && !beingClosed(bay) {
			return "", fmt.Errorf("bay %s/%s is another bay now", dockName, bayID)
		}
		return surfacesOf(bay), still(m.FindDock(dockName), bay)
	}
	surfaces, err := look(false)
	if err != nil {
		return err
	}
	added := fmt.Errorf("a window of bay %s/%s changed while it was being closed", dockName, bayID)
	if err := e.withManifest(func(m *manifest.Manifest) error {
		bay, err := namedBay(m, dockName, bayID, item, path)
		if err != nil {
			return err
		}
		if beingClosed(bay) {
			return manifest.ErrBayClosing
		}
		if surfacesOf(bay) != surfaces {
			return added
		}
		bay.ClosingSince = time.Now().Unix()
		return nil
	}); err != nil {
		return err
	}
	// The bay as it was when it was removed, to tell its windows by.
	var lastDock manifest.Dock
	var last manifest.Bay
	confirm := func() error {
		now, err := look(true)
		if err != nil {
			return err
		}
		if now != surfaces {
			return added
		}
		m, err := e.LoadManifest()
		if err != nil {
			return err
		}
		bay, err := namedBay(m, dockName, bayID, item, path)
		if err != nil {
			return err
		}
		lastDock, last = *m.FindDock(dockName), *bay
		if path != "" && bay.Type == manifest.BayTypeWorktree {
			now, err := e.Git.Head(path)
			if err != nil {
				return err
			}
			if now != head {
				return fmt.Errorf("new commits were made while it was being closed")
			}
			files, err := e.Git.DirtyFiles(path)
			if err != nil {
				return err
			}
			if files > 0 {
				return fmt.Errorf("files were changed while it was being closed")
			}
			ignored, err := e.Ignored(&lastDock, &last)
			if err != nil {
				return err
			}
			if ignored.Count > 0 {
				return fmt.Errorf("ignored files were added while it was being closed")
			}
		}
		// The checks take time: the claim and the windows are read last.
		if m, err = e.LoadManifest(); err != nil {
			return err
		}
		if bay, err = namedBay(m, dockName, bayID, item, path); err != nil {
			return err
		}
		if !beingClosed(bay) || surfacesOf(bay) != surfaces {
			return added
		}
		lastDock, last = *m.FindDock(dockName), *bay
		panes, err := e.BayPanes(&lastDock, &last)
		if err != nil {
			return err
		}
		if panes.Foreign != "" {
			return fmt.Errorf("%s is not shown to be the bay's", panes.Foreign)
		}
		return nil
	}
	own := func(windowID string) bool {
		panes, err := e.BayPanes(&lastDock, &last)
		return err == nil && panes.Windows[windowID]
	}
	err = e.bayClose(dockName, bayID, false, confirm, own)
	if err != nil {
		_ = e.withManifestMaybe(func(m *manifest.Manifest) (bool, error) {
			bay, findErr := namedBay(m, dockName, bayID, item, path)
			if findErr != nil || bay.ClosingSince == 0 {
				return false, nil
			}
			bay.ClosingSince = 0
			return true, nil
		})
	}
	return err
}

// namedBay finds the bay that names item and has the given path. Bay ids
// are reused after a close, and the path tells two uses of an id apart as
// far as the manifest can.
func namedBay(m *manifest.Manifest, dockName, bayID, item, path string) (*manifest.Bay, error) {
	dock := m.FindDock(dockName)
	if dock == nil {
		return nil, fmt.Errorf("dock %s no longer exists", dockName)
	}
	bay := dock.FindBayByID(bayID)
	if bay == nil {
		return nil, fmt.Errorf("bay %s/%s no longer exists", dockName, bayID)
	}
	if manifest.IsHomeBay(bay) {
		return nil, fmt.Errorf("bay %s/%s is the dock's home", dockName, bayID)
	}
	if bay.Item != item || strings.TrimSpace(item) == "" {
		return nil, fmt.Errorf("bay %s/%s no longer works on %s", dockName, bayID, item)
	}
	if bay.Type == manifest.BayTypeWorktree && bay.Path != path {
		return nil, fmt.Errorf("bay %s/%s is another bay now", dockName, bayID)
	}
	return bay, nil
}

// recordRefusedClose records why bay did not close a bay whose last
// window went away.
func (e *Engine) recordRefusedClose(dockName, bayID string, cause error) {
	m, err := e.LoadManifest()
	if err != nil {
		return
	}
	dock := m.FindDock(dockName)
	if dock == nil {
		return
	}
	bay := dock.FindBayByID(bayID)
	if bay == nil {
		return
	}
	block := e.InspectClose(dock, bay)
	// Ignored files do not stop the close of an emptied bay.
	if block == nil || block.Kind == manifest.BlockError || block.Kind == manifest.BlockIgnored {
		block = &manifest.CloseBlock{Kind: manifest.BlockError, Detail: cause.Error()}
	}
	_ = e.SetCloseBlock(dockName, bayID, "", block)
}
