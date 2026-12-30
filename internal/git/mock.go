package git

import (
	"fmt"
	"os"
	"strings"
	"sync"
)

// Call records a single method invocation on the mock.
type Call struct {
	Method string
	Args   []string
}

// repoState holds the simulated state for a single repository path.
type repoState struct {
	topLevel         []string
	topLevelErr      error
	notGitRepo       bool // inverted so the zero value keeps the "is a repo" default
	dirty            bool
	unpushed         bool
	branch           string
	defaultBranch    string
	unmerged         int
	dirtyFiles       int
	head             string
	ignoredFiles     Ignored
	logState         string
	notHeld          bool
	doing            string
	otherBranch      string
	heldErr          error
	ignoredErr       error
	submodules       []string
	submoduleState   string
	submoduleErr     error
	otherBase        bool
	remoteGone       bool
	prStates         map[string]string
	fetchErr         error
	checkErr         error
	prErr            error
	ignored          map[string]bool
	worktrees        map[string]bool
	prs              map[string]string // branch → PR number
	recoverableRef   string            // non-empty when dirty tree matches a durable ref
	mergedPRs        map[string]bool   // PR number → local HEAD is contained in merged PR
	mergedPRErr      error             // what LocalHeadInMergedPR fails with
	prHeads          map[string]string // PR number → its head commit
	merged           map[string]bool   // branch → merged
	branchExists     map[string]bool   // branch → exists (local or remote)
	deleteBranchErr  bool              // when true, DeleteBranch returns an error
	repoRoot         string
	unlandedBranches map[string]bool
	leftBehind       []string
	leftErr          error
	worktreeListed   bool
	listErr          error
	// excludeMatches[excludeFile] → {tracked, untracked}. Set via
	// SetExcludeMatches for tests exercising .worktreeinclude expansion.
	excludeMatches map[string]excludeMatch
}

type excludeMatch struct {
	tracked   []string
	untracked []string
}

// Mock is a test double for Interface that tracks calls and stores state.
//
// Concurrency contract: read-side methods (PRForBranch, IsMergedIntoDefault,
// CurrentBranch, etc.) and the call recorder are safe for concurrent use —
// the engine's parallel sync paths call them from multiple goroutines.
//
// Setter methods (SetPR, SetMerged, SetBranch, etc.) and the inner repoState
// maps they touch are NOT lock-protected beyond the *repoState lookup. All
// test setup using setters must complete before any concurrent reads begin.
// In practice this means: configure the mock fully, then call the engine
// method under test. A test that changes the mock while another goroutine
// is already using it makes the change through Change.
type Mock struct {
	mu            sync.Mutex
	saveError     error
	calls         []Call
	repos         map[string]*repoState
	globalDirty   *bool
	globalIgnored *bool
}

// NewMock creates a new Mock with empty state.
func NewMock() *Mock {
	return &Mock{
		repos: make(map[string]*repoState),
	}
}

func (m *Mock) repo(path string) *repoState {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.repos[path]
	if !ok {
		r = &repoState{
			ignored:        make(map[string]bool),
			worktrees:      make(map[string]bool),
			prs:            make(map[string]string),
			mergedPRs:      make(map[string]bool),
			merged:         make(map[string]bool),
			branchExists:   make(map[string]bool),
			excludeMatches: make(map[string]excludeMatch),
		}
		m.repos[path] = r
	}
	return r
}

// Change runs set, which calls setters, so that every call to the mock that
// starts after Change returns sees what set changed, from any goroutine.
// Each call takes the mock's lock before reading its state; Change takes it
// after set has written.
func (m *Mock) Change(set func()) {
	set()
	m.mu.Lock()
	defer m.mu.Unlock()
}

func (m *Mock) record(method string, args ...string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls = append(m.calls, Call{Method: method, Args: args})
}

// Calls returns all recorded calls for the given method name.
func (m *Mock) Calls(method string) []Call {
	m.mu.Lock()
	defer m.mu.Unlock()
	var result []Call
	for _, c := range m.calls {
		if c.Method == method {
			result = append(result, c)
		}
	}
	return result
}

// --- Configuration helpers ---

// SetDefaultBranch configures the default branch for a repo.
func (m *Mock) SetDefaultBranch(repoPath, branch string) {
	m.repo(repoPath).defaultBranch = branch
}

// SetDirty configures whether a repo has uncommitted changes.
func (m *Mock) SetDirty(path string, dirty bool) {
	m.repo(path).dirty = dirty
}

