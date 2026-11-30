package git

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestReal_IgnoredFiles(t *testing.T) {
	const note = "This is bay's\n"
	dirs := []string{".venv", "node_modules", "target"}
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
		}, []string{"node_modules/ (2)"}, 2},
		"a worktree in it": {func(t *testing.T, root string) { write(t, root, ".venv/p/.git", "gitdir: /x") }, []string{".venv/ (1)"}, 1},
		"a bare repository in it": {func(t *testing.T, root string) {
			write(t, root, ".venv/p/HEAD", "x")
			write(t, root, ".venv/p/objects/a", "x")
			write(t, root, ".venv/p/refs/b", "x")
		}, []string{".venv/ (3)"}, 3},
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
			got, err := (&Real{}).IgnoredFiles(root, Rebuildable{Dirs: dirs, Files: map[string]string{"CLAUDE.local.md": note}})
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
	got, err := (&Real{}).IgnoredFiles(root, Rebuildable{Dirs: []string{"node_modules"}})
	if err != nil || got.Count == 0 {
		t.Errorf("a submodule that is checked out: %+v, %v", got, err)
	}
	gitRun(t, "-C", root, "submodule", "deinit", "-f", "node_modules")
	if got, err = (&Real{}).IgnoredFiles(root, Rebuildable{}); err != nil || got.Count != 0 {
		t.Errorf("one that is not: %+v, %v", got, err)
	}
}

func TestReal_IgnoredFilesHash(t *testing.T) {
	root := setupRemoteAndClone(t)
	seen := map[string]bool{}
	take := func(when string, want bool) {
		t.Helper()
		got, err := (&Real{}).IgnoredFiles(root, Rebuildable{Dirs: []string{"node_modules"}})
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
	if got, err := (&Real{}).IgnoredFiles(root, Rebuildable{}); err == nil {
		t.Errorf("no error: %+v", got)
	}
}
