package docket

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"time"
)

// ItemCache reads docket's items as LoadItems does, and parses again only
// the item files whose identity, size or time of change differ from the
// last read. The items it returns share their slices with later reads, so
// they are only to be read.
type ItemCache struct {
	files map[string]cachedItem // by the item's folder
	names map[string]string     // the name of each item by its id, at the last read
}

type cachedItem struct {
	info fs.FileInfo
	item Item // as its file holds it
	// resolved is item with its references turned into names, when ok.
	resolved Item
	ok       bool
}

func (c *ItemCache) same(old, now fs.FileInfo) bool {
	return os.SameFile(old, now) && old.Size() == now.Size() && old.ModTime().Equal(now.ModTime())
}

// Load reads every item under stateDir.
func (c *ItemCache) Load(stateDir string) (map[string]Item, error) {
	return c.load(stateDir, func(_ string, err error) error { return err }, nil)
}

// LoadReadableItems is LoadItems without the items whose file cannot be
// read, or does not match its folder. A folder matches an item whose id is
// the folder's name, or an item with no id whose name is the folder's name.
// unreadable says why, by the name of the folder.
func LoadReadableItems(stateDir string) (items map[string]Item, unreadable map[string]error, err error) {
	unreadable = map[string]error{}
	items, err = (&ItemCache{}).load(stateDir, func(folder string, err error) error {
		unreadable[folder] = err
		return nil
	}, func(path, folder string, item Item) error {
		switch {
		case item.ID != "" && item.ID != folder:
			return fmt.Errorf("%s: it gives the id %q", path, item.ID)
		case item.ID == "" && item.Name != folder:
			return fmt.Errorf("%s: it names the item %q", path, item.Name)
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	return items, unreadable, nil
}

// load is Load that gives the error of an item's file to bad, with the name
// of the item's folder. It goes on without the item when bad returns nil.
// When check is not nil, an item for which check gives an error is given
// to bad as well.
//
// Items are keyed by name. When two folders hold items of one name, the
// one with an id is kept, and else the last folder in the order of names.
// Each reference to another item, by id or by name, is given as the name.
func (c *ItemCache) load(stateDir string, bad func(folder string, err error) error, check func(path, folder string, item Item) error) (map[string]Item, error) {
	dir := filepath.Join(stateDir, "items")
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		c.files, c.names = nil, nil
		return map[string]Item{}, nil
	}
	if err != nil {
		return nil, err
	}
	files := make(map[string]cachedItem, len(entries))
	fresh := map[string]bool{}
	chosen := make(map[string]string, len(entries)) // the folder of each name
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		folder := e.Name()
		path := filepath.Join(dir, folder, "item.json")
		info, err := os.Stat(path)
		if errors.Is(err, fs.ErrNotExist) {
			continue // docket does not count a folder without item.json as an item
		}
		if err != nil {
			if err := bad(folder, err); err != nil {
				return nil, err
			}
			continue
		}
		cached, ok := c.files[folder]
		// A file changed within the clock's resolution of its time may
		// show the same time; it is read until that time is in the past.
		if !ok || !c.same(cached.info, info) || time.Since(info.ModTime()) < 2*time.Second {
			var item Item
			data, err := os.ReadFile(path)
			if err == nil {
				if err = json.Unmarshal(data, &item); err != nil {
					err = fmt.Errorf("%s: %w", path, err)
				}
			}
			if err != nil {
				if err := bad(folder, err); err != nil {
					return nil, err
				}
				continue
			}
			item.Folder = folder
			cached = cachedItem{info: info, item: item}
			fresh[folder] = true
		}
		files[folder] = cached
		if check != nil {
			if err := check(path, folder, cached.item); err != nil {
				if err := bad(folder, err); err != nil {
					return nil, err
				}
				continue
			}
		}
		name := cached.item.Name
		if other, ok := chosen[name]; ok && files[other].item.ID != "" && cached.item.ID == "" {
			continue
		}
		chosen[name] = folder
	}
	names := map[string]string{}
	for _, folder := range chosen {
		if item := files[folder].item; item.ID != "" {
			names[item.ID] = item.Name
		}
	}
	sameNames := maps.Equal(names, c.names)
	items := make(map[string]Item, len(chosen))
	for name, folder := range chosen {
		cached := files[folder]
		if !cached.ok || fresh[folder] || !sameNames {
			cached.resolved, cached.ok = cached.item.withNames(names), true
			files[folder] = cached
		}
		items[name] = cached.resolved
	}
	c.files, c.names = files, names
	return items, nil
}

// withNames returns the item with each reference to another item by id
// replaced by that item's name, from names, which gives the name of each
// item by its id. A reference that is not an id in names is kept. The
// item's own slices are not changed: a slice with a reference to replace
// is copied.
func (i Item) withNames(names map[string]string) Item {
	name := func(ref string) (string, bool) {
		now, ok := names[ref]
		return now, ok && now != ref
	}
	if i.Parent != nil {
		if now, ok := name(*i.Parent); ok {
			i.Parent = &now
		}
	}
	i.Order = replaced(i.Order, func(s *string) *string { return s }, name)
	i.Holds = replaced(i.Holds, func(h *Hold) *string { return &h.Item }, name)
	i.PointsTo = replaced(i.PointsTo, func(p *Pointer) *string { return &p.Item }, name)
	i.Questions = replaced(i.Questions, func(q *Question) *string { return &q.Item }, name)
	return i
}

// replaced returns s, or, when name gives a new value for the reference
// that ref points to in an element, a copy of s with those values.
func replaced[T any](s []T, ref func(*T) *string, name func(string) (string, bool)) []T {
	var out []T
	for k := range s {
		if now, ok := name(*ref(&s[k])); ok {
			if out == nil {
				out = slices.Clone(s)
			}
			*ref(&out[k]) = now
		}
	}
	if out == nil {
		return s
	}
	return out
}
