package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
	"sync"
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

// lineOf lists names one to a line, as manifest.ShownName shows them, and
// counts those left out.
func lineOf(names []string) string {
	more := len(names) - maxNames
	names = shown(names[:min(len(names), maxNames)])
	if more > 0 {
		names = append(names, fmt.Sprintf("and %d more", more))
	}
	return strings.Join(names, "\n")
}

// shown is names as manifest.ShownName shows them.
func shown(names []string) []string {
	out := make([]string, len(names))
	for i, name := range names {
		out[i] = manifest.ShownName(name)
	}
	return out
}

// Ignored finds what git ignores in the bay's worktree, apart from what
// may be deleted. Without hash the files' content is not read.
func (e *Engine) Ignored(dock *manifest.Dock, bay *manifest.Bay, hash bool) (git.Ignored, error) {
	patterns, err := config.Bayignore(e.Config, dock.Name, config.ExpandPath(dock.Path))
	if err != nil {
		return git.Ignored{}, err
	}
	return e.Git.IgnoredFiles(bay.Path, git.Except{
		Patterns: patterns,
		NoHash:   !hash,
		// What bay new and dock sync copy.
		Checkout: config.ExpandPath(dock.Path),
		Include:  worktreeIncludeName,
		// What ensureBayAwareness writes in a file that was not there.
		Files: map[string]string{"CLAUDE.local.md": bayAwarenessBlock + "\n"},
	})
}

// contentOf names the whole content of the bay's worktree, what git ignores
// included, apart from what can be made again.
func (e *Engine) contentOf(dock *manifest.Dock, bay *manifest.Bay) (string, error) {
	changes, err := e.Git.Changes(bay.Path, "HEAD")
	if err != nil {
		return "", err
	}
	ignored, err := e.Ignored(dock, bay, true)
	if err != nil {
		return "", err
	}
	left, err := e.Git.LeftBehind(bay.Path)
	if err != nil {
		return "", err
	}
	logs, err := e.Git.LogState(bay.Path)
	if err != nil {
		return "", err
	}
	_, submodules, err := e.Git.Submodules(bay.Path)
	if err != nil {
		return "", err
	}
	return changes.Content + " " + logs + " " + ignored.Hash + " " + strings.Join(left, ",") + " " + submodules, nil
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
		if worktreeGone(bay.Path) {
			if err := e.Removed(dock, bay); err != nil {
				return failed(err)
			}
			return nil
		}
		return failed(err)
	}
	branch, err := e.Git.CurrentBranch(bay.Path)
	if err != nil {
		return failed(err)
	}
	changes, err := e.Git.Changes(bay.Path, "HEAD")
	if err != nil {
		return failed(err)
	}
	dirty := changes.Names
	commits, err := e.Git.UnmergedCommits(bay.Path)
	if err != nil {
		return failed(err)
	}
	ignored, err := e.Ignored(dock, bay, false)
	if err != nil {
		return failed(err)
	}
	files := len(dirty)
	left, err := e.Git.LeftBehind(bay.Path)
	if err != nil {
		return failed(err)
	}
	submodules, _, err := e.Git.Submodules(bay.Path)
	if err != nil {
		return failed(err)
	}
	logged := len(left)
	left = slices.DeleteFunc(slices.Clone(left), func(name string) bool { return name == git.NoLog })
	block := &manifest.CloseBlock{NoLog: len(left) < logged, Left: len(left), LeftNames: lineOf(left), Files: files, FileNames: lineOf(dirty), Commits: commits, Branch: branch,
		Ignored: ignored.Count, IgnoredNames: lineOf(ignored.Names), Submodules: strings.Join(shown(submodules), "\n")}
	if bay.Worktree != nil {
		block.PR = bay.Worktree.PR
	}
	if block.Doing, err = e.Git.Doing(bay.Path); err != nil {
		return failed(err)
	}
	if commits > 0 {
		if e.inMergedPR(bay) {
			// A PR merged by squashing leaves its commits off the default
			// branch, and its merge holds them all.
			block.Commits = 0
		} else {
			held, err := e.Git.Held(bay.Path, "HEAD")
			if err != nil {
				return failed(err)
			}
			block.Unheld = !held
		}
	}
	// The branch bay records goes with the bay.
	if bay.Worktree != nil && bay.Worktree.Branch != "" && bay.Worktree.Branch != branch {
		other, err := e.otherBranch(bay)
		if err != nil {
			return failed(err)
		}
		if other != "" && !slices.Contains(left, other) {
			left = append(left, other)
			block.Left, block.LeftNames = len(left), lineOf(left)
		}
	}
	block.Kind = kindOf(block)
	if block.Kind == "" {
		return nil
	}
	return block
}

