package headless

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func testGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(withoutRepositoryEnv(os.Environ()), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_SYSTEM="+os.DevNull,
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.invalid", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.invalid")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %s: %v", args, out, err)
	}
	return strings.TrimSpace(string(out))
}

func TestProgramEnvDropsRepositoryVariablesOnlyForImplement(t *testing.T) {
	dropped := []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_OBJECT_DIRECTORY", "GIT_COMMON_DIR"}
	kept := []string{"GIT_CONFIG_COUNT", "GIT_CONFIG_KEY_0", "GIT_CONFIG_VALUE_0", "GIT_AUTHOR_NAME"}
	for _, name := range append(slices.Clone(dropped), kept...) {
		t.Setenv(name, "x")
	}
	has := func(env []string, name string) bool { return slices.Contains(env, name+"=x") }
	implement, review := programEnv(Implement), programEnv(Review)
	for _, name := range dropped {
		if has(implement, name) {
			t.Errorf("implement environment keeps %s", name)
		}
		if !has(review, name) {
			t.Errorf("review environment dropped %s", name)
		}
	}
	for _, name := range kept {
		if !has(implement, name) || !has(review, name) {
			t.Errorf("an environment dropped %s", name)
		}
	}
}

func TestCommitsListsTheFirstCommitOfAnUnbornBranch(t *testing.T) {
	repo := t.TempDir()
	testGit(t, repo, "init", "-q", "--template=")
	testGit(t, repo, "commit", "-q", "--allow-empty", "-m", "first")
	r := Record{Worktree: repo, HeadBefore: "", HeadAfter: testGit(t, repo, "rev-parse", "HEAD")}
	commits, err := r.Commits()
	if err != nil || !strings.HasSuffix(commits, " first") {
		t.Fatalf("commits = %q, %v", commits, err)
	}
}

func TestImplementRootsIncludeReftableWhenPresent(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "repo")
	testGit(t, filepath.Dir(repo), "init", "-q", "--template=", repo)
	testGit(t, repo, "commit", "-q", "--allow-empty", "-m", "base")
	worktree := filepath.Join(filepath.Dir(repo), "wt")
	testGit(t, repo, "worktree", "add", "-q", "-b", "work", worktree)
	common, err := filepath.EvalSymlinks(filepath.Join(repo, ".git"))
	if err != nil {
		t.Fatal(err)
	}
	roots, err := ImplementRoots(worktree)
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(roots, filepath.Join(common, "reftable")) {
		t.Fatalf("roots name a reftable folder the repository lacks: %q", roots)
	}
	if err := os.Mkdir(filepath.Join(common, "reftable"), 0o700); err != nil {
		t.Fatal(err)
	}
	roots, err = ImplementRoots(worktree)
	if err != nil || !slices.Contains(roots, filepath.Join(common, "reftable")) {
		t.Fatalf("roots with a reftable folder = %q, %v", roots, err)
	}
}

func TestImplementRootsRefuseAWorktreesGitFolder(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "repo")
	testGit(t, filepath.Dir(repo), "init", "-q", "--template=", repo)
	testGit(t, repo, "commit", "-q", "--allow-empty", "-m", "base")
	testGit(t, repo, "worktree", "add", "-q", "-b", "work", filepath.Join(filepath.Dir(repo), "wt"))
	if _, err := ImplementRoots(filepath.Join(repo, ".git", "worktrees", "wt")); err == nil {
		t.Fatal("a worktree's git folder was accepted as an implement target")
	}
}

func TestWorktreeHeadIsEmptyOnAnUnbornBranchWithAFileNamedHEAD(t *testing.T) {
	repo := t.TempDir()
	testGit(t, repo, "init", "-q", "--template=")
	if err := os.WriteFile(filepath.Join(repo, "HEAD"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if head := worktreeHead(repo); head != "" {
		t.Fatalf("head of an unborn branch = %q", head)
	}
}
