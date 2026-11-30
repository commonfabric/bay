package cli

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/docket"
	"github.com/commonfabric/bay/internal/manifest"
)

func TestBayLinkWatch(t *testing.T) {
	path := filepath.Join(t.TempDir(), "manifest.json")
	write := func(item string, at time.Time) {
		t.Helper()
		err := manifest.LockedUpdate(path, func(m *manifest.Manifest) error {
			m.Docks = []manifest.Dock{{Name: "loom", Bays: []manifest.Bay{{ID: "b44", Item: item, LastActive: at.Unix()}}}}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
	}
	start := time.Now().Add(-time.Hour)
	write("", start)
	w := bayLinkWatch{path: path}
	w.changed()
	if w.changed() {
		t.Error("an unchanged file reported a change")
	}
	write("", start.Add(time.Minute))
	if w.changed() {
		t.Error("a rewrite with the same links reported a change")
	}
	write("reviews", start.Add(2*time.Minute))
	if !w.changed() {
		t.Error("a bay newly linked to an item reported no change")
	}
	if w.changed() {
		t.Error("the same links reported a change twice")
	}
	write("", start.Add(3*time.Minute))
	if !w.changed() {
		t.Error("a removed link reported no change")
	}
}

// The bay of a closed item goes: the watch reports it, and the items read
// then have nothing left of the item.
func TestBayLinkWatch_ABayThatIsRemoved(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	path := bayPaths().ManifestFile
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	state := t.TempDir()
	dir := filepath.Join(state, "items", "job")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	// Docket's own copy of the site stays when docket cannot be told.
	for _, sites := range []string{`[{"kind":"bay","ref":"lab/b1"}]`, `[]`} {
		write := func(bays []manifest.Bay, at time.Time) {
			t.Helper()
			if err := manifest.LockedUpdate(path, func(m *manifest.Manifest) error {
				m.Docks = []manifest.Dock{{Name: "lab", Bays: bays}}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(path, at, at); err != nil {
				t.Fatal(err)
			}
		}
		item := `{"name":"job","title":"Job","kind":"goal","parent":null,"status":"closed","level":"front","cleanup":"wanted","outcome":"finished","sites":` + sites + `}`
		if err := os.WriteFile(filepath.Join(dir, "item.json"), []byte(item), 0o644); err != nil {
			t.Fatal(err)
		}
		half := func() bool {
			t.Helper()
			items, err := docket.LoadItemsWithBays(state, path)
			if err != nil {
				t.Fatal(err)
			}
			_, _, half := docket.HalfClosed(items["job"], docket.Facts{Missing: missingBays(items)})
			return half
		}
		start := time.Now().Add(-time.Hour)
		write([]manifest.Bay{{ID: "b1", Item: "job"}}, start)
		w := bayLinkWatch{path: path}
		w.changed()
		if !half() {
			t.Fatal("not half-closed while it has its bay")
		}
		write(nil, start.Add(time.Minute))
		if !w.changed() || half() {
			t.Error("the row stays after the bay went")
		}
	}
}

func TestItemsWatchGoesOnUntilTheItemsAreRead(t *testing.T) {
	dir := t.TempDir()
	path, stamp := filepath.Join(dir, "manifest.json"), filepath.Join(dir, "changed")
	w := newItemsWatch(path, stamp)
	want := func(when string, stale bool) {
		t.Helper()
		for range 3 {
			if w.stale() != stale {
				t.Errorf("%s: %v", when, !stale)
			}
		}
	}
	want("at first", true)
	w.read()
	want("once read", false)
	if err := manifest.LockedUpdate(path, func(m *manifest.Manifest) error {
		m.Docks = []manifest.Dock{{Name: "lab", Bays: []manifest.Bay{{ID: "b1", Item: "job"}}}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	want("a bay has an item", true)
	w.read()
	want("once read again", false)
	if err := os.WriteFile(stamp, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	want("docket changed an item", true)
	w.read()
	want("once read at last", false)
}
