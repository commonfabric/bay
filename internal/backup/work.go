package backup

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/commonfabric/bay/internal/git"
)

// Work is what a copy records of one bay's checkout: enough to make the
// checkout again from its repository's remote and the bay's pack.
type Work struct {
	Dock string `json:"dock"`
	Bay  string `json:"bay"`
	// Kind is the bay's type: "worktree" or "home".
	Kind string `json:"kind"`
	Path string `json:"path"`
	// Head is the commit checked out.
	Head string `json:"head"`
	// Branch is the branch checked out; empty when HEAD is detached.
	Branch string `json:"branch,omitempty"`
	// Snapshot is a commit whose parent is Head and whose tree is every
	// file of the checkout that git does not ignore, as it was when the
	// copy was made.
	Snapshot string `json:"snapshot"`
	// Unpushed counts the commits of Head on no remote.
	Unpushed int `json:"unpushed"`
	// Changed reports whether the checkout's files differ from Head.
	Changed bool `json:"changed"`
	// Pack names the file, beside the index, that holds every object of
	// Snapshot that no remote holds.
	Pack string `json:"pack"`
}

// snapshotIdentity names the snapshot commit's author. The commit's dates
// are Head's, so a checkout that has not changed gives the same commit,
// and the same pack, each time.
var snapshotIdentity = []string{
	"GIT_AUTHOR_NAME=bay backup",
	"GIT_AUTHOR_EMAIL=bay-backup@localhost",
	"GIT_COMMITTER_NAME=bay backup",
	"GIT_COMMITTER_EMAIL=bay-backup@localhost",
}

// snapshotWork records the checkout at path and writes the pack of its
// objects that no remote holds to packPath. It does not change the
// checkout, its index or its refs.
func snapshotWork(ctx context.Context, path, packPath string) (Work, error) {
	w := Work{Path: path}
	head, err := gitOut(ctx, nil, path, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return w, err
	}
	w.Head = head
	w.Branch, _ = gitOut(ctx, nil, path, "symbolic-ref", "--short", "-q", "HEAD")

	tree, err := worktreeTree(ctx, path)
	if err != nil {
		return w, err
	}
	headTree, err := gitOut(ctx, nil, path, "rev-parse", head+"^{tree}")
	if err != nil {
		return w, err
	}
	w.Changed = tree != headTree

	date, err := gitOut(ctx, nil, path, "log", "-1", "--format=%cI", head)
	if err != nil {
		return w, err
	}
	env := append([]string{"GIT_AUTHOR_DATE=" + date, "GIT_COMMITTER_DATE=" + date}, snapshotIdentity...)
	w.Snapshot, err = gitOut(ctx, env, path, "commit-tree", tree, "-p", head, "-m", "bay backup")
	if err != nil {
		return w, err
	}

	count, err := gitOut(ctx, nil, path, "rev-list", "--count", head, "--not", "--remotes")
	if err != nil {
		return w, err
	}
	w.Unpushed, _ = strconv.Atoi(count)

	if err := writePack(ctx, path, w.Snapshot, packPath); err != nil {
		return w, err
	}
	w.Pack = filepath.Base(packPath)
	return w, nil
}

