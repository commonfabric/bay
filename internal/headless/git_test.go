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

func TestProgramEnvDropsRepositoryVariables(t *testing.T) {
	for _, name := range []string{"GIT_DIR", "GIT_INDEX_FILE", "GIT_WORK_TREE", "GIT_OBJECT_DIRECTORY", "GIT_CONFIG_KEY_0"} {
		t.Setenv(name, "/elsewhere")
	}
	t.Setenv("GIT_AUTHOR_NAME", "kept")
	env := programEnv()
	for _, entry := range env {
		name, _, _ := strings.Cut(entry, "=")
		if slices.Contains(repositoryEnv, name) || strings.HasPrefix(name, "GIT_CONFIG_KEY_") {
			t.Errorf("program environment keeps %s", entry)
		}
	}
	if !slices.Contains(env, "GIT_AUTHOR_NAME=kept") {
		t.Error("program environment dropped GIT_AUTHOR_NAME")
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