// SetUnmerged configures how many commits are not on the default branch.
func (m *Mock) SetUnmerged(path string, n int) { m.repo(path).unmerged = n }

// SetDirtyFiles configures how many files have uncommitted changes, which
// also makes the worktree dirty when there are any.
func (m *Mock) SetDirtyFiles(path string, n int) {
	m.repo(path).dirtyFiles = n
	m.repo(path).dirty = n > 0
}

// SetHead configures the commit HEAD names.
func (m *Mock) SetHead(path, head string) { m.repo(path).head = head }

// SetPRState configures a PR's state.
func (m *Mock) SetPRState(path, pr, state string) {
	r := m.repo(path)
	if r.prStates == nil {
		r.prStates = map[string]string{}
	}
	r.prStates[pr] = state
}

// SetFetchErr makes Fetch fail.
func (m *Mock) SetFetchErr(path string, err error) { m.repo(path).fetchErr = err }

// SetCheckErr makes UnmergedCommits fail.
func (m *Mock) SetCheckErr(path string, err error) { m.repo(path).checkErr = err }

// SetPRErr makes PRForBranch fail.
func (m *Mock) SetPRErr(path string, err error) { m.repo(path).prErr = err }

// SetUnpushed configures whether a repo has unpushed commits.
func (m *Mock) SetUnpushed(path string, unpushed bool) {
	m.repo(path).unpushed = unpushed
}

// SetWorktreeMatchesRecoverableRef configures whether the repo's current
// working tree exactly matches a durable, recoverable ref.
func (m *Mock) SetWorktreeMatchesRecoverableRef(path, ref string) {
	m.repo(path).recoverableRef = ref
}

// SetBranch configures the current branch for a repo.
func (m *Mock) SetBranch(path, branch string) {
	m.repo(path).branch = branch
}

// AddIgnored marks a filename as gitignored in the repo.
func (m *Mock) AddIgnored(repoPath, filename string) {
	m.repo(repoPath).ignored[filename] = true
}

// SetExcludeMatches configures the tracked/untracked files that
// ExpandExcludes should return for a given excludeFile under repoPath.
func (m *Mock) SetExcludeMatches(repoPath, excludeFile string, tracked, untracked []string) {
	m.repo(repoPath).excludeMatches[excludeFile] = excludeMatch{tracked: tracked, untracked: untracked}
}

// HasWorktree reports whether a worktree is currently tracked.
func (m *Mock) HasWorktree(repoPath, worktreePath string) bool {
	return m.repo(repoPath).worktrees[worktreePath]
}

// SetGlobalDirty sets dirty state for all repos (convenience for tests).
func (m *Mock) SetGlobalDirty(dirty bool) {
	m.globalDirty = &dirty
}

// SetGlobalIgnored sets ignored state for all repos/files (convenience for tests).
func (m *Mock) SetGlobalIgnored(ignored bool) {
	m.globalIgnored = &ignored
}

// CreatedWorktrees returns all CreateWorktree calls.
func (m *Mock) CreatedWorktrees() []Call {
	return m.Calls("CreateWorktree")
}

// RemovedWorktrees returns all RemoveWorktree calls.
func (m *Mock) RemovedWorktrees() []Call {
	return m.Calls("RemoveWorktree")
}

// DeletedBranches returns all DeleteBranch calls.
func (m *Mock) DeletedBranches() []Call {
	return m.Calls("DeleteBranch")
}

// --- Interface implementation ---

func (m *Mock) Clone(url, destPath string) error {
	m.record("Clone", url, destPath)
	return nil
}

func (m *Mock) IsGitRepo(path string) bool {
	m.record("IsGitRepo", path)
	return !m.repo(path).notGitRepo // defaults to yes
}

// SetIsGitRepo sets whether path reports as a git repository (default true).
func (m *Mock) SetIsGitRepo(path string, isRepo bool) {
	m.repo(path).notGitRepo = !isRepo
}

func (m *Mock) RepoRoot(path string) (string, error) {
	m.record("RepoRoot", path)
	r := m.repo(path)
	if r.repoRoot != "" {
		return r.repoRoot, nil
	}
	return "", fmt.Errorf("not a git repository: %s", path)
}

// SetRepoRoot configures the repo root for a path.
func (m *Mock) SetRepoRoot(path, root string) {
	m.repo(path).repoRoot = root
}

