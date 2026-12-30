package cli

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/commonfabric/bay/internal/config"
	"github.com/commonfabric/bay/internal/engine"
	"github.com/commonfabric/bay/internal/git"
	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/manifest/manifesttest"
	"github.com/commonfabric/bay/internal/panes"
	"github.com/commonfabric/bay/internal/tmux"
)

// accountRecord makes the data folder of an account whose dock "work" has
// the repository repo and a bay "b1" in the worktree tree.
func accountRecord(t *testing.T) (dir, repo, tree string) {
	t.Helper()
	home := t.TempDir()
	dir = filepath.Join(home, ".local", "share", "bay")
	repo, tree = filepath.Join(home, "repo"), filepath.Join(home, "tree")
	for _, d := range []string{dir, repo, tree} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	mf := manifest.New()
	mf.Docks = []manifest.Dock{{Name: "work", Path: "~/repo", Bays: []manifest.Bay{
		{ID: "b1", Name: "first", Type: manifest.BayTypeWorktree, Path: tree,
			Worktree: &manifest.WorktreeAttrs{Branch: "topic"}, Surfaces: []manifest.Surface{}},
	}}}
	if err := manifesttest.Save(filepath.Join(dir, "manifest.json"), mf); err != nil {
		t.Fatal(err)
	}
	return dir, repo, tree
}

func guardFor(account string) *gitGuard {
	return &gitGuard{account: func() string { return account }}
}

func TestGitGuard(t *testing.T) {
	dir, repo, tree := accountRecord(t)
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(filepath.Dir(tree), link); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name, path string
		want       bool
	}{
		{"the worktree", tree, true},
		{"the repository", repo, true},
		{"the worktree by a link", filepath.Join(link, "tree"), true},
		{"another folder", t.TempDir(), false},
		{"a folder that is not there", filepath.Join(link, "new"), false},
		{"no path", "", false},
	} {
		err := guardFor(dir).check(tt.path)
		if errors.As(err, new(*AccountsGitError)) != tt.want || (!tt.want && err != nil) {
			t.Errorf("%s: %v, want refused %v", tt.name, err, tt.want)
		}
	}
	if err := guardFor("").check(tree); err != nil {
		t.Errorf("with the account's HOME: %v", err)
	}
	if err := guardFor(t.TempDir()).check(tree); err != nil {
		t.Errorf("an account without a record: %v", err)
	}
	// The worktree of a bay stays the account's when its folder is gone.
	if err := os.Remove(tree); err != nil {
		t.Fatal(err)
	}
	if err := guardFor(dir).check(filepath.Join(link, "tree")); !errors.As(err, new(*AccountsGitError)) {
		t.Errorf("a worktree whose folder is gone: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := guardFor(dir).check(t.TempDir()); err == nil {
		t.Error("a record that cannot be read: not refused")
	}
}

// onlyReads are the methods of git.Interface that change no repository or
// worktree that exists.
var onlyReads = map[string]bool{
	"Clone": true, "IsGitRepo": true, "RepoRoot": true, "TopLevelNames": true, "IsDirty": true, "WorktreeMatchesRecoverableRef": true,
	"HasUnpushedCommits": true, "LocalHeadInMergedPR": true, "CurrentBranch": true, "IsIgnored": true,
	"ExpandExcludes": true, "BranchExists": true, "PRForBranch": true, "IsMergedIntoDefault": true,
	"UnmergedCommits": true, "Changes": true, "StatusCount": true, "Head": true, "IgnoredFiles": true,
	"LeftBehind": true, "Doing": true, "LogState": true, "Submodules": true, "ForgetRemote": true,
	"LocalBranchExists": true, "Held": true, "WorktreeListed": true, "PRBaseIsDefault": true,
	"RemoteHasHead": true, "PRState": true, "BranchLanded": true, "BranchIsHead": true, "DefaultBranch": true,
}

// TestGuardedGit_RefusesEveryChange calls every method that is not in
// onlyReads, so that a new method must be guarded or named there.
func TestGuardedGit_RefusesEveryChange(t *testing.T) {
	dir, _, tree := accountRecord(t)
	guarded := reflect.ValueOf(guardedGit{Interface: git.NewMock(), guard: guardFor(dir)})
	methods := reflect.TypeFor[git.Interface]()
	for i := range methods.NumMethod() {
		name := methods.Method(i).Name
		if onlyReads[name] {
			continue
		}
		method := guarded.MethodByName(name)
		var args []reflect.Value
		for j := range method.Type().NumIn() {
			if in := method.Type().In(j); in.Kind() == reflect.String {
				args = append(args, reflect.ValueOf(tree))
			} else {
				args = append(args, reflect.Zero(in))
			}
		}
		results := method.Call(args)
		if err, _ := results[len(results)-1].Interface().(error); !errors.As(err, new(*AccountsGitError)) {
			t.Errorf("%s = %v, want an AccountsGitError", name, err)
		}
	}
}

// TestEngine_LeavesTheAccountsWorktrees closes and tidies a bay by a copy
// of the account's record, where no tmux server runs.
func TestEngine_LeavesTheAccountsWorktrees(t *testing.T) {
	account, repo, tree := accountRecord(t)
	dir := t.TempDir()
	mf, err := manifest.Load(filepath.Join(account, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	mf.Docks[0].Path = repo
	path := filepath.Join(dir, "manifest.json")
	if err := manifesttest.Save(path, mf); err != nil {
		t.Fatal(err)
	}
	mock := git.NewMock()
	mock.SetBranch(tree, "topic")
	guarded := guardedGit{Interface: mock, guard: guardFor(account)}
	eng := engine.New(config.DefaultConfig(), "", path, filepath.Join(dir, "archive.json"), panes.Tmux(tmux.NewMock()), guarded)
	eng.MayChangeGit = guarded.guard.check
	refused := func(what string, err error) {
		t.Helper()
		if !errors.As(err, new(*AccountsGitError)) {
			t.Errorf("%s = %v, want an AccountsGitError", what, err)
		}
	}
	_, err = eng.BayTidy("work", "b1")
	refused("BayTidy", err)
	refused("BayClose", eng.BayClose("work", "b1", true))
	_, err = eng.BayNew(engine.BayNewOptions{Dock: "work", Shell: true})
	refused("BayNew", err)
	for _, method := range []string{"SaveWorktree", "RemoveWorktree", "DeleteBranch", "CheckoutDetach", "CreateWorktree", "Fetch"} {
		if calls := mock.Calls(method); len(calls) > 0 {
			t.Errorf("%s was called: %v", method, calls)
		}
	}
	m, err := eng.LoadManifest()
	if err != nil {
		t.Fatal(err)
	}
	if bay := m.FindDock("work").FindBayByID("b1"); bay == nil || bay.RemovingSince != 0 {
		t.Errorf("the record's bay is now %+v", bay)
	}
}
