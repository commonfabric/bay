package git

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Submodules names the repositories that removing a worktree deletes,
// whether or not they are checked out: every repository in the worktree's
// own git folder, those inside another included, anything else under its
// modules, and the checked-out gitlinks that hold a git folder of their own.
// A name is the path under modules, or under the git folder for one outside
// modules. state names their HEADs, refs and logs, so that a commit made
// in one changes it. What they hold is not looked at.
func (r *Real) Submodules(path string) (names []string, state string, err error) {
	gitDir, err := gitOutput(path, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return nil, "", err
	}
	var repos []string
	modules := filepath.Join(gitDir, "modules")
	name := func(p string) (string, error) {
		if rel, err := filepath.Rel(modules, p); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
			return filepath.ToSlash(rel), nil
		}
		rel, err := filepath.Rel(gitDir, p)
		return "git folder: " + filepath.ToSlash(rel), err
	}
	inModules := func(p string) bool {
		rel, err := filepath.Rel(modules, p)
		return err == nil && rel != "." && !strings.HasPrefix(rel, "..")
	}
	err = filepath.WalkDir(gitDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == gitDir {
			return nil
		}
		parent := filepath.Dir(p)
		// Within a repository only its modules can hold more.
		if slices.Contains(repos, parent) {
			if d.IsDir() && d.Name() == "modules" {
				return nil
			}
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() && isGitDir(p) {
			n, err := name(p)
			if err != nil {
				return err
			}
			names = append(names, n)
			repos = append(repos, p)
			return nil
		}
		if !d.IsDir() && inModules(p) {
			// Something under modules that is in no repository is named by
			// its folder.
			n, err := name(parent)
			if err != nil {
				return err
			}
			names = append(names, n)
		}
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	tracked, err := gitOutput(path, "ls-files", "-z", "--stage")
	if err != nil {
		return nil, "", err
	}
	for entry := range strings.SplitSeq(tracked, "\x00") {
		info, name, ok := strings.Cut(entry, "\t")
		if !ok || !strings.HasPrefix(info, "160000 ") {
			continue
		}
		own := filepath.Join(path, name, ".git")
		if fi, err := os.Lstat(own); err == nil && fi.IsDir() {
			names = append(names, name)
			repos = append(repos, own)
		}
	}
	slices.Sort(names)
	names = slices.Compact(names)
	var b strings.Builder
	for _, repo := range repos {
		if err := writeRepoState(&b, repo); err != nil {
			return nil, "", err
		}
	}
	return names, b.String(), nil
}

// writeRepoState writes what names a repository's commits: the content of
// its HEAD, refs, packed refs and logs. It reads the files, because git
// refuses a module whose checkout is gone.
func writeRepoState(b *strings.Builder, repo string) error {
	for _, part := range []string{"HEAD", "packed-refs", "refs", "reftable", "logs"} {
		top := filepath.Join(repo, part)
		err := filepath.WalkDir(top, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				if p == top && errors.Is(err, fs.ErrNotExist) {
					return nil
				}
				return err
			}
			if d.IsDir() {
				return nil
			}
			data, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			fmt.Fprintf(b, "%q %x\n", p, sha256.Sum256(data))
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// isGitDir reports whether a folder is a repository's git folder.
func isGitDir(p string) bool {
	head, err := os.Stat(filepath.Join(p, "HEAD"))
	if err != nil || !head.Mode().IsRegular() {
		return false
	}
	objects, err := os.Stat(filepath.Join(p, "objects"))
	return err == nil && objects.IsDir()
}
