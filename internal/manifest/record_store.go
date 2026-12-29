package manifest

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

// SchemaFile is the record's file that says what each of its files and
// fields means. Its presence marks a data folder whose record has moved
// out of manifest.json.
const SchemaFile = "schema.json"

// archiveName is the file name of the archive of closed bays, beside
// manifest.json, before the record moved.
const archiveName = "archive.json"

// store is where the manifest or archive at a path is kept.
type store struct {
	root   string // the record's folder; "" while manifest.json holds it
	closed bool   // the archive of closed bays, not the open docks
	items  string // docket's items folder, for the files kept there; set while writing
	// copying is set while bays' files move to docket's items: the old
	// files stay until whole.json names the new ones.
	copying bool
	// parsed, when set, takes the bays that a read found in docket's items,
	// so that decode does not parse their files again.
	parsed map[string]recordBay
	// useHints lets a read look for bays' files in docket's items only
	// where state.json says they are. A change looks at every item, so that
	// it also finds a second file of a bay, and removes it.
	useHints bool
}

// storeFor gives the store of the manifest or archive at path. A data
// folder with a record keeps both in the record; one without keeps each in
// its JSON file.
func storeFor(path string) store {
	root := filepath.Join(filepath.Dir(path), RecordDir)
	if _, err := os.Stat(filepath.Join(root, SchemaFile)); err != nil {
		return store{}
	}
	return store{root: root, closed: filepath.Base(path) == archiveName}
}

// WholeLockPath is the lock to hold, exclusively, so that nothing in the
// data folder of the manifest at path changes bay's record: the record's
// all.lock, or manifest.json's lock.
func WholeLockPath(path string) string {
	if s := storeFor(path); s.root != "" {
		return s.lockPath(allLock)
	}
	return path + ".lock"
}

// changedFile is the record's file whose change time is that of the last
// change to the record.
const changedFile = "changed"

// ChangedAt is when the record of the data folder of the manifest at path
// last changed: the change time of the record's file changed, or of the
// file at path while that holds the record. It fails when neither exists.
func ChangedAt(path string) (time.Time, error) {
	if s := storeFor(path); s.root != "" {
		path = filepath.Join(s.root, changedFile)
	}
	info, err := os.Stat(path)
	if err != nil {
		return time.Time{}, err
	}
	return info.ModTime(), nil
}

// allLock is the name of the record's lock that a change to the whole
// record takes exclusively.
const allLock = "all.lock"

// RecordLockPath is the path of the record's all.lock in the data folder
// of the manifest at path, whether or not that folder has a record.
func RecordLockPath(path string) string {
	return store{root: filepath.Join(filepath.Dir(path), RecordDir)}.lockPath(allLock)
}

// errRecordMoved means that, while an update waited for its lock, the
// record moved to the record folder, or a restore put back JSON files in
// place of the record folder.
var errRecordMoved = errors.New("the record moved")

// inStore runs inRecord when the data folder of the manifest or archive at
// path has a record, and inJSON when it has none. When either returns
// errRecordMoved, it looks again for the record and runs the one that now
// applies.
func inStore(path string, inRecord func(s store) error, inJSON func() error) error {
	for {
		var err error
		if s := storeFor(path); s.root != "" {
			err = inRecord(s)
		} else {
			err = inJSON()
		}
		if !errors.Is(err, errRecordMoved) {
			return err
		}
	}
}

// HasRecord reports whether the data folder of the manifest at path keeps
// its record in the record folder.
func HasRecord(path string) bool { return storeFor(path).root != "" }

// load reads every file of the store. A change can add or remove a file
// while it reads, so that one file names another that is not there; it
// then reads them all again.
func (s store) load() (*Manifest, recordFiles, error) {
	var err error
	for try := 0; try < 5; try++ {
		var m *Manifest
		var files recordFiles
		if m, files, err = s.loadOnce(); !errors.Is(err, errNoFile) {
			return m, files, err
		}
		time.Sleep(time.Duration(try+1) * 10 * time.Millisecond)
	}
	return nil, nil, err
}

func (s store) loadOnce() (*Manifest, recordFiles, error) {
	s.parsed = map[string]recordBay{}
	files, err := s.read()
	if err != nil {
		return nil, nil, err
	}
	var m *Manifest
	if s.closed {
		m, err = s.decodeClosed(files)
	} else {
		m, err = s.decode(files)
	}
	return m, files, err
}