func (m *Mock) CreateWorktree(repoPath, worktreePath, branch string) error {
	m.record("CreateWorktree", repoPath, worktreePath, branch)
	r := m.repo(repoPath)
	if r.worktrees[worktreePath] {
		return fmt.Errorf("worktree %q already exists", worktreePath)
	}
	r.worktrees[worktreePath] = true
	// When an existing branch is specified, simulate checking it out.
	if branch != "" {
		m.repo(worktreePath).branch = branch
	}
	return nil
}

func (m *Mock) CheckoutDetach(path, ref string) error {
	m.record("CheckoutDetach", path, ref)
	m.repo(path).branch = "" // detached HEAD
	return nil
}

func (m *Mock) RemoveWorktree(repoPath, worktreePath string, force bool) error {
	m.record("RemoveWorktree", repoPath, worktreePath, fmt.Sprintf("%t", force))
	r := m.repo(repoPath)
	if !r.worktrees[worktreePath] && !force {
		return fmt.Errorf("worktree %q not found", worktreePath)
	}
	delete(r.worktrees, worktreePath)
	return nil
}

// SetSaveError sets the error that SaveWorktree returns.
func (m *Mock) SetSaveError(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.saveError = err
}

func (m *Mock) SaveWorktree(repoPath, path, name string) (string, error) {
	m.record("SaveWorktree", repoPath, path, name)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.saveError != nil {
		return "", m.saveError
	}
	return SavedRefs + name + "-1", nil
}

func (m *Mock) RestoreWorktree(repoPath, path, ref, branch string) (Restored, error) {
	m.record("RestoreWorktree", repoPath, path, ref, branch)
	return Restored{OnBranch: branch != ""}, os.MkdirAll(path, 0o755)
}

func (m *Mock) IsDirty(path string) (bool, error) {
	m.record("IsDirty", path)
	if m.globalDirty != nil {
		return *m.globalDirty, nil
	}
	return m.repo(path).dirty, nil
}

func (m *Mock) WorktreeMatchesRecoverableRef(path string) (bool, string, error) {
	m.record("WorktreeMatchesRecoverableRef", path)
	ref := m.repo(path).recoverableRef
	return ref != "", ref, nil
}

func (m *Mock) DiscardWorktreeChanges(path string) error {
	m.record("DiscardWorktreeChanges", path)
	m.repo(path).dirty = false
	return nil
}

func (m *Mock) HasUnpushedCommits(path string) (bool, error) {
	m.record("HasUnpushedCommits", path)
	return m.repo(path).unpushed, nil
}

func (m *Mock) UnmergedCommits(path string) (int, error) {
	m.record("UnmergedCommits", path)
	if m.repo(path).unpushed && m.repo(path).unmerged == 0 {
		return 1, m.repo(path).checkErr
	}
	return m.repo(path).unmerged, m.repo(path).checkErr
}

func (m *Mock) StatusCount(path string) (int, error) {
	m.record("StatusCount", path)
	return m.repo(path).dirtyFiles, nil
}

func (m *Mock) Changes(path, rev string) (Changes, error) {
	m.record("Changes", path, rev)
	repo := m.repo(path)
	n := repo.dirtyFiles
	dirty := repo.dirty
	if m.globalDirty != nil {
		dirty = *m.globalDirty
	}
	if dirty {
		n = max(n, 1)
	}
	found := Changes{Content: repo.head}
	for i := range n {
		found.Names = append(found.Names, fmt.Sprintf("file%d", i+1))
	}
	return found, repo.checkErr
}

func (m *Mock) Head(path string) (string, error) {
	m.record("Head", path)
	return m.repo(path).head, nil
}

func (m *Mock) IgnoredFiles(path string, except Except) (Ignored, error) {
	m.record("IgnoredFiles", append([]string{path}, except.Patterns...)...)
	return m.repo(path).ignoredFiles, m.repo(path).ignoredErr
}

// SetIgnoredFiles configures what IgnoredFiles finds.
func (m *Mock) SetIgnoredFiles(path string, found Ignored, err error) {
	m.repo(path).ignoredFiles, m.repo(path).ignoredErr = found, err
}

func (m *Mock) LeftBehind(path string) ([]string, error) {
	m.record("LeftBehind", path)
	return m.repo(path).leftBehind, m.repo(path).leftErr
}

func (m *Mock) Submodules(path string) ([]string, string, error) {
	m.record("Submodules", path)
	r := m.repo(path)
	return r.submodules, strings.Join(r.submodules, ",") + r.submoduleState, r.submoduleErr
}

