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
	id, _, err := e.reserveBay("", "", nil)
	return id, err
}

// reserveBay is reserveBayID for a bay with a worktree in the directory dir.
// It also returns the name of the worktree's folder, as worktreeFolder gives
// it for the item and the names that are not free.
func (e *Engine) reserveBay(dir, item string, taken []string) (id, folder string, err error) {
	err = manifest.WithItemsLock(e.manifestPath, func() error {
		m, err := e.LoadManifest()
		if err != nil {
			return err
		}
		next, err := e.readBayNumber(m)
		if err != nil {
			return err
		}
		// The stored number can be too low: a person set it, the whole data
		// folder was restored, or an older program made a bay.
		next = max(next, highestBayNumber(m)+1)
		archive, err := manifest.LoadArchive(e.archivePath)
		if err == nil {
			next = max(next, highestBayNumber(archive)+1)
		} else if errors.Is(err, fs.ErrNotExist) {
			archive = &manifest.Manifest{}
		} else {
			archive = nil
			fmt.Fprintf(os.Stderr, "bay: closed bays were not checked for bay numbers: %v\n", e.archiveProblem(err))
		}
		items, err := e.itemNumbers(next)
		if err != nil {
			fmt.Fprintf(os.Stderr, "bay: some items were not checked for bay numbers: %v\n", err)
		}
		next = max(next, items+1)
		for e.bayNumberInUse(m, next) {
			next++
		}
		if next > maxBayNumber {
			return fmt.Errorf("%s holds a number past the last one, b%d", e.bayNumberPath(), maxBayNumber)
		}
		if err := writeBayNumber(e.bayNumberPath(), next+1); err != nil {
			return fmt.Errorf("storing the next bay number: %w", err)
		}
		id = bayIDFor(next)
		folder = e.worktreeFolder(dir, item, id, taken, m, archive)
		return nil
	})
	return id, folder, err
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
	text := strings.TrimSpace(string(data))
	n, err := strconv.Atoi(text)
	if err != nil || n < manifest.FirstBayNumber || strconv.Itoa(n) != text {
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
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	return syncFolder(filepath.Dir(path))
}

// syncFolder returns once the names in the folder are on disk.
func syncFolder(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}

// highestBayNumber is the highest number among the bays' IDs, or 0.
func highestBayNumber(m *manifest.Manifest) int {
	highest := 0
	for _, dock := range m.Docks {
		for _, bay := range dock.Bays {
			if n, ok := manifest.BayNumber(bay.ID); ok && n <= maxBayNumber {
				highest = max(highest, n)
			}
		}
	}
	return highest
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

// bayWord matches a bay ID in an item's text. A commit hash is too long to
// match.
var bayWord = regexp.MustCompile(`\bb([1-9][0-9]{3,4})\b`)

// maxBayNumberLead is how far above bay's own files a number in an item can
// be and still be believed.
const maxBayNumberLead = 1000

// rebuildBayNumber is one more than the highest number in the manifest, the
// archive, the worktree folders and docket's items. A source that cannot be
// read, or items that name bays when bay's own records are gone, is an error
// that says how to set the number by hand.
func (e *Engine) rebuildBayNumber(m *manifest.Manifest) (int, error) {
	next, where := manifest.FirstBayNumber, ""
	see := func(n int, ok bool, source string) {
		if ok && n >= next {
			next, where = n+1, source
		}
	}
	var problems []error
	dirs := map[string]bool{}
	known := false // bay's records hold some bay
	seeManifest := func(m *manifest.Manifest, source string) {
		for _, dock := range m.Docks {
			if dock.Path != "" || dock.WorktreeDir != "" {
				dirs[dock.EffectiveWorktreeDir()] = true
			}
			for _, bay := range dock.Bays {
				known = known || !manifest.IsHomeBay(&bay)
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
		problems = append(problems, e.archiveProblem(err))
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

	items, err := e.itemNumbers(next)
	if err != nil {
		problems = append(problems, err)
	}
	if items >= manifest.FirstBayNumber && !known {
		problems = append(problems, fmt.Errorf("bay's own records hold no bay, but items name bays up to b%d", items))
	}
	see(items, items > 0, "an item")
	if len(problems) > 0 {
		found := ""
		if next > manifest.FirstBayNumber && next <= maxBayNumber {
			found = fmt.Sprintf("The highest number found is b%d. A bay that was not found may have a higher one.\n", next-1)
		}
		return 0, fmt.Errorf(`bay did not make a bay, so that it does not give an old bay's number to a new one.
%s, which holds the next bay number, is missing. Bay could not work the number out again:
%s
%sTo go on, do one of these:
- repair what is named above, and run the command again; or
- write a number above every bay's, closed ones included, to the missing file, and run the command again:
  echo <number> > %s`, e.bayNumberPath(), indentLines(errors.Join(problems...)), found, quoteArgs([]string{e.bayNumberPath()})[0])
	}
	return next, nil
}

// archiveProblem says that the file of closed bays cannot be read, and why.
func (e *Engine) archiveProblem(err error) error {
	reason := strings.TrimPrefix(err.Error(), "parsing manifest: ")
	return fmt.Errorf("the record of closed bays, %s, cannot be read: %s", e.archivePath, reason)
}

// indentLines is the error's text with each line indented.
func indentLines(err error) string {
	return "  " + strings.ReplaceAll(err.Error(), "\n", "\n  ")
}

// bayRef matches a stored field that names a bay, such as a question's bay.
var bayRef = regexp.MustCompile(`"[A-Za-z0-9_.-]+[/:]b([1-9][0-9]{3,4})"`)

// itemNumbers is the highest number that docket's items name, or 0. A stored
// reference counts whatever its size. Text counts when it is less than
// maxBayNumberLead above next or the highest reference: text can name a bay
// that never was, as a limit or an example does. The error joins those of
// the items that cannot be read, and the number is that of the rest.
func (e *Engine) itemNumbers(next int) (int, error) {
	if e.DocketState == "" {
		return 0, nil
	}
	var files [][]byte
	err := eachItemFile(e.DocketState, func(_ string, data []byte) { files = append(files, data) })
	highest := 0
	see := func(match []byte, limit int) {
		if n, err := strconv.Atoi(string(match)); err == nil && n >= manifest.FirstBayNumber && n < limit {
			highest = max(highest, n)
		}
	}
	for _, data := range files {
		for _, match := range bayRef.FindAllSubmatch(data, -1) {
			see(match[1], maxBayNumber+1)
		}
	}
	limit := max(next, highest+1) + maxBayNumberLead
	for _, data := range files {
		for _, match := range bayWord.FindAllSubmatch(data, -1) {
			see(match[1], limit)
		}
	}
	return highest, err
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
