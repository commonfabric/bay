package manifest

import (
	"archive/tar"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// A bay that works on a docket item has its file in that item's folder:
//
//	<docket's items>/<item id>/tabs/<dock>-<bay id>.json
//
// The folder it is in says which item the bay works on, and nothing else
// does. The file is a bay file without its item, and with two more fields:
// the bay's dock, and the id of the record it belongs to. A bay with no
// item, or whose item docket does not have, keeps its file in the record's
// folder.
//
// whole.json holds the place of docket's items folder, relative to the
// record's folder, once the bays' files have moved there. A file in an
// item's folder that gives another record's id is left alone.
//
// The closed bays of an item are in one file, tabs/closed.json; see
// closed_tabs.go.
//
// In a recordFiles, such a file has the path items/<item id>/tabs/<name>.

const (
	itemsPrefix = "items" + string(filepath.Separator)
	tabsDir     = "tabs"
	// tabsFormat is the format of a whole.json that gives the place of
	// docket's items.
	tabsFormat = 2
)

// ErrNoItems means that the folder of docket's items, which holds the
// files of the bays that have an item, is not where the record says.
var ErrNoItems = errors.New("docket's items are not where bay's record says")

func tabFile(item, dock, id string) string {
	return filepath.Join("items", item, tabsDir, dock+"-"+id+".json")
}

// tabItem gives the item folder of the tab file at rel, and whether rel is
// one.
func tabItem(rel string) (string, bool) {
	parts := strings.Split(rel, string(filepath.Separator))
	if len(parts) != 4 || parts[0] != "items" || parts[2] != tabsDir {
		return "", false
	}
	return parts[1], true
}

// bayOf gives the dock and the bay id of the bay file at rel, in the
// record's folder or in an item's.
func bayOf(rel string) (dock, id string, ok bool) {
	parts := strings.Split(rel, string(filepath.Separator))
	if len(parts) != 4 {
		return "", "", false
	}
	name, isJSON := strings.CutSuffix(parts[3], ".json")
	switch {
	case !isJSON:
		return "", "", false
	case parts[0] == "docks" && parts[2] == "bays":
		return parts[1], name, true
	case parts[0] == "items" && parts[2] == tabsDir:
		// A dock's name can have hyphens; the id of a bay with a tab file
		// has none.
		k := strings.LastIndex(name, "-")
		if k <= 0 {
			return "", "", false
		}
		return name[:k], name[k+1:], true
	}
	return "", "", false
}

// itemsOf gives the folder of docket's items that files' whole.json names,
// or "" when the bays' files have not moved there, and the record's id.
func (s store) itemsOf(files recordFiles) (dir, id string) {
	var whole recordWhole
	if json.Unmarshal(files[wholeFile], &whole) != nil {
		return "", ""
	}
	if whole.Items == "" {
		return "", whole.ID
	}
	return filepath.Join(realDir(s.root), filepath.FromSlash(whole.Items)), whole.ID
}

// realDir is dir with its symbolic links followed, or dir when that fails.
func realDir(dir string) string {
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		return real
	}
	return dir
}

// path is where the store's file rel is.
func (s store) path(rel string) string {
	if in, ok := strings.CutPrefix(rel, itemsPrefix); ok {
		return filepath.Join(s.items, in)
	}
	return filepath.Join(s.root, rel)
}

// readItems lists the folder of docket's items.
func readItems(items string) ([]fs.DirEntry, error) {
	folders, err := os.ReadDir(items)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%w (%s); a copy of bay's data folder needs a copy of docket's at the same place beside it", ErrNoItems, items)
	}
	if err != nil {
		return nil, fmt.Errorf("reading the record: %w", err)
	}
	return folders, nil
}