// read reads the files of the store: those of the open docks, or the
// closed bays.
func (s store) read() (recordFiles, error) {
	files := recordFiles{}
	add := func(rel string) error {
		data, err := os.ReadFile(filepath.Join(s.root, rel))
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("reading the record: %w", err)
		}
		files[rel] = data
		return nil
	}
	if err := add(wholeFile); err != nil {
		return nil, err
	}
	if _, ok := files[wholeFile]; !ok {
		return nil, fmt.Errorf("the record has no %s", filepath.Join(s.root, wholeFile))
	}
	docks, err := os.ReadDir(filepath.Join(s.root, "docks"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("reading the record: %w", err)
	}
	if s.closed {
		for _, d := range docks {
			if d.IsDir() {
				if err := add(closedFile(d.Name())); err != nil {
					return nil, err
				}
			}
		}
		if err := s.addClosedTabs(files); err != nil {
			return nil, err
		}
		// Closed bays that moved to docket's items since whole.json was
		// read are in none of these files.
		if !s.movedAsIn(files) {
			return nil, fmt.Errorf("%w: closed bays moved while they were read", errNoFile)
		}
		return files, nil
	}
	for _, d := range docks {
		if !d.IsDir() {
			continue
		}
		if err := add(dockFile(d.Name())); err != nil {
			return nil, err
		}
		if err := add(stateFile(d.Name())); err != nil {
			return nil, err
		}
		bays, err := filepath.Glob(filepath.Join(s.root, dockDir(d.Name()), "bays", "*.json"))
		if err != nil {
			return nil, err
		}
		for _, b := range bays {
			rel, _ := filepath.Rel(s.root, b)
			if err := add(rel); err != nil {
				return nil, err
			}
		}
	}
	if err := s.addTabs(files); err != nil {
		return nil, err
	}
	return files, nil
}

// movedAsIn reports whether whole.json still names docket's items as files
// has it.
func (s store) movedAsIn(files recordFiles) bool {
	data, err := os.ReadFile(filepath.Join(s.root, wholeFile))
	if err != nil {
		return true
	}
	was, _ := s.itemsOf(files)
	is, _ := s.itemsOf(recordFiles{wholeFile: data})
	return was == is
}

// encode gives the files that hold m in this store, whose files are before
// now.
func (s store) encode(m *Manifest, before recordFiles) (recordFiles, error) {
	if s.closed {
		return s.encodeClosed(m, before)
	}
	return s.encodeOpen(m, before)
}

// inDock reports whether the file at rel belongs to the dock named dock.
func inDock(rel, dock string) bool {
	if _, ok := tabItem(rel); ok {
		of, _, _ := bayOf(rel)
		return of == dock
	}
	return strings.HasPrefix(rel, dockDir(dock)+string(filepath.Separator))
}

// write makes the store's files in scope match after, given what they
// were (before). Each file is written whole, by renaming a temporary file
// over it. The files of a dock are written before its dock.json, and
// whole.json last, so that a file names only files that exist. Files that
// go are removed after whole.json is written, so that a reader that finds
// a dock in whole.json finds its files.
func (s store) write(before, after recordFiles, scope func(rel string) bool) error {
	var removedDocks []string
	for rel := range before {
		if scope(rel) && filepath.Base(rel) == "dock.json" {
			if _, ok := after[rel]; !ok {
				removedDocks = append(removedDocks, filepath.Base(filepath.Dir(rel)))
			}
		}
	}

	if !s.copying {
		if err := s.moveChanged(before, after, scope); err != nil {
			return err
		}
	}

	rank := func(rel string) int {
		switch {
		case rel == wholeFile:
			return 2
		case filepath.Base(rel) == "dock.json":
			return 1
		}
		return 0
	}
	var changed []string
	for rel, data := range after {
		if !scope(rel) {
			continue
		}
		if old, ok := before[rel]; !ok || !bytes.Equal(old, data) {
			changed = append(changed, rel)
		}
	}
	slices.SortFunc(changed, func(a, b string) int {
		if ra, rb := rank(a), rank(b); ra != rb {
			return ra - rb
		}
		return strings.Compare(a, b)
	})
	for _, rel := range changed {
		if err := s.writeFile(rel, after[rel]); err != nil {
			return err
		}
	}

	var gone []string
	for rel := range before {
		if _, ok := after[rel]; !ok && scope(rel) {
			gone = append(gone, rel)
		}
	}
	slices.SortFunc(gone, func(a, b string) int {
		if ra, rb := rank(a), rank(b); ra != rb {
			return ra - rb
		}
		return strings.Compare(a, b)
	})
	for _, rel := range gone {
		if err := beforeStep(); err != nil {
			return err
		}
		if err := os.Remove(s.path(rel)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("removing %s: %w", rel, err)
		}
	}
	for _, dock := range removedDocks {
		_ = os.Remove(filepath.Join(s.root, dockDir(dock), "bays"))
		_ = os.Remove(filepath.Join(s.root, dockDir(dock)))
	}
	if len(changed)+len(gone)+len(removedDocks) > 0 {
		return s.touchChanged()
	}
	return nil
}

