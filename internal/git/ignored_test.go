package git

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestReal_IgnoredFiles(t *testing.T) {
	const note = "This is bay's\n"
	dirs := []string{".venv/", "node_modules/", "target/"}
	write := func(t *testing.T, root, name, text string) {
		t.Helper()
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	link := func(t *testing.T, to, at string) {
		t.Helper()
		if err := os.Symlink(to, at); err != nil {
			t.Fatal(err)
		}
	}
	for name, c := range map[string]struct {
		make  func(t *testing.T, root string)
		names []string
		count int
	}{
		"nothing":             {func(t *testing.T, root string) {}, nil, 0},
		"a file":              {func(t *testing.T, root string) { write(t, root, ".env", "x") }, []string{".env"}, 1},
		"a name with a space": {func(t *testing.T, root string) { write(t, root, "out/a b\tc", "x") }, []string{"out/ (1)"}, 1},
		"a folder":            {func(t *testing.T, root string) { write(t, root, "out/a/b", "x"); write(t, root, "out/c", "x") }, []string{"out/ (2)"}, 2},
		"rebuildable": {func(t *testing.T, root string) {
			write(t, root, "node_modules/a/b", "x")
			write(t, root, ".venv/c", "x")
		}, nil, 0},
		"rebuildable, deep": {func(t *testing.T, root string) { write(t, root, "p/q/node_modules/a", "x") }, nil, 0},
		"rebuildable in a folder": {func(t *testing.T, root string) {
			write(t, root, "out/node_modules/a", "x")
			write(t, root, "out/b", "x")
		}, []string{"out/ (1)"}, 1},
		"only its files ignored":  {func(t *testing.T, root string) { write(t, root, "target/a.o", "x") }, nil, 0},
		"a file with the name":    {func(t *testing.T, root string) { write(t, root, "node_modules", "x") }, []string{"node_modules"}, 1},
		"a symlink with the name": {func(t *testing.T, root string) { link(t, "/tmp", filepath.Join(root, "node_modules")) }, []string{"node_modules"}, 1},
		"a symlink in a folder": {func(t *testing.T, root string) {
			write(t, root, "out/a", "x")
			link(t, "/tmp", filepath.Join(root, "out", "node_modules"))
		}, []string{"out/ (2)"}, 2},
		"a tracked file in it": {func(t *testing.T, root string) {
			write(t, root, "node_modules/kept", "x")
			gitRun(t, "-C", root, "add", "-f", "node_modules/kept")
			gitRun(t, "-C", root, "commit", "-m", "kept")
			write(t, root, "node_modules/other", "x")
		}, []string{"node_modules/other"}, 1},
		"a repository in it": {func(t *testing.T, root string) {
			write(t, root, "node_modules/p/a", "x")
			write(t, root, "node_modules/p/.git/HEAD", "x")
		}, []string{"node_modules/ (2): the repository node_modules/p cannot be checked"}, 2},
		"a .GIT folder in it": {func(t *testing.T, root string) { write(t, root, "node_modules/x/.GIT/draft.txt", "x") }, []string{"node_modules/ (1): the repository node_modules/x cannot be checked"}, 1},
		"a worktree in it":    {func(t *testing.T, root string) { write(t, root, ".venv/p/.git", "gitdir: /x") }, []string{".venv/ (1): the repository .venv/p cannot be checked"}, 1},
		"a bare repository in it": {func(t *testing.T, root string) {
			write(t, root, ".venv/p/HEAD", "x")
			write(t, root, ".venv/p/objects/a", "x")
			write(t, root, ".venv/p/refs/b", "x")
		}, []string{".venv/ (3): the repository .venv/p cannot be checked"}, 3},
		"a repository in a folder": {func(t *testing.T, root string) {
			gitRun(t, "init", filepath.Join(root, "nest"))
			if err := os.RemoveAll(filepath.Join(root, "nest", ".git", "hooks")); err != nil {
				t.Fatal(err)
			}
			write(t, root, "nest/z", "x")
		}, nil, -1},
		"bay's own file":        {func(t *testing.T, root string) { write(t, root, "CLAUDE.local.md", note) }, nil, 0},
		"bay's file, added to":  {func(t *testing.T, root string) { write(t, root, "CLAUDE.local.md", note+"mine\n") }, []string{"CLAUDE.local.md"}, 1},
		"bay's file, same size": {func(t *testing.T, root string) { write(t, root, "CLAUDE.local.md", "this is bay's\n") }, []string{"CLAUDE.local.md"}, 1},
		"bay's file elsewhere":  {func(t *testing.T, root string) { write(t, root, "sub/CLAUDE.local.md", note) }, []string{"sub/CLAUDE.local.md"}, 1},
		"a link to bay's file": {func(t *testing.T, root string) {
			p := filepath.Join(t.TempDir(), "f")
			if err := os.WriteFile(p, []byte(note), 0o644); err != nil {
				t.Fatal(err)
			}
			link(t, p, filepath.Join(root, "CLAUDE.local.md"))
		}, []string{"CLAUDE.local.md"}, 1},
	} {
		t.Run(name, func(t *testing.T) {
			root := setupRemoteAndClone(t)
			write(t, root, ".gitignore", ".env\nout/\nnest/\n.venv\nnode_modules\n*.o\nCLAUDE.local.md\n")
			gitRun(t, "-C", root, "add", ".gitignore")
			gitRun(t, "-C", root, "commit", "-m", "ignore")
			c.make(t, root)
			got, err := (&Real{}).IgnoredFiles(root, Except{Patterns: dirs, Files: map[string]string{"CLAUDE.local.md": note}})
			if err != nil {
				t.Fatal(err)
			}
			if c.count < 0 {
				if got.Count == 0 {
					t.Error("not counted")
				}
				return
			}
			if got.Count != c.count || !slices.Equal(got.Names, c.names) {
				t.Errorf("%d %q, want %d %q", got.Count, got.Names, c.count, c.names)
			}
		})
	}
}

func TestReal_IgnoredFilesOfASubmodule(t *testing.T) {
	root := setupRemoteAndClone(t)
	sub := setupRemoteAndClone(t)
	gitRun(t, "-C", root, "-c", "protocol.file.allow=always", "submodule", "add", sub, "node_modules")
	gitRun(t, "-C", root, "commit", "-m", "sub")
	got, err := (&Real{}).IgnoredFiles(root, Except{Patterns: []string{"node_modules/"}})
	if err != nil || got.Count == 0 || !slices.ContainsFunc(got.Names, func(n string) bool { return strings.HasPrefix(n, "node_modules/ (") }) {
		t.Errorf("a submodule that is checked out: %+v, %v", got, err)
	}
	gitRun(t, "-C", root, "submodule", "deinit", "-f", "node_modules")
	if got, err = (&Real{}).IgnoredFiles(root, Except{}); err != nil || got.Count != 0 {
		t.Errorf("one that is not: %+v, %v", got, err)
	}
}

func TestReal_IgnoredFilesHash(t *testing.T) {
	root := setupRemoteAndClone(t)
	seen := map[string]bool{}
	take := func(when string, want bool) {
		t.Helper()
		got, err := (&Real{}).IgnoredFiles(root, Except{Patterns: []string{"node_modules/"}})
		if err != nil {
			t.Fatal(err)
		}
		if seen[got.Hash] == want {
			t.Errorf("%s: changed %v, want %v", when, !seen[got.Hash], want)
		}
		seen[got.Hash] = true
	}
	write := func(name, text string) {
		t.Helper()
		p := filepath.Join(root, name)
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(".git/info/exclude", "out/\nnode_modules/\n")
	take("nothing", true)
	write("out/a", "one")
	take("a file", true)
	write("out/a", "two")
	take("the same size, other content", true)
	if err := os.Rename(filepath.Join(root, "out/a"), filepath.Join(root, "out/b")); err != nil {
		t.Fatal(err)
	}
	take("another name", true)
	write("node_modules/x", "one")
	take("what can be made again", false)
}

func TestReal_IgnoredFilesThatCannotBeRead(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads everything")
	}
	root := setupRemoteAndClone(t)
	if err := os.WriteFile(filepath.Join(root, ".git", "info", "exclude"), []byte("out/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "out", "shut")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{filepath.Join(root, "out", "a"), filepath.Join(dir, "b")} {
		if err := os.WriteFile(p, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(dir, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	if got, err := (&Real{}).IgnoredFiles(root, Except{}); err == nil {
		t.Errorf("no error: %+v", got)
	}
}

func TestReal_IgnoredFilesThatAreCopies(t *testing.T) {
	const rules = "CLAUDE.local.md\n.env\nkeep/\nlink\n*.big\n"
	write := func(t *testing.T, root, name, text string) {
		t.Helper()
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	big := make([]byte, 64<<10+10)
	for name, c := range map[string]struct {
		make  func(t *testing.T, checkout, bay string)
		names []string
	}{
		"the same": {func(t *testing.T, checkout, bay string) {
			write(t, checkout, "CLAUDE.local.md", "a\n")
			write(t, bay, "CLAUDE.local.md", "a\n")
		}, nil},
		"empty": {func(t *testing.T, checkout, bay string) {
			write(t, checkout, ".env", "")
			write(t, bay, ".env", "")
		}, nil},
		"edited": {func(t *testing.T, checkout, bay string) {
			write(t, checkout, ".env", "a\n")
			write(t, bay, ".env", "a\nb\n")
		}, []string{".env"}},
		"edited, the same size": {func(t *testing.T, checkout, bay string) {
			write(t, checkout, ".env", "a\n")
			write(t, bay, ".env", "b\n")
		}, []string{".env"}},
		"large and the same": {func(t *testing.T, checkout, bay string) {
			write(t, checkout, "x.big", string(big))
			write(t, bay, "x.big", string(big))
		}, nil},
		"large and different at the end": {func(t *testing.T, checkout, bay string) {
			write(t, checkout, "x.big", string(big))
			write(t, bay, "x.big", string(big[1:])+"z")
		}, []string{"x.big"}},
		"not in the checkout": {func(t *testing.T, checkout, bay string) { write(t, bay, ".env", "a") }, []string{".env"}},
		"no pattern matches": {func(t *testing.T, checkout, bay string) {
			write(t, checkout, "other.env", "a")
			write(t, bay, "other.env", "a")
		}, []string{"other.env"}},
		"tracked in the checkout": {func(t *testing.T, checkout, bay string) {
			write(t, checkout, ".env", "a")
			gitRun(t, "-C", checkout, "add", "-f", ".env")
			write(t, bay, ".env", "a")
		}, []string{".env"}},
		"in an ignored folder": {func(t *testing.T, checkout, bay string) {
			write(t, checkout, "keep/a", "a")
			write(t, checkout, "keep/b", "b")
			write(t, bay, "keep/a", "a")
			write(t, bay, "keep/b", "c")
		}, []string{"keep/ (1)"}},
		"a folder in the checkout": {func(t *testing.T, checkout, bay string) {
			write(t, checkout, ".env/a", "a")
			write(t, bay, ".env", "a")
		}, []string{".env"}},
		"a file in the checkout, a folder here": {func(t *testing.T, checkout, bay string) {
			write(t, checkout, "keep", "a")
			write(t, bay, "keep/a", "a")
		}, []string{"keep/ (1)"}},
		"a link here": {func(t *testing.T, checkout, bay string) {
			write(t, checkout, "link", "a")
			if err := os.Symlink(filepath.Join(checkout, "link"), filepath.Join(bay, "link")); err != nil {
				t.Fatal(err)
			}
		}, []string{"link"}},
		"a link in the checkout to this file": {func(t *testing.T, checkout, bay string) {
			write(t, bay, "link", "a")
			if err := os.Symlink(filepath.Join(bay, "link"), filepath.Join(checkout, "link")); err != nil {
				t.Fatal(err)
			}
		}, []string{"link"}},
		// The size of a link is the length of the name it holds.
		"a link here, as long as the file": {func(t *testing.T, checkout, bay string) {
			to := filepath.Join(checkout, "link")
			write(t, checkout, "link", strings.Repeat("a", len(to)))
			if err := os.Symlink(to, filepath.Join(bay, "link")); err != nil {
				t.Fatal(err)
			}
		}, []string{"link"}},
		"a link in the checkout, as long as this file": {func(t *testing.T, checkout, bay string) {
			to := filepath.Join(bay, "link")
			write(t, bay, "link", strings.Repeat("a", len(to)))
			if err := os.Symlink(to, filepath.Join(checkout, "link")); err != nil {
				t.Fatal(err)
			}
		}, []string{"link"}},
		"a linked folder in the checkout to this folder": {func(t *testing.T, checkout, bay string) {
			write(t, bay, "keep/a", "a")
			if err := os.Symlink(filepath.Join(bay, "keep"), filepath.Join(checkout, "keep")); err != nil {
				t.Fatal(err)
			}
		}, []string{"keep/ (1)"}},
		"no list of patterns": {func(t *testing.T, checkout, bay string) {
			write(t, checkout, ".env", "a")
			write(t, bay, ".env", "a")
			if err := os.Remove(filepath.Join(checkout, ".worktreeinclude")); err != nil {
				t.Fatal(err)
			}
		}, []string{".env"}},
		"only the bay's list names it": {func(t *testing.T, checkout, bay string) {
			write(t, checkout, ".env", "a")
			write(t, bay, ".env", "a")
			write(t, checkout, ".worktreeinclude", "link\n")
		}, []string{".env"}},
	} {
		t.Run(name, func(t *testing.T) {
			checkout := setupRemoteAndClone(t)
			write(t, checkout, ".gitignore", rules+"other.env\n")
			write(t, checkout, ".worktreeinclude", rules)
			gitRun(t, "-C", checkout, "add", ".gitignore", ".worktreeinclude")
			gitRun(t, "-C", checkout, "commit", "-m", "rules")
			bay := filepath.Join(t.TempDir(), "bay")
			gitRun(t, "-C", checkout, "worktree", "add", "-b", "work", bay)
			c.make(t, checkout, bay)
			got, err := (&Real{}).IgnoredFiles(bay, Except{Checkout: checkout, Include: ".worktreeinclude"})
			if err != nil || !slices.Equal(got.Names, c.names) {
				t.Errorf("%q, %v, want %q", got.Names, err, c.names)
			}
		})
	}
}

// A worktree that is the checkout is no copy of the checkout.
func TestReal_IgnoredFilesOfTheCheckout(t *testing.T) {
	root := setupRemoteAndClone(t)
	for name, text := range map[string]string{".git/info/exclude": ".env\n", ".worktreeinclude": ".env\n", ".env": "a"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, err := (&Real{}).IgnoredFiles(root, Except{Checkout: root, Include: ".worktreeinclude"})
	if err != nil || got.Count != 1 {
		t.Errorf("%+v %v", got, err)
	}
}

// Text that was approved changes when the copy or what it was copied from does.
func TestReal_IgnoredFilesHashOfACopy(t *testing.T) {
	checkout := setupRemoteAndClone(t)
	write := func(root, name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(checkout, ".git/info/exclude", ".env\n")
	write(checkout, ".worktreeinclude", ".env\n")
	write(checkout, ".env", "a")
	bay := filepath.Join(t.TempDir(), "bay")
	gitRun(t, "-C", checkout, "worktree", "add", "-b", "work", bay)
	write(bay, ".env", "a")
	take := func() string {
		t.Helper()
		got, err := (&Real{}).IgnoredFiles(bay, Except{Checkout: checkout, Include: ".worktreeinclude"})
		if err != nil {
			t.Fatal(err)
		}
		return got.Hash
	}
	same := take()
	write(bay, ".env", "b")
	edited := take()
	write(bay, ".env", "a")
	write(checkout, ".env", "c")
	if moved := take(); same == edited || same == moved {
		t.Errorf("%s %s %s", same, edited, moved)
	}
}

// A folder that patterns name, and that holds a git repository, may be
// deleted only when the repository would lose nothing.
func TestReal_IgnoredFilesOfANestedRepository(t *testing.T) {
	allowLocalRemotes(t)
	patterns := []string{"vendor/labs/", "vendor/labs/deno.json", "node_modules/", "*.md"}
	for name, c := range map[string]struct {
		make func(t *testing.T, labs string)
		why  string // "" when it may be deleted
	}{
		"clean":                  {func(t *testing.T, labs string) {}, ""},
		"a file a pattern names": {func(t *testing.T, labs string) { writeFile(t, filepath.Join(labs, "deno.json"), "{}") }, ""},
		"an untracked file":      {func(t *testing.T, labs string) { writeFile(t, filepath.Join(labs, "draft.txt"), "x") }, "has uncommitted files"},
		"a changed file": {func(t *testing.T, labs string) {
			writeFile(t, filepath.Join(labs, "a"), "x")
			commitIn(t, labs, "a")
			gitRun(t, "-C", labs, "push")
			writeFile(t, filepath.Join(labs, "a"), "y")
		}, "has uncommitted files"},
		"an unpushed commit": {func(t *testing.T, labs string) {
			writeFile(t, filepath.Join(labs, "a"), "x")
			commitIn(t, labs, "a")
		}, "has commits its remote does not hold"},
		"a commit on a local branch": {func(t *testing.T, labs string) {
			gitRun(t, "-C", labs, "checkout", "-q", "-b", "side")
			writeFile(t, filepath.Join(labs, "a"), "x")
			commitIn(t, labs, "a")
			gitRun(t, "-C", labs, "checkout", "-q", "--detach", "origin/main")
		}, "has commits that only its log names"},
		"a dropped commit": {func(t *testing.T, labs string) {
			writeFile(t, filepath.Join(labs, "a"), "x")
			commitIn(t, labs, "a")
			gitRun(t, "-C", labs, "reset", "-q", "--hard", "origin/main")
		}, "has commits that only its log names"},
		"a stash": {func(t *testing.T, labs string) {
			writeFile(t, filepath.Join(labs, "a"), "x")
			commitIn(t, labs, "a")
			gitRun(t, "-C", labs, "push")
			writeFile(t, filepath.Join(labs, "a"), "y")
			gitRun(t, "-C", labs, "stash")
		}, "has commits its remote does not hold"},
		"pushed, then detached": {func(t *testing.T, labs string) {
			writeFile(t, filepath.Join(labs, "a"), "x")
			commitIn(t, labs, "a")
			gitRun(t, "-C", labs, "push")
			gitRun(t, "-C", labs, "checkout", "-q", "--detach", "HEAD")
		}, ""},
		"a folder whose .git is not a repository, in a clean bay": {func(t *testing.T, labs string) {
			if err := os.RemoveAll(filepath.Join(labs, ".git")); err != nil {
				t.Fatal(err)
			}
			writeFile(t, filepath.Join(labs, ".git", "HEAD"), "x")
		}, "cannot be checked"},
		"a file it ignores": {func(t *testing.T, labs string) {
			writeFile(t, filepath.Join(labs, ".gitignore"), ".env\nnode_modules/\n")
			commitIn(t, labs, ".gitignore")
			gitRun(t, "-C", labs, "push", "-q")
			writeFile(t, filepath.Join(labs, ".env"), "SECRET=1")
		}, "has ignored files that no pattern names: .env"},
		"a file it ignores that a pattern names": {func(t *testing.T, labs string) {
			writeFile(t, filepath.Join(labs, ".gitignore"), "node_modules/\n")
			commitIn(t, labs, ".gitignore")
			gitRun(t, "-C", labs, "push", "-q")
			writeFile(t, filepath.Join(labs, "node_modules", "a"), "x")
		}, ""},
		"another worktree": {func(t *testing.T, labs string) {
			gitRun(t, "-C", labs, "worktree", "add", "-q", "--detach", filepath.Join(t.TempDir(), "w"))
		}, "has other worktrees"},
		"a tracked file a broad pattern names": {func(t *testing.T, labs string) {
			writeFile(t, filepath.Join(labs, "README.md"), "x")
			commitIn(t, labs, "README.md")
			gitRun(t, "-C", labs, "push", "-q")
			writeFile(t, filepath.Join(labs, "README.md"), "y")
		}, "has uncommitted files"},
		"an untracked file a broad pattern names": {func(t *testing.T, labs string) {
			writeFile(t, filepath.Join(labs, "notes.md"), "x")
		}, "has uncommitted files"},
		"a commit only a local tag holds": {func(t *testing.T, labs string) {
			writeFile(t, filepath.Join(labs, "a"), "x")
			commitIn(t, labs, "a")
			gitRun(t, "-C", labs, "tag", "keep")
			gitRun(t, "-C", labs, "reset", "-q", "--hard", "origin/main")
		}, "has commits its remote does not hold (tags/keep)"},
		"a tag its remote has": {func(t *testing.T, labs string) {
			other := filepath.Join(t.TempDir(), "other")
			gitRun(t, "clone", "-q", gitOut(t, labs, "remote", "get-url", "origin"), other)
			gitRun(t, "-C", other, "config", "user.email", "test@test.com")
			gitRun(t, "-C", other, "config", "user.name", "Test")
			gitRun(t, "-C", other, "checkout", "-q", "--detach")
			writeFile(t, filepath.Join(other, "a"), "x")
			commitIn(t, other, "a")
			gitRun(t, "-C", other, "tag", "-a", "-m", "v", "v1")
			gitRun(t, "-C", other, "push", "-q", "origin", "v1")
			gitRun(t, "-C", labs, "fetch", "-q", "--tags")
		}, ""},
		"a tag rewritten with another message": {func(t *testing.T, labs string) {
			gitRun(t, "-C", labs, "tag", "-a", "-m", "first", "v1")
			gitRun(t, "-C", labs, "push", "-q", "origin", "v1")
			gitRun(t, "-C", labs, "tag", "-f", "-a", "-m", "second", "v1")
		}, "has a tag its remote does not have (tags/v1)"},
		"a commit the remote no longer has": {func(t *testing.T, labs string) {
			writeFile(t, filepath.Join(labs, "a"), "x")
			commitIn(t, labs, "a")
			gitRun(t, "-C", labs, "push", "-q")
			// Elsewhere, the remote's branch is moved back; labs does not
			// fetch, so its copy of the branch still names the commit.
			other := filepath.Join(t.TempDir(), "other")
			gitRun(t, "clone", "-q", gitOut(t, labs, "remote", "get-url", "origin"), other)
			gitRun(t, "-C", other, "reset", "-q", "--hard", "HEAD~1")
			gitRun(t, "-C", other, "push", "-q", "--force")
		}, "has commits its remote does not hold"},
		"no remote, and a copy of a remote branch": {func(t *testing.T, labs string) {
			writeFile(t, filepath.Join(labs, "a"), "x")
			commitIn(t, labs, "a")
			gitRun(t, "-C", labs, "remote", "remove", "origin")
			gitRun(t, "-C", labs, "update-ref", "refs/remotes/origin/main", "HEAD")
		}, "cannot be checked"},
		"a remote that cannot be reached": {func(t *testing.T, labs string) {
			gitRun(t, "-C", labs, "remote", "set-url", "origin", filepath.Join(t.TempDir(), "gone.git"))
		}, "cannot be checked"},
	} {
		t.Run(name, func(t *testing.T) {
			root := setupRemoteAndClone(t)
			writeFile(t, filepath.Join(root, ".gitignore"), "vendor/\n")
			commitIn(t, root, ".gitignore")
			labs := filepath.Join(root, "vendor", "labs")
			gitRun(t, "clone", "-q", filepath.Join(filepath.Dir(root), "remote.git"), labs)
			gitRun(t, "-C", labs, "config", "user.email", "test@test.com")
			gitRun(t, "-C", labs, "config", "user.name", "Test")
			c.make(t, labs)
			got, err := (&Real{}).IgnoredFiles(root, Except{Patterns: patterns})
			if err != nil {
				t.Fatal(err)
			}
			if c.why == "" {
				if got.Count != 0 {
					t.Errorf("counted %d %q", got.Count, got.Names)
				}
				return
			}
			if got.Count == 0 || len(got.Names) != 1 || !strings.Contains(got.Names[0], "the repository vendor/labs "+c.why) {
				t.Errorf("%d %q, want %q", got.Count, got.Names, c.why)
			}
		})
	}
}

func TestReal_IgnoredFilesByPattern(t *testing.T) {
	root := setupRemoteAndClone(t)
	writeFile(t, filepath.Join(root, ".gitignore"), "bay\n*.log\nout/\n")
	commitIn(t, root, ".gitignore")
	for _, name := range []string{"bay", "cmd/bay", "out/a.log", "out/b", "c.log"} {
		writeFile(t, filepath.Join(root, name), "x")
	}
	got, err := (&Real{}).IgnoredFiles(root, Except{Patterns: []string{"/bay", "*.log"}})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"cmd/bay", "out/ (1)"}; got.Count != 2 || !slices.Equal(got.Names, want) {
		t.Errorf("%d %q, want %q", got.Count, got.Names, want)
	}
	if _, err := (&Real{}).IgnoredFiles(root, Except{Patterns: []string{"[z-a]"}}); err == nil {
		t.Error("a pattern that cannot be read was accepted")
	}
}

func commitIn(t *testing.T, repo string, names ...string) {
	t.Helper()
	gitRun(t, append([]string{"-C", repo, "add", "-f"}, names...)...)
	gitRun(t, "-C", repo, "commit", "-q", "-m", "c")
}

// No program that a nested repository's configuration names runs while it
// is checked.
func TestReal_IgnoredFilesRunsNothingANestedRepositoryNames(t *testing.T) {
	allowLocalRemotes(t)
	for name, set := range map[string]func(t *testing.T, labs, marker string){
		"a filter": func(t *testing.T, labs, marker string) {
			writeFile(t, filepath.Join(labs, ".gitattributes"), "*.txt filter=f\n")
			writeFile(t, filepath.Join(labs, "a.txt"), "x")
			commitIn(t, labs, ".gitattributes", "a.txt")
			gitRun(t, "-C", labs, "push", "-q")
			gitRun(t, "-C", labs, "config", "filter.f.smudge", "touch "+marker+"; cat")
			gitRun(t, "-C", labs, "config", "filter.f.clean", "touch "+marker+"; cat")
			writeFile(t, filepath.Join(labs, "a.txt"), "y")
		},
		"an ssh command": func(t *testing.T, labs, marker string) {
			gitRun(t, "-C", labs, "config", "core.sshCommand", "touch "+marker+"; false")
			gitRun(t, "-C", labs, "remote", "set-url", "origin", "ssh://example.invalid/x.git")
		},
		"an upload program": func(t *testing.T, labs, marker string) {
			gitRun(t, "-C", labs, "config", "remote.origin.uploadpack", "touch "+marker+"; git-upload-pack")
		},
		"a remote helper": func(t *testing.T, labs, marker string) {
			gitRun(t, "-C", labs, "remote", "set-url", "origin", "ext::sh -c touch% "+marker)
		},
		"a transport its configuration allows": func(t *testing.T, labs, marker string) {
			script := filepath.Join(t.TempDir(), "helper")
			writeFile(t, script, "#!/bin/sh\ntouch "+marker+"\n")
			if err := os.Chmod(script, 0o755); err != nil {
				t.Fatal(err)
			}
			url := gitOut(t, labs, "remote", "get-url", "origin")
			gitRun(t, "-C", labs, "config", "protocol.ext.allow", "always")
			gitRun(t, "-C", labs, "config", "url.ext::"+script+".insteadOf", url)
		},
		"a monitor": func(t *testing.T, labs, marker string) {
			hook := filepath.Join(t.TempDir(), "monitor")
			writeFile(t, hook, "#!/bin/sh\ntouch "+marker+"\n")
			if err := os.Chmod(hook, 0o755); err != nil {
				t.Fatal(err)
			}
			gitRun(t, "-C", labs, "config", "core.fsmonitor", hook)
		},
	} {
		t.Run(name, func(t *testing.T) {
			root := setupRemoteAndClone(t)
			writeFile(t, filepath.Join(root, ".gitignore"), "vendor/\n")
			commitIn(t, root, ".gitignore")
			labs := filepath.Join(root, "vendor", "labs")
			gitRun(t, "clone", "-q", filepath.Join(filepath.Dir(root), "remote.git"), labs)
			gitRun(t, "-C", labs, "config", "user.email", "test@test.com")
			gitRun(t, "-C", labs, "config", "user.name", "Test")
			marker := filepath.Join(t.TempDir(), "ran")
			set(t, labs, marker)
			if _, err := (&Real{}).IgnoredFiles(root, Except{Patterns: []string{"vendor/labs/"}}); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(marker); err == nil {
				t.Error("a program the repository names ran")
			}
		})
	}
}

func gitOut(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := gitOutput(dir, args...)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// allowLocalRemotes lets the nested repositories of a test use remotes on
// this machine, which bay itself never asks.
func allowLocalRemotes(t *testing.T) {
	was := guardProtocols
	guardProtocols = "https:ssh:file"
	t.Cleanup(func() { guardProtocols = was })
}

// A nested repository whose remote is on this machine is kept: the remote
// may be in the folder that is deleted.
func TestReal_IgnoredFilesKeepsANestedRepositoryWithALocalRemote(t *testing.T) {
	for name, url := range map[string]func(labs, b string) string{
		"a path":          func(labs, b string) string { return b },
		"a relative path": func(labs, b string) string { return "../b" },
		"a file URL":      func(labs, b string) string { return "file://" + b },
		"a localhost URL": func(labs, b string) string { return "file://localhost" + b },
		"the remote, too": func(labs, b string) string { return gitOut(t, labs, "remote", "get-url", "origin") },
	} {
		t.Run(name, func(t *testing.T) {
			root := setupRemoteAndClone(t)
			writeFile(t, filepath.Join(root, ".gitignore"), "vendor/\n")
			commitIn(t, root, ".gitignore")
			labs := filepath.Join(root, "vendor", "labs")
			gitRun(t, "clone", "-q", filepath.Join(filepath.Dir(root), "remote.git"), labs)
			b := filepath.Join(root, "vendor", "b")
			gitRun(t, "clone", "-q", labs, b)
			gitRun(t, "-C", labs, "remote", "set-url", "origin", url(labs, b))
			got, err := (&Real{}).IgnoredFiles(root, Except{Patterns: []string{"vendor/"}})
			if err != nil {
				t.Fatal(err)
			}
			if got.Count == 0 || !strings.Contains(strings.Join(got.Names, " "), "cannot be checked") {
				t.Errorf("%d %q", got.Count, got.Names)
			}
		})
	}
}