// addTabs adds to files the record's bay files that are in the folders of
// docket's items.
func (s store) addTabs(files recordFiles) error {
	items, id := s.itemsOf(files)
	if items == "" {
		return nil
	}
	if s.useHints && s.addHinted(files, items, id) {
		return nil
	}
	folders, err := readItems(items)
	if err != nil {
		return err
	}
	for _, folder := range folders {
		tabs, err := os.ReadDir(filepath.Join(items, folder.Name(), tabsDir))
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) || !folder.IsDir() {
				continue
			}
			return fmt.Errorf("reading the record: %w", err)
		}
		for _, tab := range tabs {
			rel := filepath.Join("items", folder.Name(), tabsDir, tab.Name())
			if _, _, ok := bayOf(rel); !ok || strings.HasPrefix(tab.Name(), ".") {
				continue
			}
			if _, err := s.addTab(files, items, id, rel); err != nil {
				return err
			}
		}
	}
	return nil
}

// addTab adds to files the tab file rel of docket's items, when it is there
// and belongs to the record id. It reports whether it added it.
func (s store) addTab(files recordFiles, items, id, rel string) (bool, error) {
	data, err := os.ReadFile(filepath.Join(items, strings.TrimPrefix(rel, itemsPrefix)))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("reading the record: %w", err)
	}
	var rb recordBay
	if err := json.Unmarshal(data, &rb); err != nil {
		return false, fmt.Errorf("reading %s: %w", rel, err)
	}
	if rb.Record != id {
		return false, nil
	}
	if err := checkFormat(rel, rb.Format); err != nil {
		return false, err
	}
	files[rel] = data
	if s.parsed != nil {
		s.parsed[rel] = rb
	}
	return true, nil
}

// addHinted adds the tab files that the docks' state.json files say where
// to find. It reports whether each bay that dock.json names then has a
// file; when not, every item's folder must be looked at.
func (s store) addHinted(files recordFiles, items, id string) bool {
	var whole recordWhole
	if get(files, wholeFile, &whole) != nil {
		return false
	}
	for _, dock := range whole.Docks {
		var rd recordDock
		var st recordState
		if get(files, dockFile(dock), &rd) != nil || get(files, stateFile(dock), &st) != nil {
			return false
		}
		for _, bay := range rd.Bays {
			folder := st.Bays[bay].ItemFolder
			if folder == "" {
				if _, ok := files[bayFile(dock, bay)]; !ok {
					return false
				}
				continue
			}
			if checkFileName("item folder", folder) != nil {
				return false
			}
			if ok, err := s.addTab(files, items, id, tabFile(folder, dock, bay)); err != nil || !ok {
				return false
			}
		}
	}
	return true
}

// docketItem is the part of a docket item's file that names it.
type docketItem struct {
	Name    string   `json:"name"`
	Aliases []string `json:"aliases"`
}

func readItem(items, folder string) (docketItem, error) {
	var item docketItem
	data, err := os.ReadFile(filepath.Join(items, folder, "item.json"))
	if err == nil {
		err = json.Unmarshal(data, &item)
	}
	if err == nil && item.Name == "" {
		err = fmt.Errorf("item %s has no name", folder)
	}
	return item, err
}

// readItemName reads the name of the item in folder. It stops reading the
// item's file at the name, since the file also holds every question of the
// item.
func readItemName(items, folder string) (string, error) {
	f, err := os.Open(filepath.Join(items, folder, "item.json"))
	if err != nil {
		return "", err
	}
	defer f.Close()
	dec := json.NewDecoder(f)
	if t, err := dec.Token(); err != nil {
		return "", err
	} else if t != json.Delim('{') {
		return "", fmt.Errorf("item %s is not an object", folder)
	}
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return "", err
		}
		if key == "name" {
			var name string
			err := dec.Decode(&name)
			if err == nil && name == "" {
				break
			}
			return name, err
		}
		var skipped json.RawMessage
		if err := dec.Decode(&skipped); err != nil {
			return "", err
		}
	}
	return "", fmt.Errorf("item %s has no name", folder)
}