// touchChanged sets the change time of the record's file changed to now.
func (s store) touchChanged() error {
	path := filepath.Join(s.root, changedFile)
	now := time.Now()
	if err := os.Chtimes(path, now, now); err == nil {
		return nil
	}
	return os.WriteFile(path, nil, 0o644)
}

// writeFile writes one file of the record whole: a temporary file, made
// durable and renamed over the old one.
func (s store) writeFile(rel string, data []byte) error {
	path := s.path(rel)
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("writing %s: %w", rel, err)
	}
	if err := writeDurably(dir, path, data); err != nil {
		return fmt.Errorf("writing %s: %w", rel, err)
	}
	return nil
}

// beforeStep runs before each file of the record is written or removed. A
// test replaces it to stop a change part way.
var beforeStep = func() error { return nil }

// writeDurably writes data to path in dir by way of a temporary file in
// dir.
func writeDurably(dir, path string, data []byte) error {
	if err := beforeStep(); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".write-*")
	if err != nil {
		return err
	}
	_, err = tmp.Write(data)
	if err == nil {
		err = tmp.Chmod(0o644)
	}
	if err == nil {
		// fsync(2) hands the file to the drive; it does not empty the
		// drive's own cache.
		err = syscall.Fsync(int(tmp.Fd()))
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		os.Remove(tmp.Name())
		return err
	}
	if d, err := os.Open(dir); err == nil {
		_ = syscall.Fsync(int(d.Fd()))
		d.Close()
	}
	return nil
}

// --- locks ---

// The record's locks, in the folder locks of the record:
//
//   - all.lock: taken exclusively by a change to the whole record, and
//     shared by every other change, so that a change to the whole record
//     runs alone;
//   - items.lock: a change under a rule that spans docks;
//   - closed.lock: a change to closed bays, since those of several docks
//     can be in one item's file;
//   - open-<dock>.lock and closed-<dock>.lock: a change to one dock's open
//     or closed bays. closed-<dock>.lock is the only lock that a bay
//     program without closed.lock takes for closed bays.
//
// They are taken in that order, so that no two changes wait for each
// other.

// RecordLocksDir is the folder of the record's lock files.
const RecordLocksDir = "locks"

func (s store) lockPath(name string) string { return filepath.Join(s.root, RecordLocksDir, name) }

func (s store) dockLock(dock string) string {
	if s.closed {
		return s.lockPath("closed-" + dock + ".lock")
	}
	return s.lockPath("open-" + dock + ".lock")
}

// lock takes the locks named, in order, with how (syscall.LOCK_EX or
// LOCK_SH) for each, and gives a function that releases them all. It gives
// errRecordMoved when the record is gone once it has them.
func (s store) lock(wait time.Duration, paths []string, hows []int) (func(), error) {
	if err := os.MkdirAll(s.lockPath(""), 0o755); err != nil {
		return nil, fmt.Errorf("making the record's locks: %w", err)
	}
	var unlocks []func()
	release := func() {
		for i := len(unlocks) - 1; i >= 0; i-- {
			unlocks[i]()
		}
	}
	for i, p := range paths {
		unlock, err := lockFileHow(p, wait, hows[i])
		if err != nil {
			release()
			return nil, fmt.Errorf("acquiring %s: %w", filepath.Base(p), err)
		}
		unlocks = append(unlocks, unlock)
	}
	if _, err := os.Stat(filepath.Join(s.root, SchemaFile)); err != nil {
		release()
		if errors.Is(err, fs.ErrNotExist) {
			return nil, errRecordMoved
		}
		return nil, fmt.Errorf("reading the record: %w", err)
	}
	return release, nil
}

