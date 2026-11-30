package cli

import (
	"os"
	"path/filepath"
	"testing"
	"time"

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