// itemFolders finds items by name, and names by folder. It reads each
// item's file once at most for each.
type itemFolders struct {
	items  string
	names  map[string]string
	byName map[string]string
}

// name is the name of the item in folder, or the folder's name when the
// item's file cannot be read.
func (f *itemFolders) name(folder string) string {
	name, ok := f.names[folder]
	if !ok {
		var err error
		if name, err = readItemName(f.items, folder); err != nil {
			name = folder
		}
		if f.names == nil {
			f.names = map[string]string{}
		}
		f.names[folder] = name
	}
	return name
}

// find gives the folder of the item that name names now, or named before
// a rename.
func (f *itemFolders) find(name string) (string, bool) {
	if f.byName == nil {
		f.byName = map[string]string{}
		old := map[string]string{}
		folders, _ := os.ReadDir(f.items)
		for _, folder := range folders {
			item, err := readItem(f.items, folder.Name())
			if err != nil {
				continue
			}
			f.byName[item.Name] = folder.Name()
			for _, alias := range item.Aliases {
				old[alias] = folder.Name()
			}
		}
		for alias, folder := range old {
			if _, ok := f.byName[alias]; !ok {
				f.byName[alias] = folder
			}
		}
	}
	folder, ok := f.byName[name]
	return folder, ok
}

// decode builds the manifest that files hold. Where a bay has more than
// one file, one in an item's folder counts before the one in the record's
// folder, and of several in items' folders the one whose item was set
// last.
func (s store) decode(files recordFiles) (*Manifest, error) {
	items, _ := s.itemsOf(files)
	if items == "" {
		return decodeRecord(files, nil)
	}
	var rels []string
	for rel := range files {
		if _, ok := tabItem(rel); ok {
			rels = append(rels, rel)
		}
	}
	slices.Sort(rels)
	folders := itemFolders{items: items}
	tabs := map[string]recordBay{}
	for _, rel := range rels {
		dock, id, _ := bayOf(rel)
		rb, ok := s.parsed[rel]
		if !ok {
			if err := get(files, rel, &rb); err != nil {
				return nil, err
			}
		}
		at := bayFile(dock, id)
		if other, ok := tabs[at]; ok && rb.ItemSince <= other.ItemSince {
			continue
		}
		folder, _ := tabItem(rel)
		rb.Item = folders.name(folder)
		tabs[at] = rb
	}
	return decodeRecord(files, tabs)
}

// encodeOpen gives the files that hold m's open docks, with the file of
// each bay that has an item in that item's folder. before are the store's
// files now.
func (s store) encodeOpen(m *Manifest, before recordFiles) (recordFiles, error) {
	files, err := encodeRecord(m)
	if err != nil {
		return nil, err
	}
	items, record := s.itemsOf(before)
	var was, whole recordWhole
	_ = json.Unmarshal(before[wholeFile], &was)
	if err := get(files, wholeFile, &whole); err != nil {
		return nil, err
	}
	whole.ID, whole.Items = was.ID, was.Items
	if items != "" {
		whole.Format = tabsFormat
	}
	if err := put(files, wholeFile, whole); err != nil {
		return nil, err
	}
	if items == "" {
		return files, nil
	}

	now := map[string][]string{} // the item folders a bay has files in now
	for rel := range before {
		if folder, ok := tabItem(rel); ok {
			dock, id, _ := bayOf(rel)
			now[bayFile(dock, id)] = append(now[bayFile(dock, id)], folder)
		}
	}
	folders := itemFolders{items: items}
	for i := range m.Docks {
		d := &m.Docks[i]
		var st recordState
		if err := get(files, stateFile(d.Name), &st); err != nil {
			return nil, err
		}
		for j := range d.Bays {
			b := &d.Bays[j]
			if b.Item == "" || strings.Contains(b.ID, "-") {
				continue
			}
			at := bayFile(d.Name, b.ID)
			folder, ok := "", false
			for _, f := range now[at] {
				if folders.name(f) == b.Item {
					folder, ok = f, true
				}
			}
			if !ok {
				if folder, ok = folders.find(b.Item); !ok {
					continue
				}
			}
			var rb recordBay
			if err := get(files, at, &rb); err != nil {
				return nil, err
			}
			rb.Item, rb.Dock, rb.Record = "", d.Name, record
			if err := put(files, tabFile(folder, d.Name, b.ID), rb); err != nil {
				return nil, err
			}
			delete(files, at)
			if st.Bays == nil {
				st.Bays = map[string]recordBayState{}
			}
			bs := st.Bays[b.ID]
			bs.ItemFolder = folder
			st.Bays[b.ID] = bs
		}
		if err := put(files, stateFile(d.Name), st); err != nil {
			return nil, err
		}
	}
	return files, nil
}

