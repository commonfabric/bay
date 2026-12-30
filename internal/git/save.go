package git

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// SavedRefs is where SaveWorktree keeps the work of removed worktrees.
const SavedRefs = "refs/bay/closed/"

// SavedFor is how long the work of a removed worktree is kept.
const SavedFor = 30 * 24 * time.Hour

// SaveWorktree records what the worktree at path holds as a commit on top of
// its HEAD, and returns the ref in the repository that keeps the commit. The
// commit has every file that differs from HEAD, added ones included, and not
// the files that git ignores or what is inside another repository in the
// folder. The worktree, its index and its branch stay as they are. name is
// part of the ref, which no other save has. Saves older than SavedFor are
// dropped.
func (r *Real) SaveWorktree(path, name string) (string, error) {
	return saveWorktree(r, path, name, time.Now())
}

func saveWorktree(r *Real, path, name string, now time.Time) (string, error) {
	head, err := r.Head(path)
	if err != nil {
		return "", err
	}
	changes, err := r.Changes(path, "HEAD")
	if err != nil {
		return "", err
	}
	tree := head + "^{tree}"
	if len(changes.Names) > 0 {
		if tree, err = treeOfFiles(path); err != nil {
			return "", err
		}
	}
	date := fmt.Sprintf("%d +0000", now.Unix())
	commit, err := savingGit(path, []string{
		"GIT_AUTHOR_NAME=bay", "GIT_AUTHOR_EMAIL=bay@localhost", "GIT_AUTHOR_DATE=" + date,
		"GIT_COMMITTER_NAME=bay", "GIT_COMMITTER_EMAIL=bay@localhost", "GIT_COMMITTER_DATE=" + date,
	}, "commit-tree", "-p", head, "-m", "bay: the files of "+name+" when it closed", tree)
	if err != nil {
		return "", err
	}
	ref := SavedRefs + name + "-" + strconv.FormatInt(now.UnixNano(), 10)
	// The empty old value makes git refuse a ref that exists.
	if _, err := savingGit(path, nil, "update-ref", ref, commit, ""); err != nil {
		return "", err
	}
	dropOldSaves(path, now)
	return ref, nil
}

// treeOfFiles writes the worktree's files as a tree, with an index of its
// own. The index starts from what the worktree's index has, so that a file
// that is staged and also ignored is in the tree. While the worktree has a
// conflict, its index has no tree, and the index starts from HEAD.
func treeOfFiles(path string) (string, error) {
	dir, err := os.MkdirTemp("", "bay-git-index-*")
	if err != nil {
		return "", fmt.Errorf("creating temp index dir: %w", err)
	}
	defer os.RemoveAll(dir)
	index := []string{"GIT_INDEX_FILE=" + filepath.Join(dir, "index")}
	from, err := savingGit(path, nil, "write-tree")
	if err != nil {
		from = "HEAD"
	}
	if _, err := savingGit(path, index, "read-tree", from); err != nil {
		return "", err
	}
	if _, err := savingGit(path, index, "add", "-A", "--", ":/"); err != nil {
		return "", err
	}
	return savingGit(path, index, "write-tree")
}

// dropOldSaves removes the refs of saves older than SavedFor. What fails is
// tried again by the next save.
func dropOldSaves(path string, now time.Time) {
	out, err := savingGit(path, nil, "for-each-ref", "--format=%(refname) %(objectname) %(committerdate:unix)", SavedRefs)
	if err != nil {
		return
	}
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) != 3 {
			continue
		}
		if at, err := strconv.ParseInt(fields[2], 10, 64); err == nil && now.Sub(time.Unix(at, 0)) > SavedFor {
			_, _ = savingGit(path, nil, "update-ref", "-d", fields[0], fields[1])
		}
	}
}

// savingGit runs git at path with env added to its environment, and returns
// what it prints.
func savingGit(path string, env []string, args ...string) (string, error) {
	cmd := Command(context.Background(), append([]string{"-c", "core.fsmonitor=false", "-c", "advice.addEmbeddedRepo=false", "-C", path}, args...)...)
	if cmd.Env == nil {
		cmd.Env = environ()
	}
	cmd.Env = append(cmd.Env, env...)
	var problem strings.Builder
	cmd.Stderr = &problem
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %s: %w", args[0], strings.TrimSpace(problem.String()), err)
	}
	return strings.TrimSpace(string(out)), nil
}