// --- updates in the record ---

// updateAll is LockedUpdateMaybeWithin for a data folder with a record.
func (s store) updateAll(path string, wait time.Duration, fn func(m *Manifest) (bool, error)) error {
	unlock, err := s.lock(wait, []string{s.lockPath(allLock)}, []int{syscall.LOCK_EX})
	if err != nil {
		return err
	}
	defer unlock()
	m, before, err := s.load()
	if err != nil {
		return err
	}
	changed, err := fn(m)
	if err != nil || !changed {
		return err
	}
	return s.save(path, m, before, func(string) bool { return true })
}

// updateDock is UpdateDockWithin for a data folder with a record. With
// items, it also takes the lock of the rules that span docks.
func (s store) updateDock(path, dock string, wait time.Duration, items bool, fn func(m *Manifest) (bool, error)) error {
	if err := checkFileName("dock", dock); err != nil {
		return err
	}
	paths := []string{s.lockPath(allLock)}
	hows := []int{syscall.LOCK_SH}
	if items {
		paths, hows = append(paths, s.lockPath("items.lock")), append(hows, syscall.LOCK_EX)
	}
	if s.closed {
		paths, hows = append(paths, s.lockPath("closed.lock")), append(hows, syscall.LOCK_EX)
	}
	paths, hows = append(paths, s.dockLock(dock)), append(hows, syscall.LOCK_EX)
	unlock, err := s.lock(wait, paths, hows)
	if err != nil {
		return err
	}
	defer unlock()
	m, before, err := s.load()
	if err != nil {
		return err
	}
	had := m.FindDock(dock) != nil
	changed, err := fn(m)
	if err != nil || !changed {
		return err
	}
	if !s.closed && !had && m.FindDock(dock) != nil {
		return fmt.Errorf("dock %s is new: a new dock is added by a change to the whole record", dock)
	}
	if !s.closed && had && m.FindDock(dock) == nil {
		return fmt.Errorf("dock %s is gone: a dock is removed by a change to the whole record", dock)
	}
	return s.save(path, m, before, func(rel string) bool { return s.closed || inDock(rel, dock) })
}

// WithRecordLock runs fn while nothing else changes the record beside the
// manifest at path.
func WithRecordLock(path string, fn func() error) error {
	s := storeFor(path)
	unlock, err := s.lock(0, []string{s.lockPath(allLock)}, []int{syscall.LOCK_EX})
	if err != nil {
		return err
	}
	defer unlock()
	return fn()
}

func isCrossDevice(err error) bool { return errors.Is(err, syscall.EXDEV) }

// withItems runs fn under the lock of the rules that span docks.
func (s store) withItems(fn func() error) error {
	unlock, err := s.lock(0, []string{s.lockPath(allLock), s.lockPath("items.lock")}, []int{syscall.LOCK_SH, syscall.LOCK_EX})
	if err != nil {
		return err
	}
	defer unlock()
	return fn()
}

// save writes the files of m that are in scope and differ from before,
// after a copy of the whole record as it was before is kept in the
// backups folder.
func (s store) save(path string, m *Manifest, before recordFiles, scope func(rel string) bool) error {
	for i := range m.Docks {
		AssignBayIDs(&m.Docks[i])
	}
	ensureV7Defaults(m)
	after, err := s.encode(m, before)
	if err != nil {
		return err
	}
	if !s.closed {
		backupRecordIfNeeded(path, func() (*Manifest, error) { return s.decode(before) })
	}
	s.items, _ = s.itemsOf(before)
	return s.write(before, after, scope)
}

// loadStore reads the manifest or archive at path from its store: the
// record, or the JSON file at path.
func loadStore(path string) (*Manifest, error) {
	s := storeFor(path)
	if s.root == "" {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("reading manifest: %w", err)
		}
		if !IsMovedNotice(data) {
			return Parse(data)
		}
		if s = storeFor(path); s.root == "" {
			return nil, fmt.Errorf("%s says the record moved, but %s has no %s", path, RecordDir, SchemaFile)
		}
	}
	s.useHints = true
	m, _, err := s.load()
	return m, err
}
