package git

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// The variables that git sets for its hooks do not send a check to another
// worktree.
func TestReal_NoVariableNamesAnotherRepository(t *testing.T) {
	_, clean, _ := leftWorld(t)
	_, w, main := leftWorld(t)
	writeCommit(t, w, "a")
	gitRun(t, "-C", w, "reset", "-q", "--hard", "origin/"+main)
	if err := os.WriteFile(filepath.Join(w, "new"), []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}
	dir, err := gitOutput(clean, "rev-parse", "--absolute-git-dir")
	if err != nil {
		t.Fatal(err)
	}
	for name, value := range map[string]string{
		"GIT_DIR": dir, "GIT_WORK_TREE": clean,
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(name, value)
			r := &Real{}
			if found, err := r.Changes(w, "HEAD"); err != nil || strings.Join(found.Names, "|") != "new" {
				t.Errorf("changes: %v %v", found.Names, err)
			}
			if left, err := r.LeftBehind(w); err != nil || len(left) != 1 {
				t.Errorf("left: %v %v", left, err)
			}
			if dirty, err := r.IsDirty(w); err != nil || !dirty {
				t.Errorf("dirty: %v %v", dirty, err)
			}
			if root, err := r.RepoRoot(w); err != nil || filepath.Base(filepath.Dir(root)) != filepath.Base(filepath.Dir(w)) {
				t.Errorf("root: %q %v", root, err)
			}
			if tree, err := currentWorktreeTree(w); err != nil {
				t.Error(err)
			} else if names, _ := gitOutput(w, "ls-tree", "--name-only", tree); !strings.Contains(names, "new") {
				t.Errorf("tree: %q", names)
			}
		})
	}
}

// The index of another worktree at the same commit does not hide what is
// only staged.
func TestReal_NoVariableNamesAnotherIndex(t *testing.T) {
	_, w, _ := leftWorld(t)
	writeCommit(t, w, "a")
	same := filepath.Join(t.TempDir(), "same")
	gitRun(t, "-C", w, "worktree", "add", "-q", "--detach", same, "HEAD")
	p := filepath.Join(w, "a")
	old, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range [][]byte{[]byte("staged"), old} {
		if err := os.WriteFile(p, text, 0o644); err != nil {
			t.Fatal(err)
		}
		if string(text) == "staged" {
			gitRun(t, "-C", w, "add", "a")
		}
	}
	index, err := gitOutput(same, "rev-parse", "--path-format=absolute", "--git-path", "index")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_INDEX_FILE", strings.TrimSpace(index))
	if found, err := (&Real{}).Changes(w, "HEAD"); err != nil || strings.Join(found.Names, "|") != "a" {
		t.Errorf("%v %v", found.Names, err)
	}
}

// Another commit's attributes do not explain a change of line ends.
func TestReal_NoVariableNamesOtherAttributes(t *testing.T) {
	_, w, _ := leftWorld(t)
	writeCommit(t, w, "a")
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(w, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("a", "1\n2\n")
	gitRun(t, "-C", w, "commit", "-q", "-a", "-m", "lines")
	write(".gitattributes", "a text eol=crlf\n")
	gitRun(t, "-C", w, "add", ".gitattributes")
	gitRun(t, "-C", w, "commit", "-q", "-m", "attributes")
	source, err := gitOutput(w, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	gitRun(t, "-C", w, "reset", "-q", "--hard", "HEAD~1")
	write("a", "1\r\n2\r\n")
	t.Setenv("GIT_ATTR_SOURCE", strings.TrimSpace(source))
	if found, err := (&Real{}).Changes(w, "HEAD"); err != nil || strings.Join(found.Names, "|") != "a" {
		t.Errorf("%v %v", found.Names, err)
	}
}

// A removal is of the repository's own worktree.
func TestReal_RemovalIsOfTheNamedRepository(t *testing.T) {
	other, _, _ := leftWorld(t)
	clone, w, _ := leftWorld(t)
	t.Setenv("GIT_DIR", filepath.Join(other, ".git"))
	r := &Real{}
	if err := r.RemoveWorktree(clone, w, false); err != nil {
		t.Error(err)
	}
	if err := r.DeleteBranch(clone, "feature"); err != nil {
		t.Error(err)
	}
	for repo, want := range map[string]bool{clone: false, other: true} {
		if has, err := r.LocalBranchExists(repo, "feature"); err != nil || has != want {
			t.Errorf("%s: %v %v", repo, has, err)
		}
	}
}

// Every variable that this git says names a repository is removed.
func TestRepositoryVarsAreGits(t *testing.T) {
	out, err := exec.Command("git", "rev-parse", "--local-env-vars").Output()
	if err != nil {
		t.Fatal(err)
	}
	for name := range strings.FieldsSeq(string(out)) {
		if !slices.Contains(repositoryVars, name) {
			t.Errorf("%s stays in the environment", name)
		}
	}
}

// No other code starts git, because it would keep those variables.
func TestGitIsStartedInOnePlace(t *testing.T) {
	starts := regexp.MustCompile(`exec\.Command(Context)?\((\w+, *)?"git"|append\(os\.Environ\(\), *"GIT_`)
	for _, top := range []string{"../../internal", "../../cmd"} {
		err := filepath.WalkDir(top, func(p string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
				return err
			}
			text, err := os.ReadFile(p)
			if at := starts.Find(text); at != nil {
				t.Errorf("%s: %s", p, at)
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}