// kindOf is the first reason in a block that says what a bay holds, or ""
// when it holds nothing.
func kindOf(b *manifest.CloseBlock) string {
	switch {
	case b.Files > 0:
		return manifest.BlockFiles
	case b.Commits > 0:
		return manifest.BlockCommits
	case b.Submodules != "":
		return manifest.BlockUnchecked
	case b.Doing != "":
		return manifest.BlockDoing
	case b.Ignored > 0:
		return manifest.BlockIgnored
	case b.Left > 0 || b.NoLog:
		return manifest.BlockLeft
	}
	return ""
}

// inMergedPR reports whether HEAD is in the bay's PR and that PR was merged
// into the default branch: HEAD is the PR's head when it was merged, or one
// of its commits. A commit made after the merge is in no merged PR. What
// GitHub cannot answer counts as not merged.
func (e *Engine) inMergedPR(bay *manifest.Bay) bool {
	if !e.localHeadInMergedPR(bay) {
		return false
	}
	onDefault, err := e.Git.PRBaseIsDefault(bay.Path, bay.Worktree.PR)
	return err == nil && onDefault
}

// otherBranch names the branch bay records, which is not the one checked
// out, when only it has its commits.
func (e *Engine) otherBranch(bay *manifest.Bay) (string, error) {
	branch := bay.Worktree.Branch
	exists, err := e.Git.LocalBranchExists(bay.Path, branch)
	if err != nil || !exists {
		return "", err
	}
	landed, err := e.Git.BranchLanded(bay.Path, branch)
	if err != nil || landed {
		return "", err
	}
	return "branch " + branch, nil
}

// Look is what closing a bay now would lose. Block is nil when that is
// nothing. Content names it and the worktree's whole content: two looks
// with the same Content found the same.
type Look struct {
	Block   *manifest.CloseBlock
	Content string
}

