package docket

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// ItemCache reads docket's items as LoadItems does, and parses again only
// the item files whose identity, size or time of change differ from the
// last read. The items it returns share their slices with later reads, so
// they are only to be read.
type ItemCache struct {
	files map[string]cachedItem // by the item's folder
}

type cachedItem struct {
	info fs.FileInfo
	item Item
}

func (c *ItemCache) same(old, now fs.FileInfo) bool {
	return os.SameFile(old, now) && old.Size() == now.Size() && old.ModTime().Equal(now.ModTime())
}

// Load reads every item under stateDir.
func (c *ItemCache) Load(stateDir string) (map[string]Item, error) {
	dir := filepath.Join(stateDir, "items")
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		c.files = nil
		return map[string]Item{}, nil
	}
	if err != nil {
		return nil, err
	}
	files := make(map[string]cachedItem, len(entries))
	items := make(map[string]Item, len(entries))
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		path := filepath.Join(dir, e.Name(), "item.json")
		info, err := os.Stat(path)
		if errors.Is(err, fs.ErrNotExist) {
			continue // docket does not count a folder without item.json as an item
		}
		if err != nil {
			return nil, err
		}
		cached, ok := c.files[e.Name()]
		// A file changed within the clock's resolution of its time may
		// show the same time; it is read until that time is in the past.
		if !ok || !c.same(cached.info, info) || time.Since(info.ModTime()) < 2*time.Second {
			data, err := os.ReadFile(path)
			if err != nil {
				return nil, err
			}
			var item Item
			if err := json.Unmarshal(data, &item); err != nil {
				return nil, fmt.Errorf("%s: %w", path, err)
			}
			cached = cachedItem{info, item}
		}
		files[e.Name()] = cached
		items[cached.item.Name] = cached.item
	}
	c.files = files
	return items, nil
}