// SetSubmodules configures what Submodules finds.
func (m *Mock) SetSubmodules(path string, names []string, state string, err error) {
	r := m.repo(path)
	r.submodules, r.submoduleState, r.submoduleErr = names, state, err
}

func (m *Mock) LogState(path string) (string, error) {
	m.record("LogState", path)
	return m.repo(path).logState, nil
}

// SetLogState configures what LogState names.
func (m *Mock) SetLogState(path, state string) { m.repo(path).logState = state }

func (m *Mock) ForgetRemote() { m.record("ForgetRemote", "") }

func (m *Mock) LocalBranchExists(path, branch string) (bool, error) {
	m.record("LocalBranchExists", path, branch)
	return m.repo(path).otherBranch == branch && branch != "", nil
}

// SetOtherBranch names a local branch that exists and is not checked out.
func (m *Mock) SetOtherBranch(path, branch string) { m.repo(path).otherBranch = branch }

func (m *Mock) Doing(path string) (string, error) {
	m.record("Doing", path)
	return m.repo(path).doing, nil
}

// SetDoing configures what Doing names.
func (m *Mock) SetDoing(path, what string) { m.repo(path).doing = what }

func (m *Mock) Held(path, rev string) (bool, error) {
	m.record("Held", path, rev)
	return !m.repo(path).notHeld && !(rev == "HEAD" && m.repo(path).unpushed), m.repo(path).heldErr
}

// SetHeld configures what Held reports, which is true at first.
func (m *Mock) SetHeld(path string, held bool, err error) {
	m.repo(path).notHeld, m.repo(path).heldErr = !held, err
}

// SetLeftBehind configures what LeftBehind finds.
func (m *Mock) SetLeftBehind(path string, left []string, err error) {
	m.repo(path).leftBehind, m.repo(path).leftErr = left, err
}

func (m *Mock) WorktreeListed(repoPath, path string) (bool, error) {
	m.record("WorktreeListed", repoPath, path)
	return m.repo(repoPath).worktreeListed, m.repo(repoPath).listErr
}

// SetWorktreeListed configures what WorktreeListed finds.
func (m *Mock) SetWorktreeListed(path string, listed bool, err error) {
	m.repo(path).worktreeListed, m.repo(path).listErr = listed, err
}

func (m *Mock) PRBaseIsDefault(path, pr string) (bool, error) {
	m.record("PRBaseIsDefault", path, pr)
	return !m.repo(path).otherBase, nil
}

// SetPRBaseOther makes PRs at path be against another branch than the default.
func (m *Mock) SetPRBaseOther(path string) { m.repo(path).otherBase = true }

func (m *Mock) RemoteHasHead(path string) (bool, error) {
	m.record("RemoteHasHead", path)
	return !m.repo(path).remoteGone, nil
}

// SetRemoteGone makes the remote no longer have the branch checked out.
func (m *Mock) SetRemoteGone(path string) { m.repo(path).remoteGone = true }

func (m *Mock) PRState(path, pr string) (string, error) {
	m.record("PRState", path, pr)
	if state := m.repo(path).prStates[pr]; state != "" {
		return state, nil
	}
	return "", fmt.Errorf("mock: no state for PR %s", pr)
}

// SetBranchUnlanded configures a branch to hold commits that are nowhere
// else. SetUnpushed on the path does the same for every branch.
func (m *Mock) SetBranchUnlanded(path, branch string) {
	r := m.repo(path)
	if r.unlandedBranches == nil {
		r.unlandedBranches = map[string]bool{}
	}
	r.unlandedBranches[branch] = true
}

func (m *Mock) BranchLanded(path, branch string) (bool, error) {
	m.record("BranchLanded", path, branch)
	r := m.repo(path)
	return !r.unpushed && !r.unlandedBranches[branch], nil
}

func (m *Mock) BranchIsHead(path, branch string) (bool, error) {
	m.record("BranchIsHead", path, branch)
	return !m.repo(path).unlandedBranches[branch], nil
}

func (m *Mock) LocalHeadInMergedPR(path string, pr string) (bool, error) {
	m.record("LocalHeadInMergedPR", path, pr)
	r := m.repo(path)
	if r.mergedPRErr != nil {
		return false, r.mergedPRErr
	}
	if head, ok := r.prHeads[pr]; ok {
		return r.prStates[pr] == "MERGED" && r.head == head, nil
	}
	return r.mergedPRs[pr], nil
}