// moveChanged renames each bay file that after has at another place than
// before, so that at no time a bay has two files, or none.
func (s store) moveChanged(before, after recordFiles, scope func(rel string) bool) error {
	from := map[string]string{}
	for rel := range before {
		if dock, id, ok := bayOf(rel); ok && scope(rel) {
			if _, stays := after[rel]; !stays {
				from[bayFile(dock, id)] = rel
			}
		}
	}
	for rel := range after {
		dock, id, ok := bayOf(rel)
		if !ok || !scope(rel) {
			continue
		}
		old, moves := from[bayFile(dock, id)]
		if _, there := before[rel]; there || !moves {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(s.path(rel)), 0o755); err != nil {
			return fmt.Errorf("moving %s: %w", old, err)
		}
		err := os.Rename(s.path(old), s.path(rel))
		if err != nil && !errors.Is(err, fs.ErrNotExist) && !isCrossDevice(err) {
			return fmt.Errorf("moving %s: %w", old, err)
		}
	}
	return nil
}

// beforeTabsFile keeps, in bay's data folder, the files of bay's record,
// under bay/, and of docket's folder, under docket/, as they were before the
// bays' files moved.
const beforeTabsFile = "before-item-tabs.tar.gz"

// ErrDocketBusy means that the bays' files were not moved, because a docket
// command held docket's lock.
var ErrDocketBusy = errors.New("a docket command is changing docket's files")