// LookAt finds what closing a bay now would lose. Each question to the
// person shows its Block, and each removal the person agreed to compares its
// Content. What cannot be checked, or is changing, is an error.
func (e *Engine) LookAt(dock *manifest.Dock, bay *manifest.Bay) (Look, error) {
	if bay.Type != manifest.BayTypeWorktree {
		return Look{}, nil
	}
	if worktreeGone(bay.Path) {
		// A folder that is missing has no content to compare.
		return Look{}, errors.New("its folder is missing")
	}
	before, err := e.contentOf(dock, bay)
	if err != nil {
		return Look{}, err
	}
	block := e.InspectClose(dock, bay)
	if block != nil && block.Kind == manifest.BlockError {
		return Look{}, errors.New(block.Detail)
	}
	after, err := e.contentOf(dock, bay)
	if err != nil {
		return Look{}, err
	}
	if before != after {
		return Look{}, errors.New("it is changing")
	}
	found, err := json.Marshal(block)
	if err != nil {
		return Look{}, err
	}
	return Look{Block: block, Content: after + " " + string(found)}, nil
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
		block.Commits, block.Unheld = 0, false
		if block.Kind = kindOf(block); block.Kind == "" {
			return nil
		}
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
	return e.withDockMaybe(dockName, func(m *manifest.Manifest) (bool, error) {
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

// itemSince is what a new bay records as the time its item was set.
func itemSince(item string) int64 {
	if item == "" {
		return 0
	}
	return time.Now().Unix()
}

// ItemClose is a close of one bay because its item was closed.
type ItemClose struct {
	Dock, Bay string
	Item      string // as the bay names it
	Path      string
	// Still is asked twice, each time with the bay as the manifest has it
	// then: before the bay is claimed, and immediately before anything is
	// removed. An error from it stops the close.
	Still func(*manifest.Dock, *manifest.Bay) error
	// Head is the commit that was checked. It is not used with Approved.
	Head string
	// Approved is what the person agreed to lose. Without it the worktree
	// must hold nothing uncommitted or ignored.
	Approved *Approved
	// Gone says that an earlier close passed its checks, removed the
	// worktree and did not finish.
	Gone bool
}

// Approved is what the person was shown of a bay's worktree.
type Approved struct {
	Content    string // as LookAt named it
	LosesFiles bool   // it holds uncommitted files
}

// worktreeGone reports whether a path is known not to exist.
func worktreeGone(path string) bool {
	_, err := os.Lstat(path)
	return errors.Is(err, fs.ErrNotExist)
}

// Interrupted reports whether a close of the bay stopped after its checks
// and the bay's folder is missing. A folder is also missing while its
// volume is not mounted.
func Interrupted(bay *manifest.Bay) bool {
	return bay.RemovingSince != 0 && !beingClosed(bay) &&
		bay.Type == manifest.BayTypeWorktree && worktreeGone(bay.Path)
}

// Removed returns an error unless the bay's worktree was removed: its
// folder is missing, and git has no record of it.
func (e *Engine) Removed(dock *manifest.Dock, bay *manifest.Bay) error {
	if !worktreeGone(bay.Path) {
		return fmt.Errorf("the worktree of bay %s/%s exists", dock.Name, bay.ID)
	}
	if dock.Path == "" {
		return fmt.Errorf("dock %s has no checkout to ask about the worktree", dock.Name)
	}
	listed, err := e.Git.WorktreeListed(config.ExpandPath(dock.Path), bay.Path)
	if err != nil {
		return err
	}
	if listed {
		return errors.New("its folder is missing and git still has the worktree")
	}
	return nil
}

// CloseForItem closes a bay because its item was closed. The claim, taken
// under the manifest's lock, keeps the bay from being given to another item
// and from getting a window while it is closed. A bay that no longer names
// the item, a worktree that is not what was checked or approved, a window
// that was not there when Still last looked, or one that is not shown to be
// the bay's, stops the close. Only the bay's own windows are killed.
func (e *Engine) CloseForItem(c ItemClose) error {
	// look reads the bay anew, asks Still, and returns its windows.
	look := func(claimed bool) (string, error) {
		m, err := e.LoadManifest()
		if err != nil {
			return "", err
		}
		bay, err := namedBay(m, c.Dock, c.Bay, c.Item, c.Path)
		if err != nil {
			return "", err
		}
		// A bay made anew with the same id, path and item has no claim.
		if claimed && !beingClosed(bay) {
			return "", fmt.Errorf("bay %s/%s is another bay now", c.Dock, c.Bay)
		}
		return surfacesOf(bay), c.Still(m.FindDock(c.Dock), bay)
	}
	surfaces, err := look(false)
	if err != nil {
		return err
	}
	// A close that would be refused takes no claim.
	if err := e.CloseRefused(c.Dock, c.Bay); err != nil {
		return err
	}
	added := fmt.Errorf("a window of bay %s/%s changed while it was being closed", c.Dock, c.Bay)
	if err := e.withDock(c.Dock, func(m *manifest.Manifest) error {
		bay, err := namedBay(m, c.Dock, c.Bay, c.Item, c.Path)
		if err != nil {
			return err
		}
		if beingClosed(bay) {
			return manifest.ErrBayClosing
		}
		if surfacesOf(bay) != surfaces {
			return added
		}
		if c.Gone && !Interrupted(bay) {
			return fmt.Errorf("the worktree of bay %s/%s was not removed by cleanup", c.Dock, c.Bay)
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
		bay, err := namedBay(m, c.Dock, c.Bay, c.Item, c.Path)
		if err != nil {
			return err
		}
		if err := e.unchanged(c, m.FindDock(c.Dock), bay); err != nil {
			return err
		}
		panes, err := e.BayPanes(m.FindDock(c.Dock), bay)
		if err != nil {
			return err
		}
		if panes.Foreign != "" {
			return fmt.Errorf("%s is not shown to be the bay's", panes.Foreign)
		}
		// The checks take time: the claim and the windows are read last,
		// and the removal is recorded with them.
		return e.withDock(c.Dock, func(m *manifest.Manifest) error {
			bay, err := namedBay(m, c.Dock, c.Bay, c.Item, c.Path)
			if err != nil {
				return err
			}
			if !beingClosed(bay) || surfacesOf(bay) != surfaces {
				return added
			}
			bay.RemovingSince = time.Now().Unix()
			lastDock, last = *m.FindDock(c.Dock), *bay
			return nil
		})
	}
	own := func(windowID string) bool {
		panes, err := e.BayPanes(&lastDock, &last)
		return err == nil && panes.Windows[windowID]
	}
	// A bay of a closed item is not opened again, so undo-close passes it by.
	how := removal{confirm: confirm, gone: c.Gone, noUndo: true}
	if c.Approved != nil {
		how.agreed, how.losesFiles = true, c.Approved.LosesFiles
	}
	err = e.bayClose(c.Dock, c.Bay, false, how, own)
	if err != nil {
		_ = e.withDockMaybe(c.Dock, func(m *manifest.Manifest) (bool, error) {
			bay, findErr := namedBay(m, c.Dock, c.Bay, c.Item, c.Path)
			if findErr != nil || bay.ClosingSince == 0 {
				return false, nil
			}
			bay.ClosingSince = 0
			// The removal may have failed after the folder went.
			if !worktreeGone(bay.Path) {
				bay.RemovingSince = 0
			}
			return true, nil
		})
	}
	return err
}

// unchanged reports, as an error, that a bay's worktree is not what was
// checked or approved. It reads everything anew.
func (e *Engine) unchanged(c ItemClose, dock *manifest.Dock, bay *manifest.Bay) error {
	if c.Gone {
		return e.Removed(dock, bay)
	}
	if bay.Type != manifest.BayTypeWorktree || c.Path == "" {
		return nil
	}
	e.Git.ForgetRemote()
	if c.Approved != nil {
		now, err := e.LookAt(dock, bay)
		if err != nil {
			return err
		}
		if now.Content != c.Approved.Content {
			return errors.New("it has changed since you were asked; press x again")
		}
		return nil
	}
	now, err := e.Git.Head(c.Path)
	if err != nil {
		return err
	}
	if now != c.Head {
		return fmt.Errorf("new commits were made while it was being closed")
	}
	changes, err := e.Git.Changes(c.Path, "HEAD")
	if err != nil {
		return err
	}
	if len(changes.Names) > 0 {
		return fmt.Errorf("files were changed while it was being closed")
	}
	doing, err := e.Git.Doing(c.Path)
	if err != nil {
		return err
	}
	if doing != "" {
		return fmt.Errorf("a %s was begun while it was being closed", doing)
	}
	ignored, err := e.Ignored(dock, bay, false)
	if err != nil {
		return err
	}
	if ignored.Count > 0 {
		return fmt.Errorf("ignored files were added while it was being closed")
	}
	left, err := e.Git.LeftBehind(c.Path)
	if err != nil {
		return err
	}
	if len(left) > 0 {
		return fmt.Errorf("commits were left behind, or git's log was lost, while it was being closed")
	}
	return nil
}

// namedBay finds the bay that names item and has the given path. An older
// bay's id may have been given out twice, and the path tells the two apart as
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
	var refused *LossRefusal
	block := (*manifest.CloseBlock)(nil)
	if errors.As(cause, &refused) {
		block = refused.Block
	} else {
		block = e.CloseReason(dock, bay)
	}
	if block == nil || (refused == nil && block.Kind == manifest.BlockError) {
		block = &manifest.CloseBlock{Kind: manifest.BlockError, Detail: cause.Error()}
	}
	_ = e.SetCloseBlock(dockName, bayID, "", block)
}

// CloseReason says what stops an unforced close of a bay, or nil. Every such
// close asks it, except that of a closed item's bay, which has a stricter
// rule. It is what InspectClose finds, except that commits which are
// pushed, and a tree that a pushed branch holds, do not stop it. Commits
// count as pushed while the remote has them.
func (e *Engine) CloseReason(dock *manifest.Dock, bay *manifest.Bay) *manifest.CloseBlock {
	block := e.InspectClose(dock, bay)
	if block == nil || block.Kind == manifest.BlockError {
		return block
	}
	stays := *block
	if block.Files > 0 {
		_, blocking, err := e.CheckDirtyChanges(bay)
		if err != nil {
			return &manifest.CloseBlock{Kind: manifest.BlockError, Detail: err.Error()}
		}
		if !blocking {
			stays.Files = 0
		}
	}
	if !block.Unheld {
		stays.Commits = 0
	}
	if block.Kind = kindOf(&stays); block.Kind == "" {
		return nil
	}
	return block
}

// Losses says what closing a bay would lose, or "" when that is nothing.
// What could not be checked, or not within the limit, begins with
// "NOT CHECKED".
func (e *Engine) Losses(dockName, bayID string, limit time.Duration) string {
	done := make(chan string, 1)
	go func() {
		m, err := e.LoadManifest()
		if err != nil {
			done <- "NOT CHECKED (" + err.Error() + ")"
			return
		}
		dock := m.FindDock(dockName)
		if dock == nil || dock.FindBayByID(bayID) == nil {
			done <- "NOT CHECKED (the bay is not recorded)"
			return
		}
		block := e.CloseReason(dock, dock.FindBayByID(bayID))
		switch {
		case block == nil:
			done <- ""
		case block.Kind == manifest.BlockError:
			done <- "NOT CHECKED (" + block.Detail + ")"
		default:
			done <- strings.Join(block.Losses(), "; ")
		}
	}()
	select {
	case losses := <-done:
		return losses
	case <-time.After(limit):
		return "NOT CHECKED in time: it may hold work that is nowhere else"
	}
}

// LookWithin is LookAt for the bay that dockName and bayID name, within a
// time limit. What cannot be checked, or not within the limit, is an error.
func (e *Engine) LookWithin(dockName, bayID string, limit time.Duration) (Look, error) {
	type result struct {
		look Look
		err  error
	}
	done := make(chan result, 1)
	looking.Go(func() {
		m, err := e.LoadManifest()
		if err != nil {
			done <- result{err: err}
			return
		}
		dock := m.FindDock(dockName)
		if dock == nil || dock.FindBayByID(bayID) == nil {
			done <- result{err: errors.New("the bay is not recorded")}
			return
		}
		look, err := e.LookAt(dock, dock.FindBayByID(bayID))
		done <- result{look, err}
	})
	select {
	case r := <-done:
		return r.look, r.err
	case <-time.After(limit):
		return Look{}, fmt.Errorf("not in %s", limit)
	}
}

// looking counts the checks that LookWithin stopped waiting for.
var looking sync.WaitGroup

// Settle waits for the checks that LookWithin stopped waiting for.
func (e *Engine) Settle() { looking.Wait() }

// LossRefusal stops a close that would lose something.
type LossRefusal struct{ Block *manifest.CloseBlock }

func (r *LossRefusal) Error() string {
	if r.Block.Kind == manifest.BlockError {
		return "what closing it would lose could not be checked: " + r.Block.Detail
	}
	return "closing it would lose " + strings.Join(r.Block.Losses(), "; ") + " (--force closes it anyway)"
}

// itemMarked reports whether cleanup alone decides about a bay.
func (e *Engine) itemMarked(dockName, bayID string) (bool, error) {
	if e.ItemCleanup == nil {
		return false, nil
	}
	m, err := e.LoadManifest()
	if err != nil {
		return false, err
	}
	dock := m.FindDock(dockName)
	if dock == nil {
		return false, nil
	}
	bay := dock.FindBayByID(bayID)
	if bay == nil || bay.Item == "" {
		return false, nil
	}
	return e.ItemCleanup(bay.Item)
}