// SetTopLevelNames sets what TopLevelNames returns for the repository.
func (m *Mock) SetTopLevelNames(repoPath string, names []string, err error) {
	r := m.repo(repoPath)
	r.topLevel, r.topLevelErr = names, err
}

func (m *Mock) TopLevelNames(repoPath string) ([]string, error) {
	m.record("TopLevelNames", repoPath)
	r := m.repo(repoPath)
	return r.topLevel, r.topLevelErr
}

func (m *Mock) CurrentBranch(path string) (string, error) {
	m.record("CurrentBranch", path)
	return m.repo(path).branch, nil
}

func (m *Mock) IsIgnored(repoPath, filename string) (bool, error) {
	m.record("IsIgnored", repoPath, filename)
	if m.globalIgnored != nil {
		return *m.globalIgnored, nil
	}
	return m.repo(repoPath).ignored[filename], nil
}

func (m *Mock) ExpandExcludes(repoPath, excludeFile string) ([]string, []string, error) {
	m.record("ExpandExcludes", repoPath, excludeFile)
	em := m.repo(repoPath).excludeMatches[excludeFile]
	return em.tracked, em.untracked, nil
}

func (m *Mock) BranchExists(repoPath, branchName string) (bool, error) {
	m.record("BranchExists", repoPath, branchName)
	return m.repo(repoPath).branchExists[branchName], nil
}

// SetBranchExists configures whether a branch exists in a repo.
func (m *Mock) SetBranchExists(repoPath, branchName string, exists bool) {
	m.repo(repoPath).branchExists[branchName] = exists
}

func (m *Mock) CreateBranch(path, branchName string) error {
	m.record("CreateBranch", path, branchName)
	m.repo(path).branch = branchName
	return nil
}

func (m *Mock) DeleteBranch(repoPath, branchName string) error {
	m.record("DeleteBranch", repoPath, branchName)
	if m.repo(repoPath).deleteBranchErr {
		return fmt.Errorf("mock: delete branch %q failed", branchName)
	}
	return nil
}

// SetDeleteBranchErr configures DeleteBranch to fail for a repo.
func (m *Mock) SetDeleteBranchErr(repoPath string, fail bool) {
	m.repo(repoPath).deleteBranchErr = fail
}

func (m *Mock) PRForBranch(path, branch string) (string, error) {
	m.record("PRForBranch", path, branch)
	if err := m.repo(path).prErr; err != nil {
		return "", err
	}
	pr := m.repo(path).prs[branch]
	return pr, nil
}

// SetPR configures the PR number for a branch in a repo.
func (m *Mock) SetPR(path, branch, pr string) {
	m.repo(path).prs[branch] = pr
}

// SetLocalHeadInMergedPR configures whether the current HEAD is contained in
// the merged PR head for a repo path.
func (m *Mock) SetLocalHeadInMergedPR(path, pr string, landed bool) {
	m.repo(path).mergedPRs[pr] = landed
}

// SetPRHead configures a PR's head commit. LocalHeadInMergedPR then
// reports whether the PR's state is MERGED and HEAD is that commit.
func (m *Mock) SetPRHead(path, pr, head string) {
	r := m.repo(path)
	if r.prHeads == nil {
		r.prHeads = map[string]string{}
	}
	r.prHeads[pr] = head
}

// SetLocalHeadInMergedPRErr makes LocalHeadInMergedPR fail, as it does
// when GitHub cannot be asked.
func (m *Mock) SetLocalHeadInMergedPRErr(path string, err error) {
	m.repo(path).mergedPRErr = err
}

func (m *Mock) Fetch(path string) error {
	m.record("Fetch", path)
	return m.repo(path).fetchErr
}

func (m *Mock) FetchOrigin(path string) error {
	m.record("FetchOrigin", path)
	return m.repo(path).fetchErr
}

func (m *Mock) IsMergedIntoDefault(path, branch string) (bool, error) {
	m.record("IsMergedIntoDefault", path, branch)
	return m.repo(path).merged[branch], nil
}

// SetMerged configures whether a branch is merged in a repo.
func (m *Mock) SetMerged(path, branch string, merged bool) {
	m.repo(path).merged[branch] = merged
}

func (m *Mock) DefaultBranch(repoPath string) (string, error) {
	m.record("DefaultBranch", repoPath)
	r := m.repo(repoPath)
	if r.defaultBranch != "" {
		return r.defaultBranch, nil
	}
	return "main", nil
}
