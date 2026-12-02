package git

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Submodules names the submodule repositories that removing a worktree
// deletes, whether or not they are checked out: the repositories in the
// worktree's own git folder, under modules, anything else there, and the
// checked-out gitlinks that hold a git folder of their own. state names
// their branches, tags and HEADs, so that a commit made in one changes it.
// What they hold is not looked at.
func (r *Real) Submodules(path string) (names []string, state string, err error) {
	gitDir, err := gitOutput(path, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return nil, "", err
	}
	var repos []string
	modules := filepath.Join(gitDir, "modules")
	err = filepath.WalkDir(modules, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p == modules && errors.Is(err, fs.ErrNotExist) {
				return fs.SkipAll
			}
			return err
		}
		if p == modules {
			return nil
		}
		rel, err := filepath.Rel(modules, p)
		if err != nil {
			return err
		}
		if d.IsDir() && isGitDir(p) {
			names = append(names, filepath.ToSlash(rel))
			repos = append(repos, p)
			return fs.SkipDir
		}
		if !d.IsDir() {
			// Something that is in no repository is named by its folder.
			names = append(names, filepath.ToSlash(filepath.Dir(rel)))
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
		refs, err := localCmd("git", "--git-dir="+repo, "for-each-ref", "--format=%(objectname) %(refname)").Output()
		if err != nil {
			return nil, "", fmt.Errorf("git --git-dir=%s for-each-ref: %w", repo, err)
		}
		head, err := os.ReadFile(filepath.Join(repo, "HEAD"))
		if err != nil {
			return nil, "", err
		}
		fmt.Fprintf(&b, "%q %s %s\n", repo, strings.TrimSpace(string(head)), refs)
	}
	return names, b.String(), nil
}

// isGitDir reports whether a folder is a repository's git folder.
func isGitDir(p string) bool {
	head, err := os.Lstat(filepath.Join(p, "HEAD"))
	if err != nil || !head.Mode().IsRegular() {
		return false
	}
	objects, err := os.Stat(filepath.Join(p, "objects"))
	return err == nil && objects.IsDir()
}
