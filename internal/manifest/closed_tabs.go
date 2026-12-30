package manifest

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"slices"
)

// Once the bays' files have moved to docket's items, the closed bays of an
// item are in <docket's items>/<item id>/tabs/closed.json, in the order
// they closed. The other closed bays stay in the closed.json of their
// dock. Each closed bay has an order, its place among the closed bays of
// its dock, by which those of one dock are put together again. A closed
// bay in an item's folder also gives its dock, and the id of the record it
// belongs to; one of another record is left as it is.

const closedTabs = "closed.json"

func closedTabsFile(item string) string {
	return filepath.Join("items", item, tabsDir, closedTabs)
}

// closedBay is one closed bay in a file of the record.
type closedBay struct {
	Dock   string `json:"dock,omitempty"`   // in an item's folder only
	Record string `json:"record,omitempty"` // in an item's folder only
	Order  int64  `json:"order,omitempty"`  // 0 before the bays' files moved
	Bay
}

// closedEntry is one closed bay in the file of an item, as written there.
type closedEntry struct {
	Dock   string `json:"dock"`
	Record string `json:"record"`
	Order  int64  `json:"order"`
	raw    json.RawMessage
}

// closedEntries reads the closed bays in data, the file at rel.
func closedEntries(rel string, data []byte) ([]closedEntry, error) {
	var file struct {
		Format int               `json:"format"`
		Bays   []json.RawMessage `json:"bays"`
	}
	if err := json.Unmarshal(data, &file); err != nil {
		return nil, fmt.Errorf("reading %s: %w", rel, err)
	}
	if err := checkFormat(rel, file.Format); err != nil {
		return nil, err
	}
	entries := make([]closedEntry, len(file.Bays))
	for i, raw := range file.Bays {
		if err := json.Unmarshal(raw, &entries[i]); err != nil {
			return nil, fmt.Errorf("reading %s: %w", rel, err)
		}
		entries[i].raw = raw
	}
	return entries, nil
}

// addClosedTabs adds to files the closed bays' files that are in the
// folders of docket's items.
func (s store) addClosedTabs(files recordFiles) error {
	items, _ := s.itemsOf(files)
	if items == "" {
		return nil
	}
	folders, err := readItems(items)
	if err != nil {
		return err
	}
	for _, folder := range folders {
		data, err := os.ReadFile(filepath.Join(items, folder.Name(), tabsDir, closedTabs))
		if errors.Is(err, fs.ErrNotExist) || (err != nil && !folder.IsDir()) {
			continue
		}
		if err != nil {
			return fmt.Errorf("reading the record: %w", err)
		}
		files[closedTabsFile(folder.Name())] = data
	}
	return nil
}

// decodeClosed builds the archive of closed bays from files, its docks in
// order of name. A closed bay that is both in an item's file and in its
// dock's counts once, as the item's file has it.
func (s store) decodeClosed(files recordFiles) (*Manifest, error) {
	docks := map[string][]Bay{}
	inItem := map[string]map[int64]bool{}
	add := func(dock string, cb closedBay) {
		cb.Bay.ClosedOrder = cb.Order
		docks[dock] = append(docks[dock], cb.Bay)
	}
	items, record := s.itemsOf(files)
	folders := itemFolders{items: items}
	for rel, data := range files {
		folder, ok := tabItem(rel)
		if !ok {
			continue
		}
		entries, err := closedEntries(rel, data)
		if err != nil {
			return nil, err
		}
		for _, e := range entries {
			if e.Record != record {
				continue
			}
			var cb closedBay
			if err := json.Unmarshal(e.raw, &cb); err != nil {
				return nil, fmt.Errorf("reading %s: %w", rel, err)
			}
			cb.Item = folders.name(folder)
			add(e.Dock, cb)
			if inItem[e.Dock] == nil {
				inItem[e.Dock] = map[int64]bool{}
			}
			inItem[e.Dock][e.Order] = true
		}
	}
	for rel := range files {
		if _, ok := tabItem(rel); ok || filepath.Base(rel) != closedTabs {
			continue
		}
		var rc recordClosed
		if err := get(files, rel, &rc); err != nil {
			return nil, err
		}
		dock := filepath.Base(filepath.Dir(rel))
		if docks[dock] == nil {
			docks[dock] = []Bay{}
		}
		for i, cb := range rc.Bays {
			if cb.Order == 0 {
				cb.Order = int64(i) + 1
			}
			if !inItem[dock][cb.Order] {
				add(dock, cb)
			}
		}
	}
	m := New()
	for name, bays := range docks {
		slices.SortStableFunc(bays, func(a, b Bay) int { return cmp.Compare(a.ClosedOrder, b.ClosedOrder) })
		m.Docks = append(m.Docks, Dock{Name: name, Bays: bays})
	}
	slices.SortFunc(m.Docks, func(a, b Dock) int { return cmp.Compare(a.Name, b.Name) })
	ensureV7Defaults(m)
	return m, nil
}

