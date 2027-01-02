package git

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// SavedRefs is where SaveWorktree keeps the work of removed worktrees.
const SavedRefs = "refs/bay/closed/"

// SavedFor is how long the work of a removed worktree is kept.
const SavedFor = 30 * 24 * time.Hour

// SaveWorktree records what the worktree at path holds as a commit on top of
// its HEAD, and returns the ref that keeps the commit. The ref is in the
// repository of the worktree, which repoPath names too: every worktree of a
// repository has the same refs under refs/bay. The commit has every file that differs from HEAD, added ones included, and not
// the files that git ignores or what is inside another repository in the
// folder. The worktree, its index and its branch stay as they are. name is
// part of the ref, which no other save has. Saves older than SavedFor are
// dropped.
func (r *Real) SaveWorktree(repoPath, path, name string) (string, error) {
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
		if tree, err = treeOfFiles(path, changes.Names); err != nil {
			return "", err
		}
	}
	date := fmt.Sprintf("%d +0000", now.Unix())
	commit, err := savingGit(path, []string{
		"GIT_AUTHOR_NAME=bay", "GIT_AUTHOR_EMAIL=bay@localhost", "GIT_AUTHOR_DATE=" + date,
		"GIT_COMMITTER_NAME=bay", "GIT_COMMITTER_EMAIL=bay@localhost", "GIT_COMMITTER_DATE=" + date,
	}, "commit-tree", "--no-gpg-sign", "-p", head, "-m", "bay: the files of "+name+" when it closed", tree)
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
// own. The index starts as a copy of the worktree's, or as HEAD where the
// worktree has none. Each of names, the files that differ from HEAD, is taken
// out of it and added again from the folder, so the tree has what the folder
// has, whatever the index remembers of a file, and whether or not git ignores
// it. A file that a sparse checkout leaves out stays as the index has it.
func treeOfFiles(path string, names []string) (string, error) {
	dir, err := os.MkdirTemp("", "bay-git-index-*")
	if err != nil {
		return "", fmt.Errorf("creating temp index dir: %w", err)
	}
	defer os.RemoveAll(dir)
	index := filepath.Join(dir, "index")
	env := []string{"GIT_INDEX_FILE=" + index}
	from, err := savingGit(path, nil, "rev-parse", "--path-format=absolute", "--git-path", "index")
	if err != nil {
		return "", err
	}
	if err := copyIndex(from, index); errors.Is(err, fs.ErrNotExist) {
		if _, err := savingGit(path, env, "read-tree", "HEAD"); err != nil {
			return "", err
		}
	} else if err != nil {
		return "", err
	}

	var differ, present []string
	for _, name := range names {
		has, keep, err := savable(path, name)
		if err != nil {
			return "", err
		}
		if keep {
			continue
		}
		differ = append(differ, name)
		if has {
			present = append(present, name)
		}
	}
	if len(differ) > 0 {
		if _, err := savingGitWith(path, env, strings.Join(differ, "\x00")+"\x00", "update-index", "--force-remove", "-z", "--stdin"); err != nil {
			return "", err
		}
	}
	if len(present) > 0 {
		if _, err := savingGitWith(path, env, strings.Join(present, "\x00")+"\x00", "--literal-pathspecs", "add", "--force", "--sparse", "--pathspec-from-file=-", "--pathspec-file-nul"); err != nil {
			return "", err
		}
	}
	return savingGit(path, env, "write-tree")
}

// copyIndex copies an index with its time of change. git compares that time
// with those of the files, to know which of them it has to read again.
func copyIndex(from, to string) error {
	info, err := os.Stat(from)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	if err := os.WriteFile(to, data, 0o600); err != nil {
		return err
	}
	return os.Chtimes(to, info.ModTime(), info.ModTime())
}