// keepBefore writes beforeTabsFile in dataDir. The caller holds the record's
// lock and docket's.
func keepBefore(dataDir, docketDir string) error {
	path := filepath.Join(dataDir, beforeTabsFile)
	tmp, err := os.CreateTemp(dataDir, ".write-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	zw := gzip.NewWriter(tmp)
	tw := tar.NewWriter(zw)
	add := func(name, file string) error {
		info, err := os.Lstat(file)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		data, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		h := &tar.Header{Name: filepath.ToSlash(name), Mode: int64(info.Mode().Perm()), Size: int64(len(data)), ModTime: info.ModTime()}
		if err := tw.WriteHeader(h); err != nil {
			return err
		}
		_, err = tw.Write(data)
		return err
	}
	addAll := func(name, dir, skip string) error {
		return filepath.WalkDir(dir, func(file string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(dir, file)
			if err != nil {
				return err
			}
			if d.IsDir() {
				if rel == skip {
					return fs.SkipDir
				}
				return nil
			}
			return add(filepath.Join(name, rel), file)
		})
	}
	if err := addAll(filepath.Join("bay", RecordDir), filepath.Join(dataDir, RecordDir), RecordLocksDir); err != nil {
		return err
	}
	for _, name := range []string{"manifest.json", archiveName} {
		if err := add(filepath.Join("bay", name), filepath.Join(dataDir, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	if err := addAll("docket", docketDir, "backups"); err != nil {
		return err
	}
	if err := errors.Join(tw.Close(), zw.Close(), tmp.Sync(), tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// TabsMoved reports whether the record beside the manifest at path keeps
// bays' files in the folders of docket's items.
func TabsMoved(path string) bool {
	s := storeFor(path)
	if s.root == "" {
		return false
	}
	data, err := os.ReadFile(filepath.Join(s.root, wholeFile))
	if err != nil {
		return false
	}
	items, _ := s.itemsOf(recordFiles{wholeFile: data})
	return items != ""
}

// CanMoveTabs reports whether docket's folder docketDir names its items'
// folders by id, as the move of bays' files into them needs.
func CanMoveTabs(docketDir string) bool {
	var layout struct {
		Items string `json:"items"`
	}
	data, err := os.ReadFile(filepath.Join(docketDir, "layout.json"))
	if err != nil || json.Unmarshal(data, &layout) != nil || layout.Items != "id" {
		return false
	}
	if _, err := os.Stat(filepath.Join(docketDir, "migrating.json")); err == nil {
		return false
	}
	_, err = os.Stat(filepath.Join(docketDir, "items"))
	return err == nil
}

// MoveTabs moves each bay that has an item, open or closed, from the
// record's folder to that item's folder in docketDir. It reports whether
// it moved them. It moves nothing when the record already keeps them
// there, or when docket's folder is not ready for it.
//
// It returns ErrDocketBusy when a docket command holds docket's lock.
// It returns an error wrapping ErrOlderPrograms when older names bay
// programs that cannot read the record after the move. It compares what
// the moved files hold with the record before it writes them. The files
// count from when whole.json names docket's items. A move that stopped
// before that is done again. After one that stopped later, the next change
// of a dock, or of closed bays, removes what is left in the record's
// folder.
func MoveTabs(path, docketDir string, older func() ([]string, error)) (bool, error) {
	open := storeFor(path)
	if open.root == "" || TabsMoved(path) || !CanMoveTabs(docketDir) {
		return false, nil
	}
	moved := false
	err := WithRecordLock(path, func() error {
		if TabsMoved(path) || !CanMoveTabs(docketDir) {
			return nil
		}
		if names, err := older(); err != nil {
			return fmt.Errorf("finding older bay programs: %w", err)
		} else if len(names) > 0 {
			return fmt.Errorf("%w: %s", ErrOlderPrograms, strings.Join(names, "; "))
		}
		// Docket's lock is tried once and not waited for, since every other
		// bay program waits while the record's lock is held here.
		unlock, err := lockFile(filepath.Join(docketDir, ".lock"), 1)
		if errors.Is(err, ErrLocked) {
			return ErrDocketBusy
		}
		if err != nil {
			return fmt.Errorf("taking docket's lock: %w", err)
		}
		defer unlock()
		if err := open.moveTabs(path, realDir(filepath.Join(docketDir, "items"))); err != nil {
			return err
		}
		moved = true
		return nil
	})
	return moved, err
}

// moveTabs is the move of MoveTabs, to the folder items, under the
// record's lock.
func (s store) moveTabs(path, items string) error {
	closed := store{root: s.root, closed: true}
	m, before, err := s.load()
	if err != nil {
		return err
	}
	archive, closedBefore, err := closed.load()
	if err != nil {
		return err
	}
	place, err := filepath.Rel(realDir(s.root), items)
	if err != nil {
		return err
	}
	var whole recordWhole
	if err := get(before, wholeFile, &whole); err != nil {
		return err
	}
	if whole.ID == "" {
		whole.ID = strconv.FormatUint(rand.Uint64(), 36)
		if err := put(before, wholeFile, whole); err != nil {
			return err
		}
		// The id is kept first, so that a second try knows the files of
		// the first.
		if err := s.writeFile(wholeFile, before[wholeFile]); err != nil {
			return err
		}
	}
	whole.Items = filepath.ToSlash(place)
	target := recordFiles{}
	if err := put(target, wholeFile, whole); err != nil {
		return err
	}
	s.items, closed.items, s.copying = items, items, true
	if err := s.removeTried(closed, target); err != nil {
		return err
	}

	after, err := s.encodeOpen(m, target)
	if err != nil {
		return err
	}
	closedBefore[wholeFile] = target[wholeFile]
	if err := closed.addClosedTabs(closedBefore); err != nil {
		return err
	}
	closedAfter, err := closed.encodeClosed(archive, closedBefore)
	if err != nil {
		return err
	}
	got, err := s.decode(after)
	if err != nil {
		return fmt.Errorf("reading back the moved bays: %w", err)
	}
	if err := sameRecord(withItemNames(m, items), got); err != nil {
		return fmt.Errorf("the moved bays differ from the record: %w", err)
	}
	if got, err = closed.decodeClosed(closedAfter); err != nil {
		return fmt.Errorf("reading back the moved closed bays: %w", err)
	}
	if err := sameRecord(withItemNames(archive, items), got); err != nil {
		return fmt.Errorf("the moved closed bays differ from the record: %w", err)
	}

	if err := keepBefore(filepath.Dir(path), filepath.Dir(items)); err != nil {
		return fmt.Errorf("keeping a copy from before the move: %w", err)
	}
	if err := s.writeFile(SchemaFile, []byte(schemaJSON)); err != nil {
		return err
	}
	inItem := func(rel string) bool { _, ok := tabItem(rel); return ok }
	if err := closed.write(closedBefore, closedAfter, inItem); err != nil {
		return err
	}
	// This writes whole.json, from when the files in items' folders count.
	if err := s.write(before, after, func(string) bool { return true }); err != nil {
		return err
	}
	return closed.write(closedBefore, closedAfter, func(rel string) bool { return !inItem(rel) })
}

// removeTried removes what a move that stopped before it counted left in
// the items' folders. target holds the whole.json of the move.
func (s store) removeTried(closed store, target recordFiles) error {
	tried := recordFiles{wholeFile: target[wholeFile]}
	if err := s.addTabs(tried); err != nil {
		return err
	}
	if err := s.write(tried, target, func(string) bool { return true }); err != nil {
		return err
	}
	tried = recordFiles{wholeFile: target[wholeFile]}
	if err := closed.addClosedTabs(tried); err != nil {
		return err
	}
	left, err := closed.encodeClosed(New(), tried)
	if err != nil {
		return err
	}
	return closed.write(tried, left, func(string) bool { return true })
}

// withItemNames is a copy of m in which a bay that gives an old name of
// an item gives the item's name now.
func withItemNames(m *Manifest, items string) *Manifest {
	c := *m
	c.Docks = slices.Clone(m.Docks)
	folders := itemFolders{items: items}
	for i := range c.Docks {
		c.Docks[i].Bays = slices.Clone(c.Docks[i].Bays)
		for j := range c.Docks[i].Bays {
			b := &c.Docks[i].Bays[j]
			if folder, ok := folders.find(b.Item); ok && b.Item != "" {
				b.Item = folders.name(folder)
			}
		}
	}
	return &c
}

// TabFiles lists the files, in the folders of docket's items, that hold
// open or closed bays of the record beside the manifest at path.
func TabFiles(path string) ([]string, error) {
	s := storeFor(path)
	if s.root == "" {
		return nil, nil
	}
	files, err := s.read()
	if err != nil {
		return nil, err
	}
	closed, err := store{root: s.root, closed: true}.read()
	if err != nil {
		return nil, err
	}
	var id string
	s.items, id = s.itemsOf(files)
	for rel, data := range closed {
		if _, ok := tabItem(rel); !ok {
			continue
		}
		entries, err := closedEntries(rel, data)
		if err != nil {
			return nil, err
		}
		if slices.ContainsFunc(entries, func(e closedEntry) bool { return e.Record == id }) {
			files[rel] = data
		}
	}
	var out []string
	for rel := range files {
		if _, ok := tabItem(rel); ok {
			out = append(out, s.path(rel))
		}
	}
	slices.Sort(out)
	return out, nil
}
