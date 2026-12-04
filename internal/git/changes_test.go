package git

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Each way a worktree can hold something that HEAD does not is named, also
// where git status is silent.
func TestReal_ChangesNamesWhatGitStatusHides(t *testing.T) {
	write := func(t *testing.T, w, name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(w, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for name, c := range map[string]struct {
		do   func(t *testing.T, w string)
		want string
	}{
		"nothing": {func(*testing.T, string) {}, ""},
		"skip-worktree": {func(t *testing.T, w string) {
			gitRun(t, "-C", w, "update-index", "--skip-worktree", "a")
			write(t, w, "a", "edited")
		}, "a"},
		"assume-unchanged": {func(t *testing.T, w string) {
			gitRun(t, "-C", w, "update-index", "--assume-unchanged", "a")
			write(t, w, "a", "edited")
		}, "a"},
		"untracked files not shown": {func(t *testing.T, w string) {
			gitRun(t, "-C", w, "config", "status.showUntrackedFiles", "no")
			write(t, w, "new", "1")
		}, "new"},
		"only staged": {func(t *testing.T, w string) {
			old, _ := os.ReadFile(filepath.Join(w, "a"))
			write(t, w, "a", "staged")
			gitRun(t, "-C", w, "add", "a")
			write(t, w, "a", string(old))
		}, "a"},
		"staged and deleted": {func(t *testing.T, w string) {
			write(t, w, "new", "1")
			gitRun(t, "-C", w, "add", "new")
			_ = os.Remove(filepath.Join(w, "new"))
		}, "new"},
		"deleted": {func(t *testing.T, w string) { _ = os.Remove(filepath.Join(w, "a")) }, "a"},
		"the mode alone": {func(t *testing.T, w string) {
			gitRun(t, "-C", w, "config", "core.fileMode", "false")
			_ = os.Chmod(filepath.Join(w, "a"), 0o755)
		}, "a"},
		"a filter that drops what was added": {func(t *testing.T, w string) {
			gitRun(t, "-C", w, "config", "filter.drop.clean", "sed /secret/d")
			write(t, w, ".git-attributes", "")
			_ = os.Remove(filepath.Join(w, ".git-attributes"))
			info, err := gitOutput(w, "rev-parse", "--path-format=absolute", "--git-path", "info/attributes")
			if err != nil {
				t.Fatal(err)
			}
			_ = os.MkdirAll(filepath.Dir(info), 0o755)
			if err := os.WriteFile(info, []byte("a filter=drop\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			old, _ := os.ReadFile(filepath.Join(w, "a"))
			write(t, w, "a", string(old)+"secret\n")
		}, "a"},
		"line endings as git checks them out": {func(t *testing.T, w string) {
			write(t, w, "a", "1\n2\n")
			gitRun(t, "-C", w, "commit", "-q", "-a", "-m", "lines")
			gitRun(t, "-C", w, "config", "core.autocrlf", "true")
			_ = os.Remove(filepath.Join(w, "a"))
			gitRun(t, "-C", w, "checkout", "-q", "--", "a")
			if got, _ := os.ReadFile(filepath.Join(w, "a")); string(got) != "1\r\n2\r\n" {
				t.Fatalf("%q", got)
			}
		}, ""},
		"an unmerged entry that is the same as HEAD's": {func(t *testing.T, w string) {
			hash, err := gitOutput(w, "rev-parse", "HEAD:a")
			if err != nil {
				t.Fatal(err)
			}
			gitRun(t, "-C", w, "rm", "-q", "--cached", "a")
			cmd := localCmd("git", "-C", w, "update-index", "--index-info")
			cmd.Stdin = strings.NewReader("100644 " + strings.TrimSpace(hash) + " 2\ta\n")
			if err := cmd.Run(); err != nil {
				t.Fatal(err)
			}
		}, "a"},
		"a sparse checkout": {func(t *testing.T, w string) {
			gitRun(t, "-C", w, "sparse-checkout", "set", "--no-cone", "/b")
		}, ""},
		"a conflict": {func(t *testing.T, w string) {
			gitRun(t, "-C", w, "checkout", "-q", "-b", "side", "HEAD~1")
			write(t, w, "b", "another")
			gitRun(t, "-C", w, "add", "b")
			gitRun(t, "-C", w, "commit", "-q", "-m", "another b")
			_ = localCmd("git", "-C", w, "merge", "-q", "feature").Run()
		}, "b"},
		"a repository in it": {func(t *testing.T, w string) {
			gitRun(t, "init", "-q", filepath.Join(w, "nested"))
			write(t, filepath.Join(w, "nested"), "f", "1")
		}, "nested/"},
		"a folder named .git that is no repository": {func(t *testing.T, w string) {
			_ = os.MkdirAll(filepath.Join(w, "notes", ".git", "deep"), 0o755)
			write(t, w, "notes/.git/deep/draft.txt", "1")
		}, "notes/.git"},
		"one in another case, where git ignores case": {func(t *testing.T, w string) {
			gitRun(t, "-C", w, "config", "core.ignoreCase", "true")
			_ = os.MkdirAll(filepath.Join(w, "notes", ".GIT"), 0o755)
			write(t, w, "notes/.GIT/draft.txt", "1")
		}, "notes/.GIT"},
		"one in such a folder, where git ignores case": {func(t *testing.T, w string) {
			gitRun(t, "-C", w, "config", "core.ignoreCase", "true")
			_ = os.MkdirAll(filepath.Join(w, "notes", ".GIT", "deep", ".git"), 0o755)
			write(t, w, "notes/.GIT/draft.txt", "1")
			write(t, w, "notes/.GIT/deep/.git/draft.txt", "1")
		}, "notes/.GIT"},
		"one in another case, where git does not ignore case": {func(t *testing.T, w string) {
			gitRun(t, "-C", w, "config", "core.ignoreCase", "false")
			_ = os.MkdirAll(filepath.Join(w, "notes", ".GIT"), 0o755)
			write(t, w, "notes/.GIT/draft.txt", "1")
		}, "notes/.GIT/draft.txt"},
		"one in such a folder, where git does not ignore case": {func(t *testing.T, w string) {
			gitRun(t, "-C", w, "config", "core.ignoreCase", "false")
			_ = os.MkdirAll(filepath.Join(w, "notes", ".GIT", "deep", ".git"), 0o755)
			write(t, w, "notes/.GIT/draft.txt", "1")
			write(t, w, "notes/.GIT/deep/.git/draft.txt", "1")
		}, "notes/.GIT/deep/.git|notes/.GIT/draft.txt"},
		"a file named .git": {func(t *testing.T, w string) {
			_ = os.Mkdir(filepath.Join(w, "notes"), 0o755)
			write(t, w, "notes/.git", "1")
		}, "notes/.git"},
		"a repository in a folder with tracked files": {func(t *testing.T, w string) {
			_ = os.Mkdir(filepath.Join(w, "src"), 0o755)
			write(t, w, "src/f", "1")
			gitRun(t, "-C", w, "add", "src/f")
			gitRun(t, "-C", w, "commit", "-q", "-m", "src")
			gitRun(t, "init", "-q", filepath.Join(w, "src"))
		}, "src/.git"},
		"a folder named .git with no file in it": {func(t *testing.T, w string) {
			_ = os.MkdirAll(filepath.Join(w, "notes", ".git", "deep"), 0o755)
		}, ""},
		"one in an ignored folder, which IgnoredFiles counts": {func(t *testing.T, w string) {
			write(t, w, ".gitignore", "skipped/\n")
			gitRun(t, "-C", w, "add", ".gitignore")
			gitRun(t, "-C", w, "commit", "-q", "-m", "ignore")
			_ = os.MkdirAll(filepath.Join(w, "skipped", ".git"), 0o755)
			write(t, w, "skipped/.git/draft.txt", "1")
			found, err := (&Real{}).IgnoredFiles(w, Except{Patterns: []string{"skipped/"}})
			if err != nil || found.Count != 1 {
				t.Errorf("ignored: %+v %v", found, err)
			}
		}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			_, w, _ := leftWorld(t)
			writeCommit(t, w, "a")
			writeCommit(t, w, "b")
			c.do(t, w)
			found, err := (&Real{}).Changes(w, "HEAD")
			if got := strings.Join(found.Names, "|"); err != nil || got != c.want {
				t.Errorf("%q, %v, want %q", got, err, c.want)
			}
		})
	}
}

// At the top of a worktree only its own .git is not content. A file system
// that ignores case has no other one there.
func TestReal_ChangesReadsAnotherDotGitAtTheTop(t *testing.T) {
	for _, ignoreCase := range []string{"true", "false"} {
		for _, name := range []string{".GIT/draft.txt", ".Git"} {
			t.Run(name+" "+ignoreCase, func(t *testing.T) {
				_, w, _ := leftWorld(t)
				if _, err := os.Lstat(filepath.Join(w, ".GIT")); err == nil {
					t.Skip("this file system ignores case")
				}
				gitRun(t, "-C", w, "config", "core.ignoreCase", ignoreCase)
				p := filepath.Join(w, name)
				_ = os.MkdirAll(filepath.Dir(p), 0o755)
				if err := os.WriteFile(p, []byte("1"), 0o644); err != nil {
					t.Fatal(err)
				}
				want := name
				if ignoreCase == "true" {
					want = strings.TrimSuffix(name, "/draft.txt")
				}
				found, err := (&Real{}).Changes(w, "HEAD")
				if err != nil || strings.Join(found.Names, "|") != want {
					t.Errorf("%v %v, want %q", found.Names, err, want)
				}
			})
		}
	}
}

// The git file of a submodule that is checked out is not content.
func TestReal_ChangesOfACheckedOutSubmodule(t *testing.T) {
	_, w, _ := leftWorld(t)
	sub := setupRemoteAndClone(t)
	gitRun(t, "-C", w, "-c", "protocol.file.allow=always", "submodule", "add", "-q", sub, "sub")
	gitRun(t, "-C", w, "commit", "-q", "-m", "sub")
	if found, err := (&Real{}).Changes(w, "HEAD"); err != nil || len(found.Names) != 0 {
		t.Errorf("%v %v", found.Names, err)
	}
}

// A staged removal is a difference also from a commit other than HEAD.
func TestReal_ChangesFromAnotherCommitNamesAStagedRemoval(t *testing.T) {
	_, w, _ := leftWorld(t)
	writeCommit(t, w, "a")
	writeCommit(t, w, "b")
	gitRun(t, "-C", w, "rm", "-q", "--cached", "a")
	if found, err := (&Real{}).Changes(w, "HEAD~1"); err != nil || !slices.Contains(found.Names, "a") {
		t.Errorf("%v %v", found.Names, err)
	}
}

// A deleted file is a difference also from a commit that does not have it,
// when HEAD does.
func TestReal_ChangesFromAnotherCommitNamesADeletedFile(t *testing.T) {
	_, w, _ := leftWorld(t)
	writeCommit(t, w, "a")
	writeCommit(t, w, "b")
	if err := os.Remove(filepath.Join(w, "b")); err != nil {
		t.Fatal(err)
	}
	if found, err := (&Real{}).Changes(w, "HEAD~1"); err != nil || strings.Join(found.Names, "|") != "b" {
		t.Errorf("%v %v", found.Names, err)
	}
}

// A file that cannot be read may hold anything.
func TestReal_ChangesNeedsToReadEveryFile(t *testing.T) {
	for _, name := range []string{"a", "untracked"} {
		_, w, _ := leftWorld(t)
		writeCommit(t, w, "a")
		p := filepath.Join(w, name)
		if err := os.WriteFile(p, []byte("1"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(p, 0o644) })
		if _, err := os.ReadFile(p); err == nil {
			t.Skip("this user reads every file")
		}
		if found, err := (&Real{}).Changes(w, "HEAD"); err == nil {
			t.Errorf("%s: %+v", name, found)
		}
	}
}

// A symlink is read as its target.
func TestReal_ChangesReadsASymlink(t *testing.T) {
	_, w, _ := leftWorld(t)
	p := filepath.Join(w, "link")
	point := func(to string) {
		t.Helper()
		_ = os.Remove(p)
		if err := os.Symlink(to, p); err != nil {
			t.Fatal(err)
		}
	}
	point("one")
	gitRun(t, "-C", w, "add", "link")
	gitRun(t, "-C", w, "commit", "-q", "-m", "link")
	seen := map[string]bool{}
	for to, want := range map[string]string{"one": "", "two": "link", "six": "link"} {
		point(to)
		found, err := (&Real{}).Changes(w, "HEAD")
		if err != nil || strings.Join(found.Names, "|") != want || seen[found.Content] {
			t.Errorf("%s: %+v %v", to, found, err)
		}
		seen[found.Content] = true
	}
}

// A nested repository's content is part of the worktree's.
func TestReal_ChangesContentReadsANestedRepository(t *testing.T) {
	_, w, _ := leftWorld(t)
	gitRun(t, "init", "-q", filepath.Join(w, "nested"))
	seen := map[string]bool{}
	for _, text := range []string{"1", "2"} {
		if err := os.WriteFile(filepath.Join(w, "nested", "f"), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		found, err := (&Real{}).Changes(w, "HEAD")
		if err != nil || seen[found.Content] {
			t.Errorf("%v", err)
		}
		seen[found.Content] = true
	}
}

// What a folder named .git holds is part of the worktree's content, also
// when git lists nothing of it.
func TestReal_ChangesContentReadsAHiddenFolder(t *testing.T) {
	_, w, _ := leftWorld(t)
	dir := filepath.Join(w, "notes", ".git")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, text := range []string{"", "1", "2"} {
		if text != "" {
			if err := os.WriteFile(filepath.Join(dir, "f"), []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		found, err := (&Real{}).Changes(w, "HEAD")
		if err != nil || seen[found.Content] {
			t.Errorf("%q: %v", text, err)
		}
		seen[found.Content] = true
	}
}

// A worktree reached through a symlink is read too.
func TestReal_ChangesReadsAHiddenFolderThroughASymlink(t *testing.T) {
	_, w, _ := leftWorld(t)
	if err := os.MkdirAll(filepath.Join(w, "notes", ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(w, "notes", ".git", "f"), []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(w, link); err != nil {
		t.Fatal(err)
	}
	if found, err := (&Real{}).Changes(link, "HEAD"); err != nil || strings.Join(found.Names, "|") != "notes/.git" {
		t.Errorf("%v %v", found.Names, err)
	}
}

// A folder that cannot be read may hold anything.
func TestReal_ChangesNeedsToReadEveryFolder(t *testing.T) {
	_, w, _ := leftWorld(t)
	dir := filepath.Join(w, "closed")
	if err := os.Mkdir(dir, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	if _, err := os.ReadDir(dir); err == nil {
		t.Skip("this user reads every folder")
	}
	if found, err := (&Real{}).Changes(w, "HEAD"); err == nil {
		t.Errorf("%+v", found)
	}
}

// A recoverable branch holds a file only when it holds its bytes.
func TestReal_WorktreeMatchesToTheByte(t *testing.T) {
	for _, hide := range []bool{false, true} {
		_, w, _ := leftWorld(t)
		writeCommit(t, w, "a")
		if err := os.WriteFile(filepath.Join(w, "a"), []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		gitRun(t, "-C", w, "stash", "-q")
		gitRun(t, "-C", w, "branch", "same", "stash@{0}")
		gitRun(t, "-C", w, "stash", "pop", "-q")
		if hide {
			gitRun(t, "-C", w, "config", "core.autocrlf", "input")
			if err := os.WriteFile(filepath.Join(w, "a"), []byte("x\r\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if ok, _, err := (&Real{}).WorktreeMatchesRecoverableRef(w); err != nil || ok == hide {
			t.Errorf("hidden difference %v: %v %v", hide, ok, err)
		}
	}
}