// savable says whether the worktree has a file at name that git can add. keep
// is true for what git cannot save and the index is left to say: another
// repository in the folder, unless it is a submodule with a commit, and what
// is named .git.
func savable(root, name string) (has, keep bool, err error) {
	if strings.HasSuffix(name, "/") || slices.ContainsFunc(strings.Split(name, "/"), func(part string) bool { return strings.EqualFold(part, ".git") }) {
		return false, true, nil
	}
	// What is behind a link is not the worktree's.
	for at := path.Dir(name); at != "."; at = path.Dir(at) {
		if info, err := os.Lstat(filepath.Join(root, at)); err == nil && info.Mode()&fs.ModeSymlink != 0 {
			return false, false, nil
		}
	}
	p := filepath.Join(root, name)
	info, err := os.Lstat(p)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	if info.IsDir() {
		if _, err := os.Lstat(filepath.Join(p, ".git")); err != nil {
			return false, false, nil
		}
		_, err := revParse(p, "HEAD")
		return err == nil, err != nil, nil
	}
	return info.Mode().IsRegular() || info.Mode()&fs.ModeSymlink != 0, false, nil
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
// what it prints. It is stopped after localTimeout. git starts no hook, file
// system monitor or prompt, but does run the filters that the files need.
func savingGit(path string, env []string, args ...string) (string, error) {
	return savingGitWith(path, env, "", args...)
}

// savingGitWith is savingGit with input for the command to read.
func savingGitWith(path string, env []string, input string, args ...string) (string, error) {
	cmd := localCmd("git", append([]string{"-c", "core.fsmonitor=false", "-c", "core.hooksPath=" + os.DevNull, "-c", "advice.addEmbeddedRepo=false", "-C", path}, args...)...)
	cmd.Env = append(append(cmd.Env, "GIT_TERMINAL_PROMPT=0"), env...)
	cmd.Stdin = strings.NewReader(input)
	var problem strings.Builder
	cmd.Stderr = &problem
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %s: %w", strings.Join(args[:min(2, len(args))], " "), strings.TrimSpace(problem.String()), err)
	}
	return strings.TrimSpace(string(out)), nil
}

// Restored says what RestoreWorktree did about the branch.
type Restored struct {
	OnBranch   bool // the branch is checked out
	MadeBranch bool // the branch was gone and was made again
}

// RestoreWorktree makes the worktree path again from ref, which SaveWorktree
// returned. HEAD is the commit that it was at, and the files that differed
// from it are changes that are not staged, except that a file which git
// ignores is staged, as it was. branch, when it is not empty, is checked out
// if it is still at that commit and in no other worktree, and is made again
// if it is gone. Otherwise HEAD is detached. When it fails, it leaves no
// worktree.
func (r *Real) RestoreWorktree(repoPath, path, ref, branch string) (Restored, error) {
	if _, err := os.Lstat(path); err == nil {
		return Restored{}, fmt.Errorf("%s exists", path)
	}
	head, err := savingGit(repoPath, nil, "rev-parse", "--verify", "--quiet", ref+"^1")
	// git exits with 1 when there is no such commit, and otherwise when it
	// could not look.
	if exit := new(exec.ExitError); errors.As(err, &exit) && exit.ExitCode() == 1 {
		return Restored{}, fmt.Errorf("the saved files %s are gone: %w", ref, errors.Join(ErrNoSave, err))
	} else if err != nil {
		return Restored{}, fmt.Errorf("the saved files %s could not be read: %w", ref, err)
	}
	if err := checkOutSave(repoPath, path, ref, head); err != nil {
		if _, statErr := os.Lstat(path); statErr == nil {
			// A worktree that git was stopped in making is locked.
			_, _ = savingGit(repoPath, nil, "worktree", "unlock", path)
			if removeErr := r.RemoveWorktree(repoPath, path, true); removeErr != nil {
				err = fmt.Errorf("%w; and %s was not removed: %w", err, path, removeErr)
			}
		}
		return Restored{}, err
	}
	if branch == "" {
		return Restored{}, nil
	}
	args := []string{"switch", "--quiet", branch}
	at, err := savingGit(repoPath, nil, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch)
	made := err != nil
	if made {
		args = []string{"switch", "--quiet", "--no-track", "-c", branch}
	} else if at != head {
		return Restored{}, nil
	}
	_, err = savingGit(path, nil, args...)
	return Restored{OnBranch: err == nil, MadeBranch: made && err == nil}, nil
}

// ErrNoSave is in the error of a restore whose save is gone.
var ErrNoSave = errors.New("no save")

// checkOutSave makes the worktree path with the files of ref and with HEAD at
// head. HEAD is never at ref, as its log would then name the save as a commit
// that the worktree left behind.
func checkOutSave(repoPath, path, ref, head string) error {
	if _, err := savingGit(repoPath, nil, "worktree", "add", "--detach", "--no-checkout", path, head); err != nil {
		return err
	}
	if _, err := savingGit(path, nil, "read-tree", "-u", "--reset", ref); err != nil {
		return err
	}
	if _, err := savingGit(path, nil, "reset", "--mixed", "--quiet", head); err != nil {
		return err
	}
	// Only a file that was staged can be in the save and be ignored.
	ignored, err := gitOutputRaw(path, "ls-files", "-z", "--others", "--ignored", "--exclude-standard")
	if err != nil || ignored == "" {
		return err
	}
	_, err = savingGitWith(path, nil, ignored, "--literal-pathspecs", "add", "--force", "--sparse", "--pathspec-from-file=-", "--pathspec-file-nul")
	return err
}