// worktreeTree writes the tree of every file in the checkout that git does
// not ignore, using a copy of the checkout's index so that the index
// itself is left as it is.
func worktreeTree(ctx context.Context, path string) (string, error) {
	indexPath, err := gitOut(ctx, nil, path, "rev-parse", "--path-format=absolute", "--git-path", "index")
	if err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp("", "bay-backup-index-*")
	if err != nil {
		return "", err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if src, err := os.Open(indexPath); err == nil {
		_, err = io.Copy(tmp, src)
		src.Close()
		if err != nil {
			tmp.Close()
			return "", err
		}
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	env := []string{"GIT_INDEX_FILE=" + tmpPath}
	if fi, err := os.Stat(tmpPath); err == nil && fi.Size() == 0 {
		// An empty file is not an index; git makes one when the file is
		// missing.
		_ = os.Remove(tmpPath)
	}
	if _, err := gitOut(ctx, env, path, "add", "-A"); err != nil {
		return "", err
	}
	return gitOut(ctx, env, path, "write-tree")
}

// writePack writes to packPath a pack of every object reachable from
// commit that no remote-tracking ref reaches.
func writePack(ctx context.Context, path, commit, packPath string) error {
	list := git.Command(ctx, "-C", path, "rev-list", "--objects", commit, "--not", "--remotes")
	var listErr bytes.Buffer
	list.Stderr = &listErr
	objects, err := list.StdoutPipe()
	if err != nil {
		return err
	}
	out, err := os.Create(packPath)
	if err != nil {
		return err
	}
	defer out.Close()
	pack := git.Command(ctx, "-C", path, "pack-objects", "-q", "--stdout")
	pack.Stdin = objects
	pack.Stdout = out
	var packErr bytes.Buffer
	pack.Stderr = &packErr
	if err := list.Start(); err != nil {
		return err
	}
	if err := pack.Run(); err != nil {
		_ = list.Wait()
		return fmt.Errorf("git pack-objects: %s: %w", strings.TrimSpace(packErr.String()), err)
	}
	if err := list.Wait(); err != nil {
		return fmt.Errorf("git rev-list: %s: %w", strings.TrimSpace(listErr.String()), err)
	}
	return out.Close()
}

// restoreWork makes the checkout of w at w.Path again, in the repository
// at repoPath: from the objects of the pack at packPath and of the
// repository's remote. Its files are left as they were when the copy was
// made, as changes to w.Head not yet staged. The note, when not empty,
// says why the checkout is not on its branch.
func restoreWork(ctx context.Context, w Work, repoPath, packPath string) (note string, err error) {
	if err := loadPack(ctx, repoPath, packPath); err != nil {
		return "", err
	}
	for _, c := range []string{w.Head, w.Snapshot} {
		if _, err := gitOut(ctx, nil, repoPath, "cat-file", "-e", c+"^{commit}"); err != nil {
			return "", fmt.Errorf("commit %s is in neither the copy nor the remote", short(c))
		}
	}
	switch w.Kind {
	case "home":
		if repoPath != w.Path {
			return "", fmt.Errorf("home checkout %s is not the dock's checkout %s", w.Path, repoPath)
		}
		if _, err := gitOut(ctx, nil, w.Path, "checkout", "-q", "--detach", w.Snapshot); err != nil {
			return "", err
		}
	default:
		if err := os.MkdirAll(filepath.Dir(w.Path), 0o755); err != nil {
			return "", err
		}
		if _, err := gitOut(ctx, nil, repoPath, "worktree", "add", "-q", "--detach", w.Path, w.Snapshot); err != nil {
			return "", err
		}
	}
	if _, err := gitOut(ctx, nil, w.Path, "reset", "-q", w.Head); err != nil {
		return "", err
	}
	if w.Branch == "" {
		return "", nil
	}
	return checkOutBranch(ctx, w), nil
}

// checkOutBranch puts the checkout of w back on its branch, keeping its
// files. A branch that points elsewhere is left alone, the checkout stays
// at w.Head with HEAD detached, and the note says so.
func checkOutBranch(ctx context.Context, w Work) (note string) {
	args := []string{"switch", "-q", w.Branch}
	if at, err := gitOut(ctx, nil, w.Path, "rev-parse", "-q", "--verify", "refs/heads/"+w.Branch); err != nil {
		args = []string{"switch", "-q", "-c", w.Branch}
	} else if at != w.Head {
		return fmt.Sprintf("branch %s is at %s, not %s; the checkout is at %s with HEAD detached", w.Branch, short(at), short(w.Head), short(w.Head))
	}
	if _, err := gitOut(ctx, nil, w.Path, args...); err != nil {
		return fmt.Sprintf("could not switch to branch %s (%v); the checkout is at %s with HEAD detached", w.Branch, err, short(w.Head))
	}
	return ""
}

// loadPack adds the objects of the pack at packPath to the repository.
func loadPack(ctx context.Context, repoPath, packPath string) error {
	f, err := os.Open(packPath)
	if err != nil {
		return err
	}
	defer f.Close()
	if fi, err := f.Stat(); err == nil && fi.Size() == 0 {
		return nil
	}
	cmd := git.Command(ctx, "-C", repoPath, "index-pack", "--stdin")
	cmd.Stdin = f
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	cmd.Stdout = io.Discard
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("git index-pack: %s: %w", strings.TrimSpace(stderr.String()), err)
	}
	return nil
}

// gitOut runs git in dir with env added, and returns its output trimmed.
func gitOut(ctx context.Context, env []string, dir string, args ...string) (string, error) {
	cmd := git.Command(ctx, append([]string{"-C", dir}, args...)...)
	cmd.Env = append(cmd.Env, env...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return "", fmt.Errorf("git %s: %s: %w", args[0], msg, err)
		}
		return "", fmt.Errorf("git %s: %w", args[0], err)
	}
	return strings.TrimSpace(stdout.String()), nil
}

func short(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}