// encodeClosed gives the files that hold the closed bays of archive.
// before are the store's files now.
func (s store) encodeClosed(archive *Manifest, before recordFiles) (recordFiles, error) {
	files := recordFiles{}
	if whole, ok := before[wholeFile]; ok {
		files[wholeFile] = whole
	}
	items, record := s.itemsOf(before)

	type key struct {
		dock  string
		order int64
	}
	type placed struct {
		at     int // its place in the file now; MaxInt when it is new there
		active int64
		bay    any
	}
	was := map[key]string{} // the item folder a closed bay is in now
	at := map[key]int{}
	inItems := map[string][]placed{}
	for rel, data := range before {
		folder, ok := tabItem(rel)
		if !ok {
			continue
		}
		entries, err := closedEntries(rel, data)
		if err != nil {
			return nil, err
		}
		for i, e := range entries {
			if e.Record == record {
				was[key{e.Dock, e.Order}], at[key{e.Dock, e.Order}] = folder, i
			} else {
				inItems[folder] = append(inItems[folder], placed{at: i, bay: e.raw})
			}
		}
	}

	folders := itemFolders{items: items}
	for i := range archive.Docks {
		d := &archive.Docks[i]
		if err := checkFileName("dock", d.Name); err != nil {
			return nil, err
		}
		if _, dup := files[closedFile(d.Name)]; dup {
			return nil, fmt.Errorf("the closed bays name dock %s twice", d.Name)
		}
		stay := []closedBay{}
		var last int64
		for _, b := range d.Bays {
			if items == "" {
				stay = append(stay, closedBay{Bay: b})
				continue
			}
			last = max(last+1, b.ClosedOrder)
			k := key{d.Name, last}
			folder, ok := was[k]
			if b.Item == "" {
				ok = false
			} else if !ok || folders.name(folder) != b.Item {
				folder, ok = folders.find(b.Item)
			}
			if !ok {
				stay = append(stay, closedBay{Order: last, Bay: b})
				continue
			}
			p := placed{at: math.MaxInt, active: b.LastActive}
			if was[k] == folder {
				p.at = at[k]
			}
			b.Item = ""
			p.bay = closedBay{Dock: d.Name, Record: record, Order: last, Bay: b}
			inItems[folder] = append(inItems[folder], p)
		}
		// A bay program that does not look for closed bays in docket's items
		// stops at the newer format, and does not write this file.
		format := RecordFormat
		if items != "" {
			format = tabsFormat
		}
		if err := put(files, closedFile(d.Name), recordClosed{Format: format, Bays: stay}); err != nil {
			return nil, err
		}
	}
	for folder, bays := range inItems {
		slices.SortStableFunc(bays, func(a, b placed) int {
			return cmp.Or(cmp.Compare(a.at, b.at), cmp.Compare(a.active, b.active))
		})
		file := struct {
			Format int   `json:"format"`
			Bays   []any `json:"bays"`
		}{Format: RecordFormat}
		for _, p := range bays {
			file.Bays = append(file.Bays, p.bay)
		}
		if err := put(files, closedTabsFile(folder), file); err != nil {
			return nil, err
		}
	}
	return files, nil
}
