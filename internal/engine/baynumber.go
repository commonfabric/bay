package engine

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/commonfabric/bay/internal/manifest"
)

// bayNumberFile holds the number the next bay gets, over all docks, beside
// the manifest. It is the only record of it: the manifest's backups do not
// hold it, and restoring one does not change it.
const bayNumberFile = "next-bay-number"

func (e *Engine) bayNumberPath() string {
	return filepath.Join(filepath.Dir(e.manifestPath), bayNumberFile)
}

// reserveBayID takes the next bay number and stores the one after it, before
// anything is made for the bay. A number whose bay is then not created stays
// unused.
func (e *Engine) reserveBayID() (string, error) {
	var id string
	err := manifest.WithLock(e.manifestPath, func() error {
		m, err := e.LoadManifest()
		if err != nil {
			return err
		}
		next, err := e.readBayNumber(m)
		if err != nil {
			return err
		}
		for e.bayNumberInUse(m, next) {
			next++
		}
		if next > maxBayNumber {
			return fmt.Errorf("bay numbers have run out at b%d", maxBayNumber)
		}
		if err := writeBayNumber(e.bayNumberPath(), next+1); err != nil {
			return fmt.Errorf("storing the next bay number: %w", err)
		}
		id = bayIDFor(next)
		return nil
	})
	return id, err
}

func bayIDFor(n int) string {
	return manifest.CurrentBayIDPrefix + strconv.Itoa(n)
}

// readBayNumber reads the stored number, or works it out when there is none.
func (e *Engine) readBayNumber(m *manifest.Manifest) (int, error) {
	path := e.bayNumberPath()
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return e.rebuildBayNumber(m)
	}
	if err != nil {
		return 0, err
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || n < manifest.FirstBayNumber {
		return 0, fmt.Errorf("%s holds %q, not a bay number: delete it to have the number worked out again", path, data)
	}
	return n, nil
}

// writeBayNumber replaces the file in one step, and returns once the number
// is on disk.
func writeBayNumber(path string, n int) error {
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(f, n)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// bayNumberInUse reports whether a bay has the number's ID or a dock has a
// folder of that name.
func (e *Engine) bayNumberInUse(m *manifest.Manifest, n int) bool {
	id := bayIDFor(n)
	for i := range m.Docks {
		dock := &m.Docks[i]
		if dock.FindBayByID(id) != nil {
			return true
		}
		if dock.Path == "" && dock.WorktreeDir == "" {
			continue
		}
		if _, err := os.Lstat(filepath.Join(dock.EffectiveWorktreeDir(), id)); err == nil {
			return true
		}
	}
	return false
}

// maxBayNumber is the last number given out. An ID up to it is shorter than
// an abbreviated commit hash, so that the two are told apart in text.
const maxBayNumber = 99999

// bayWord matches a bay ID in an item's text, and no commit hash.
var bayWord = regexp.MustCompile(`\bb([1-9][0-9]{3,4})\b`)

// maxBayNumberLead is how far above bay's own files a number in an item can
// be and still be believed.
const maxBayNumberLead = 1000

// rebuildBayNumber is one more than the highest number in the manifest, the
// archive, the worktree folders and docket's items. A source that cannot be
// read, or a number that is not credible, is an error that says how to set
// the number by hand.
func (e *Engine) rebuildBayNumber(m *manifest.Manifest) (int, error) {
	next, where := manifest.FirstBayNumber, ""
	see := func(n int, ok bool, source string) {
		if ok && n >= next {
			next, where = n+1, source
		}
	}
	var problems []error
	dirs := map[string]bool{}
	seeManifest := func(m *manifest.Manifest, source string) {
		for _, dock := range m.Docks {
			if dock.Path != "" || dock.WorktreeDir != "" {
				dirs[dock.EffectiveWorktreeDir()] = true
			}
			for _, bay := range dock.Bays {
				n, ok := manifest.BayNumber(bay.ID)
				see(n, ok, source)
				if bay.Type == manifest.BayTypeWorktree && bay.Path != "" {
					dirs[filepath.Dir(bay.Path)] = true
				}
			}
		}
	}
	seeManifest(m, "the manifest")
	archive, err := manifest.LoadArchive(e.archivePath)
	if err == nil {
		seeManifest(archive, "the archive")
	} else if !errors.Is(err, fs.ErrNotExist) {
		problems = append(problems, fmt.Errorf("archive: %w", err))
	}
	for dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			problems = append(problems, err)
		}
		for _, entry := range entries {
			n, ok := manifest.BayNumber(entry.Name())
			see(n, ok, filepath.Join(dir, entry.Name()))
		}
	}
	if next > maxBayNumber {
		problems = append(problems, fmt.Errorf("%s has a number that is not credible", where))
	}

	limit := next + maxBayNumberLead
	if e.DocketState != "" {
		err := eachItemFile(e.DocketState, func(path string, data []byte) {
			for _, match := range bayWord.FindAllSubmatch(data, -1) {
				n, err := strconv.Atoi(string(match[1]))
				if n >= limit {
					problems = append(problems, fmt.Errorf("%s names b%d, far above any bay", path, n))
				}
				see(n, err == nil && n >= manifest.FirstBayNumber, path)
			}
		})
		if err != nil {
			problems = append(problems, err)
		}
	}
	if len(problems) > 0 {
		return 0, fmt.Errorf("the next bay number is not stored, and cannot be worked out:\n%w\nwrite a number above every bay's to %s", errors.Join(problems...), e.bayNumberPath())
	}
	return next, nil
}

// eachItemFile calls see with the stored fields and the record of every
// docket item, and returns the errors of those that cannot be read.
func eachItemFile(stateDir string, see func(path string, data []byte)) error {
	dirs, err := os.ReadDir(filepath.Join(stateDir, "items"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var errs []error
	for _, dir := range dirs {
		if !dir.IsDir() {
			continue
		}
		for _, name := range []string{"item.json", "record.md"} {
			path := filepath.Join(stateDir, "items", dir.Name(), name)
			data, err := os.ReadFile(path)
			if err == nil {
				see(path, data)
			} else if !errors.Is(err, fs.ErrNotExist) {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}
