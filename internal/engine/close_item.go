package engine

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/commonfabric/bay/internal/manifest"
)

// closingClaimSeconds is how long a claim on a bay holds. A claim older
// than this was left by a cleanup that did not finish.
const closingClaimSeconds = 300

// errBayClosing is returned for a bay that cleanup is removing.
var errBayClosing = errors.New("this bay is being closed with its item; try again in a moment")

// beingClosed reports whether cleanup has a claim on the bay.
func beingClosed(bay *manifest.Bay) bool {
	return bay.ClosingSince != 0 && time.Now().Unix()-bay.ClosingSince < closingClaimSeconds
}

// InspectClose says what closing the bay would lose, from git alone: its
// uncommitted files, and its commits that are not merged. It returns nil
// when there is nothing. A check that cannot be made is a BlockError.
func (e *Engine) InspectClose(bay *manifest.Bay) *manifest.CloseBlock {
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
	files, err := e.Git.DirtyFiles(bay.Path)
	if err != nil {
		return failed(err)
	}
	commits, err := e.Git.UnmergedCommits(bay.Path)
	if err != nil {
		return failed(err)
	}
	block := &manifest.CloseBlock{Files: files, Commits: commits, Branch: branch}
	if bay.Worktree != nil {
		block.PR = bay.Worktree.PR
	}
	switch {
	case files > 0:
		block.Kind = manifest.BlockFiles
	case commits > 0:
		block.Kind = manifest.BlockCommits
	default:
		return nil
	}
	return block
}

// CheckClose says what stops the bay from being closed with its item, or
// nil when nothing in its worktree does. The worktree must be clean. Its
// commits must be on the default branch or in a merged PR; for a dropped
// item it is enough that they are pushed.
func (e *Engine) CheckClose(bay *manifest.Bay, dropped bool) *manifest.CloseBlock {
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
	block := e.InspectClose(bay)
	if block == nil || block.Kind != manifest.BlockCommits {
		return block
	}
	failed := func(err error) *manifest.CloseBlock {
		block.Kind, block.Detail = manifest.BlockError, err.Error()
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
			return nil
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
		return nil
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
// forced. still is called twice: before the bay is claimed, and immediately
// before anything is removed. The claim, taken under the manifest's lock,
// keeps the bay from being given to another item in between. An error from
// still, a bay that no longer names item, a moved HEAD or a new
// uncommitted file stops the close.
func (e *Engine) CloseForItem(dockName, bayID, item, path string, still func() error) error {
	head := func() (string, error) {
		if path == "" {
			return "", nil
		}
		return e.Git.Head(path)
	}
	if err := still(); err != nil {
		return err
	}
	before, err := head()
	if err != nil {
		return err
	}
	if err := e.withManifest(func(m *manifest.Manifest) error {
		bay, err := namedBay(m, dockName, bayID, item, path)
		if err != nil {
			return err
		}
		if beingClosed(bay) {
			return errBayClosing
		}
		bay.ClosingSince = time.Now().Unix()
		return nil
	}); err != nil {
		return err
	}
	confirm := func() error {
		if err := still(); err != nil {
			return err
		}
		m, err := e.LoadManifest()
		if err != nil {
			return err
		}
		bay, err := namedBay(m, dockName, bayID, item, path)
		if err != nil {
			return err
		}
		// A bay made anew with the same id, path and item has no claim.
		if !beingClosed(bay) {
			return fmt.Errorf("bay %s/%s is another bay now", dockName, bayID)
		}
		if path == "" {
			return nil
		}
		now, err := head()
		if err != nil {
			return err
		}
		if now != before {
			return fmt.Errorf("new commits were made while it was being closed")
		}
		files, err := e.Git.DirtyFiles(path)
		if err != nil {
			return err
		}
		if files > 0 {
			return fmt.Errorf("files were changed while it was being closed")
		}
		return nil
	}
	err = e.bayClose(dockName, bayID, false, confirm)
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
	block := e.InspectClose(bay)
	if block == nil || block.Kind == manifest.BlockError {
		block = &manifest.CloseBlock{Kind: manifest.BlockError, Detail: cause.Error()}
	}
	_ = e.SetCloseBlock(dockName, bayID, "", block)
}
