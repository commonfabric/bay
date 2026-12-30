// Package git provides an interface for git operations that bay needs.
package git

// Interface defines git operations that bay needs.
type Interface interface {
	// Repo operations
	Clone(url string, destPath string) error
	IsGitRepo(path string) bool
	RepoRoot(path string) (string, error)
	// TopLevelNames lists the files and folders at the top of the
	// repository's tree, at HEAD.
	TopLevelNames(repoPath string) ([]string, error)

	// Worktree operations
	// CreateWorktree creates a git worktree. If branch is empty the
	// worktree is created in detached HEAD at the default branch. If
	// branch names an existing local or remote-tracking branch, the
	// worktree checks it out directly.
	CreateWorktree(repoPath, worktreePath, branch string) error
	RemoveWorktree(repoPath string, worktreePath string, force bool) error
	// SaveWorktree records the files of the worktree at path, the ones git
	// ignores apart, as a commit on top of its HEAD, and returns the ref that
	// keeps the commit for SavedFor. The ref is one of the repository
	// repoPath, whose worktree path is. name is part of the ref.
	SaveWorktree(repoPath, path, name string) (ref string, err error)
	// RestoreWorktree makes the worktree path again from ref, a ref that
	// SaveWorktree returned.
	RestoreWorktree(repoPath, path, ref, branch string) (Restored, error)
	// CheckoutDetach moves the worktree at path to a detached HEAD at ref
	// (e.g. "origin/main"). It targets the ref directly, never a local
	// branch, so it can return a worktree to a clean base without
	// colliding with the default branch the dock root already holds.
	CheckoutDetach(path, ref string) error

	// State checks
	// IsDirty is for display: git status can be told to hide files.
	IsDirty(path string) (bool, error)
	// WorktreeMatchesRecoverableRef reports whether the current working tree
	// content exactly matches a commit reachable from a durable ref that bay
	// can recover later. Implementations must include non-ignored untracked
	// files and staged-only changes in the comparison.
	WorktreeMatchesRecoverableRef(path string) (matches bool, ref string, err error)
	// DiscardWorktreeChanges resets tracked files to HEAD and removes
	// non-ignored untracked files. Callers must perform safety checks first.
	DiscardWorktreeChanges(path string) error
	// HasUnpushedCommits reports whether closing the worktree would discard
	// committed work. The real implementation treats pushed remote branches
	// and patch-equivalent commits on the default branch as safe.
	HasUnpushedCommits(path string) (bool, error)
	// LocalHeadInMergedPR reports whether the current HEAD is included in the
	// head commit of a merged PR. It is used as an additional close-safety
	// signal for squash-merged multi-commit PRs, where patch comparison
	// against the default branch can be inconclusive.
	LocalHeadInMergedPR(path string, pr string) (bool, error)
	CurrentBranch(path string) (string, error)

	// Gitignore
	IsIgnored(repoPath string, filename string) (bool, error)
	// ExpandExcludes returns files in the repo that match the gitignore-format
	// patterns in excludeFile (path relative to repoPath). Tracked files in the
	// index are returned in `tracked`; untracked files on disk are returned in
	// `untracked`. Paths are repo-root-relative, forward-slash separated.
	ExpandExcludes(repoPath, excludeFile string) (tracked, untracked []string, err error)

	// Branch operations
	CreateBranch(path, branchName string) error
	DeleteBranch(repoPath, branchName string) error
	// BranchExists reports whether branchName exists as a local branch
	// or as a remote-tracking branch (origin/<branchName>).
	BranchExists(repoPath, branchName string) (bool, error)

	// PR detection
	PRForBranch(path, branch string) (string, error)

	// Merge detection
	Fetch(path string) error
	// FetchOrigin fetches from origin, whichever remote the current branch
	// of path tracks.
	FetchOrigin(path string) error
	IsMergedIntoDefault(path, branch string) (bool, error)

	// UnmergedCommits counts the commits of HEAD that are not on the
	// remote default branch, by history or as equal patches. Being pushed
	// to another branch does not count as merged.
	UnmergedCommits(path string) (int, error)
	// Changes compares a worktree with a commit. Whatever decides that a
	// removal loses no file asks it.
	Changes(path, rev string) (Changes, error)
	// StatusCount counts what git status lists. It is only a hint that
	// something changed: git status can be told to hide files.
	StatusCount(path string) (int, error)
	// Head returns the commit HEAD names.
	Head(path string) (string, error)
	// IgnoredFiles finds what git ignores in a worktree, apart from what
	// may be deleted.
	IgnoredFiles(path string, except Except) (Ignored, error)
	// LeftBehind names the commits and local branches that were checked out
	// at path, that HEAD is no longer on, and whose work is nowhere else.
	// It names NoLog when git has no log to tell from.
	LeftBehind(path string) ([]string, error)
	// Doing names an operation, such as a rebase, that git has begun at
	// path and not ended.
	Doing(path string) (string, error)
	// LogState names the content of the logs LeftBehind reads.
	LogState(path string) (string, error)
	// Submodules names the submodule repositories that removing the
	// worktree at path deletes, checked out or not, and names their state.
	Submodules(path string) (names []string, state string, err error)
	// ForgetRemote makes the next question to a remote ask it anew.
	ForgetRemote()
	// LocalBranchExists reports whether a local branch exists.
	LocalBranchExists(path, branch string) (bool, error)
	// Held reports whether every commit of rev is on a branch that the
	// remote has now, or on the default branch in other commits.
	Held(path, rev string) (bool, error)
	// WorktreeListed reports whether the repository still has a record of a
	// worktree at path, which may not exist.
	WorktreeListed(repoPath, path string) (bool, error)
	// PRBaseIsDefault reports whether a PR is against the default branch.
	PRBaseIsDefault(path, pr string) (bool, error)
	// RemoteHasHead asks the remote whether the branch checked out, or the
	// one it tracks, is there now and contains HEAD. A detached HEAD is not.
	RemoteHasHead(path string) (bool, error)
	// PRState returns a PR's state as gh reports it: OPEN, MERGED or CLOSED.
	PRState(path, pr string) (string, error)

	// BranchLanded reports whether every commit of a local branch is on a
	// remote branch, or is on the remote default branch as an equal patch.
	BranchLanded(path, branch string) (bool, error)

	// BranchIsHead reports whether a local branch names the commit that is
	// checked out at path.
	BranchIsHead(path, branch string) (bool, error)

	// Default branch
	DefaultBranch(repoPath string) (string, error)
}
