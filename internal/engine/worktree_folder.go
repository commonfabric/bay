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

// folderName matches an item's name that can name a folder.
var folderName = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,99}$`)

// worktreeFolder returns the name of the folder in dir for a new worktree of
// the item, and records it. The name is the item's, or the item's with the
// first number from 2 up that makes one no worktree has or had. closed holds
// the closed bays, or is nil when they cannot be read. The name is id, the
// new bay's, when there is no item, or when an earlier use cannot be ruled
// out. The caller holds the lock under which bays are made.
func (e *Engine) worktreeFolder(dir, item, id string, m, closed *manifest.Manifest) string {
	if !folderName.MatchString(item) || closed == nil {
		return id
	}
	// A file system can take two spellings of a name as one.
	key := func(path string) string { return strings.ToLower(filepath.Clean(path)) }
	used := map[string]bool{}
	for _, bays := range []*manifest.Manifest{m, closed} {
		for _, dock := range bays.Docks {
			for _, bay := range dock.Bays {
				used[key(config.ExpandPath(bay.Path))] = true
			}
		}
	}
	list := filepath.Join(filepath.Dir(e.manifestPath), worktreeFoldersFile)
	data, err := os.ReadFile(list)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return id
	}
	for path := range strings.Lines(string(data)) {
		used[key(strings.TrimSuffix(path, "\n"))] = true
	}
	name := item
	for n := 2; ; n++ {
		path := filepath.Join(dir, name)
		_, err := os.Lstat(path)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return id
		}
		if err != nil && !used[key(path)] && !manifest.IsBayID(name) && !manifest.IsReservedBayID(name) {
			if appendLine(list, path) != nil {
				return id
			}
			return name
		}
		name = fmt.Sprintf("%s-%d", item, n)
	}
}

// appendLine adds a line to the file, and returns once it is on disk.
func appendLine(path, line string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(f, line)
	return errors.Join(err, f.Sync(), f.Close())
}
