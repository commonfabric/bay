package engine

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/commonfabric/bay/internal/config"
	"github.com/commonfabric/bay/internal/manifest"
)

// worktreeFoldersFile lists every worktree folder named after an item that
// was given out, one path a line, beside the manifest. Lines are only added.
const worktreeFoldersFile = "worktree-folders"

// folderName matches an item's name that can name a folder. Claude names a
// project's folder after the worktree's path with "-" for each character that
// is no letter or digit, so two folders must differ in more than those.
var folderName = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

const maxFolderName = 100

// folderNamesOf returns the item to name a worktree's folder after, and the
// names that the folder must not have: the name of the repository's own
// folder, and those at the top of its tree. A program that finds one of them
// at the start of a path could take the worktree for that folder. The item is
// "" when it cannot name a folder or the names cannot be read.
func (e *Engine) folderNamesOf(repoPath, item string) (string, []string) {
	if len(item) > maxFolderName || !folderName.MatchString(item) {
		return "", nil
	}
	names, err := e.Git.TopLevelNames(repoPath)
	if err != nil {
		return "", nil
	}
	return item, append(names, filepath.Base(repoPath), filepath.Base(config.CanonicalPath(repoPath)))
}

// worktreeFolder returns the name of the folder in dir for a new worktree of
// the item, and records it. The name is the item's, or the item's with the
// first number from 2 up that makes one no worktree has or had and that is
// not in taken. closed holds the closed bays, or is nil when they cannot be
// read. The name is id, the new bay's, when item is "", or when an earlier
// use cannot be ruled out. The caller holds the lock under which bays are
// made.
func (e *Engine) worktreeFolder(dir, item, id string, taken []string, m, closed *manifest.Manifest) string {
	if item == "" || closed == nil {
		return id
	}
	// Two spellings of a path can name one folder. The folder of a closed
	// bay is gone, so links are followed in the path of its parent.
	parents := map[string]string{}
	key := func(path string) string {
		path = config.ExpandPath(path)
		if abs, err := filepath.Abs(path); err == nil {
			path = abs
		}
		parent := filepath.Dir(path)
		if _, ok := parents[parent]; !ok {
			parents[parent] = config.CanonicalPath(parent)
		}
		return strings.ToLower(filepath.Join(parents[parent], filepath.Base(path)))
	}
	used := map[string]bool{}
	for _, name := range taken {
		used[key(filepath.Join(dir, name))] = true
	}
	for _, bays := range []*manifest.Manifest{m, closed} {
		for _, dock := range bays.Docks {
			for _, bay := range dock.Bays {
				if bay.Path != "" {
					used[key(bay.Path)] = true
				}
			}
		}
	}
	list := filepath.Join(filepath.Dir(e.manifestPath), worktreeFoldersFile)
	data, err := os.ReadFile(list)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return id
	}
	for path := range strings.Lines(string(data)) {
		if path = strings.TrimSuffix(path, "\n"); path != "" {
			used[key(path)] = true
		}
	}
	name := item
	for n := 2; ; n++ {
		path := filepath.Join(dir, name)
		_, err := os.Lstat(path)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return id
		}
		if err != nil && !used[key(path)] && !manifest.IsBayID(name) && !manifest.IsReservedBayID(name) {
			if appendLine(list, path, data) != nil {
				return id
			}
			return name
		}
		name = fmt.Sprintf("%s-%d", item, n)
	}
}

// appendLine adds a line to the file, which holds data, and returns once it
// is on disk. The line does not join a last one that has no end.
func appendLine(path, line string, data []byte) error {
	if len(data) > 0 && data[len(data)-1] != '\n' {
		line = "\n" + line
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(f, line)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil || len(data) > 0 {
		return err
	}
	return syncFolder(filepath.Dir(path))
}
