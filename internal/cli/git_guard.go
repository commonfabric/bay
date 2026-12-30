package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/commonfabric/bay/internal/config"
	"github.com/commonfabric/bay/internal/git"
	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/monitor"
)

// AccountsGitError is the refusal of a change to git in a folder that the
// account's own record has as a bay's or a dock's, by a command that runs
// with another HOME.
type AccountsGitError struct {
	Path    string // the folder
	Account string // the account's data folder
}

func (err *AccountsGitError) Error() string {
	return fmt.Sprintf("%s is a bay or a dock of %s, and HOME is not this account's home directory, "+
		"so git is not changed there; use a clone of the repository with this HOME", err.Path, err.Account)
}

// gitGuard refuses changes to git in the folders of the account's own bays
// and docks, for a command with another HOME. A copy of the account's
// record names those folders.
type gitGuard struct {
	// account returns the account's data folder, or "" when HOME is the
	// account's.
	account func() string

	mu   sync.Mutex
	read time.Time // when paths was read
	// paths has the folders of the account's bays and docks, with links
	// followed.
	paths map[string]bool
}

// accountFolder is a var so that tests do not read the record of the person
// who runs them.
var accountFolder = monitor.AccountFolderElsewhere

func newGitGuard() *gitGuard { return &gitGuard{account: accountFolder} }

// check returns an AccountsGitError when one of paths is the folder of a bay
// or a dock of the account's. Another error means that the account's record
// cannot be read.
func (g *gitGuard) check(paths ...string) error {
	account := g.account()
	if account == "" {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.paths == nil || time.Since(g.read) >= guardHolds {
		found, err := foldersOf(account)
		if err != nil {
			g.paths = nil
			return fmt.Errorf("git is not changed while the account's bays are not known: %w", err)
		}
		g.paths, g.read = found, time.Now()
	}
	for _, path := range paths {
		if path != "" && g.paths[followed(path)] {
			return &AccountsGitError{Path: path, Account: account}
		}
	}
	return nil
}

// foldersOf returns the folders of the bays and docks recorded in the data
// folder dir, with links followed. A folder without a record has none.
func foldersOf(dir string) (map[string]bool, error) {
	path := filepath.Join(dir, filepath.Base(bayPaths().ManifestFile))
	found := map[string]bool{}
	if !manifest.HasRecord(path) {
		if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
			return found, nil
		}
	}
	m, err := manifest.Load(path)
	if err != nil {
		return nil, err
	}
	for i := range m.Docks {
		if p := m.Docks[i].Path; p != "" {
			found[followed(accountPath(dir, p))] = true
		}
		for j := range m.Docks[i].Bays {
			if p := m.Docks[i].Bays[j].Path; p != "" {
				found[followed(accountPath(dir, p))] = true
			}
		}
	}
	return found, nil
}

// accountPath expands a leading ~ of a path in the record of the account's
// data folder dir, which is .local/share/bay in the account's home.
func accountPath(dir, path string) string {
	if path == "~" || (len(path) > 1 && path[:2] == "~/") {
		return filepath.Join(dir, "..", "..", "..", path[1:])
	}
	return path
}

// followed is path, absolute and with its links followed. Of a path that
// does not exist, the links of the part that does are followed.
func followed(path string) string {
	path = config.ExpandPath(path)
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	rest := ""
	for at := path; ; at = filepath.Dir(at) {
		if real, err := filepath.EvalSymlinks(at); err == nil {
			return filepath.Join(real, rest)
		}
		if at == filepath.Dir(at) {
			return path
		}
		rest = filepath.Join(filepath.Base(at), rest)
	}
}

// guardedGit is a git whose methods that change a repository or a worktree
// first ask the guard.
type guardedGit struct {
	git.Interface
	guard *gitGuard
}

func (g guardedGit) CreateWorktree(repoPath, worktreePath, branch string) error {
	if err := g.guard.check(repoPath, worktreePath); err != nil {
		return err
	}
	return g.Interface.CreateWorktree(repoPath, worktreePath, branch)
}

func (g guardedGit) RemoveWorktree(repoPath, worktreePath string, force bool) error {
	if err := g.guard.check(repoPath, worktreePath); err != nil {
		return err
	}
	return g.Interface.RemoveWorktree(repoPath, worktreePath, force)
}

func (g guardedGit) SaveWorktree(repoPath, path, name string) (string, error) {
	if err := g.guard.check(repoPath, path); err != nil {
		return "", err
	}
	return g.Interface.SaveWorktree(repoPath, path, name)
}

func (g guardedGit) RestoreWorktree(repoPath, path, ref, branch string) (git.Restored, error) {
	if err := g.guard.check(repoPath, path); err != nil {
		return git.Restored{}, err
	}
	return g.Interface.RestoreWorktree(repoPath, path, ref, branch)
}

func (g guardedGit) CheckoutDetach(path, ref string) error {
	if err := g.guard.check(path); err != nil {
		return err
	}
	return g.Interface.CheckoutDetach(path, ref)
}

func (g guardedGit) DiscardWorktreeChanges(path string) error {
	if err := g.guard.check(path); err != nil {
		return err
	}
	return g.Interface.DiscardWorktreeChanges(path)
}

func (g guardedGit) CreateBranch(path, branchName string) error {
	if err := g.guard.check(path); err != nil {
		return err
	}
	return g.Interface.CreateBranch(path, branchName)
}

func (g guardedGit) DeleteBranch(repoPath, branchName string) error {
	if err := g.guard.check(repoPath); err != nil {
		return err
	}
	return g.Interface.DeleteBranch(repoPath, branchName)
}

func (g guardedGit) Fetch(path string) error {
	if err := g.guard.check(path); err != nil {
		return err
	}
	return g.Interface.Fetch(path)
}

func (g guardedGit) FetchOrigin(path string) error {
	if err := g.guard.check(path); err != nil {
		return err
	}
	return g.Interface.FetchOrigin(path)
}
