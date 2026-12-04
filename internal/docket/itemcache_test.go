package docket

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestItemCacheReadsOnlyWhatChanged(t *testing.T) {
	dir := t.TempDir()
	old := time.Now().Add(-time.Hour)
	write := func(name, title string) string {
		t.Helper()
		folder := filepath.Join(dir, "items", name)
		if err := os.MkdirAll(folder, 0o755); err != nil {
			t.Fatal(err)
		}
		// As docket writes it: a new file put in place.
		path := filepath.Join(folder, "item.json")
		tmp := path + ".tmp"
		if err := os.WriteFile(tmp, []byte(`{"name":"`+name+`","title":"`+title+`"}`), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(tmp, old, old); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(tmp, path); err != nil {
			t.Fatal(err)
		}
		return path
	}
	titles := func(c *ItemCache) map[string]string {
		t.Helper()
		items, err := c.Load(dir)
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]string{}
		for name, item := range items {
			got[name] = item.Title
		}
		return got
	}
	write("a", "one")
	b := write("b", "two")
	c := &ItemCache{}
	if got := titles(c); got["a"] != "one" || got["b"] != "two" || len(got) != 2 {
		t.Fatal(got)
	}
	// A file rewritten in place with the same size and time is not read again.
	if err := os.WriteFile(b, []byte(`{"name":"b","title":"TWO"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(b, old, old); err != nil {
		t.Fatal(err)
	}
	if got := titles(c); got["b"] != "two" {
		t.Errorf("an unchanged file was read again: %v", got)
	}
	if got := titles(&ItemCache{}); got["b"] != "TWO" {
		t.Errorf("a new cache did not read the file: %v", got)
	}
	// A file put in place, even with the same size and time, is read again.
	write("b", "owt")
	if got := titles(c); got["b"] != "owt" {
		t.Errorf("a replaced file was not read again: %v", got)
	}
	// A file changed within the last two seconds is read at each load.
	if err := os.WriteFile(b, []byte(`{"name":"b","title":"new"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := titles(c); got["b"] != "new" {
		t.Errorf("a file just changed was not read: %v", got)
	}
	// An item that is gone is gone, and a new one is read.
	if err := os.RemoveAll(filepath.Join(dir, "items", "a")); err != nil {
		t.Fatal(err)
	}
	write("c", "three")
	if got := titles(c); len(got) != 2 || got["c"] != "three" {
		t.Errorf("%v", got)
	}
}
