package engine

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"

	"github.com/commonfabric/bay/internal/manifest"
)

// reserveBayID takes the next bay number and stores the one after it in the
// manifest before anything is made for the bay. A number whose bay is then
// not created stays unused.
func (e *Engine) reserveBayID() (string, error) {
	var id string
	err := e.withManifest(func(m *manifest.Manifest) error {
		n, err := e.nextBayNumber(m)
		if err != nil {
			return err
		}
		id = fmt.Sprintf("%s%d", manifest.CurrentBayIDPrefix, n)
		m.NextBayNumber = n + 1
		return nil
	})
	return id, err
}

// nextBayNumber is the larger of the manifest's counter and one more than
// the highest number found in the manifest, the archive, the worktree
// folders and docket's items. A manifest restored from a backup, or written
// by a bay that does not know the counter, therefore gives out no number
// that any of them holds.
//
// An archive, folder or item that cannot be read is an error when the
// manifest has no counter, and is passed over when it has one.
func (e *Engine) nextBayNumber(m *manifest.Manifest) (int, error) {
	next := max(m.NextBayNumber, manifest.FirstBayNumber)
	see := func(n int, ok bool) {
		if ok && n >= next && n <= manifest.MaxBayNumber {
			next = n + 1
		}
	}
	var problems []error

	seeManifest := func(m *manifest.Manifest) {
		for _, dock := range m.Docks {
			for _, bay := range dock.Bays {
				see(manifest.BayNumber(bay.ID))
				see(manifest.BayNumber(filepath.Base(bay.Path)))
			}
		}
	}
	seeManifest(m)

	archive, err := manifest.LoadArchive(e.archivePath)
	switch {
	case err == nil:
		seeManifest(archive)
	case !errors.Is(err, fs.ErrNotExist):
		problems = append(problems, fmt.Errorf("archive: %w", err))
	}

	for _, dock := range m.Docks {
		if dock.Path == "" && dock.WorktreeDir == "" {
			continue
		}
		entries, err := os.ReadDir(dock.EffectiveWorktreeDir())
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			problems = append(problems, err)
		}
		for _, entry := range entries {
			see(manifest.BayNumber(entry.Name()))
		}
	}

	if e.DocketState != "" {
		// Items are partly free text, which can name a bay that never
		// was. A number far above what bay holds is not taken from it.
		limit := next + maxItemLead
		if err := seeItems(e.DocketState, func(n int, ok bool) { see(n, ok && n < limit) }); err != nil {
			problems = append(problems, err)
		}
	}

	if m.NextBayNumber == 0 && len(problems) > 0 {
		return 0, fmt.Errorf("the manifest has no next bay number, and it cannot be worked out: %w", errors.Join(problems...))
	}
	if next > manifest.MaxBayNumber {
		return 0, fmt.Errorf("no bay number is left below %d", manifest.MaxBayNumber)
	}
	return next, nil
}

// maxItemLead is how far above the numbers in bay's own files a number in
// an item can be and still count as given out.
const maxItemLead = 1000

// bayRefPattern matches a bay written with its dock, loom/b1043 or
// loom:b1043. A word such as b1234567 in a commit hash is not matched
// without the dock.
var bayRefPattern = regexp.MustCompile(`[A-Za-z0-9_.-]+[/:]b([1-9][0-9]{3,5})\b`)

// seeItems calls see for each bay number that docket's items refer to, in
// their stored fields and in their records.
func seeItems(stateDir string, see func(int, bool)) error {
	dirs, err := os.ReadDir(filepath.Join(stateDir, "items"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, dir := range dirs {
		for _, name := range []string{"item.json", "record.md"} {
			data, err := os.ReadFile(filepath.Join(stateDir, "items", dir.Name(), name))
			if errors.Is(err, fs.ErrNotExist) || !dir.IsDir() {
				continue
			}
			if err != nil {
				return err
			}
			for _, match := range bayRefPattern.FindAllSubmatch(data, -1) {
				n, err := strconv.Atoi(string(match[1]))
				see(n, err == nil)
			}
		}
	}
	return nil
}
