package cli

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/commonfabric/bay/internal/manifest"
)

func TestEditItem(t *testing.T) {
	f := newSpinoffFixture(t)
	t.Setenv("DOCKET_STATE", f.stateDir)
	f.addItem(t, "search", `{"name":"search","kind":"goal","status":"open","parent":"tooling","aliases":["seek"]}`)
	if err := f.start("search", "labs", "claude", ""); err != nil {
		t.Fatal(err)
	}
	own, review, gone := t.TempDir(), t.TempDir(), filepath.Join(t.TempDir(), "gone")
	path := filepath.Join(filepath.Dir(f.stateDir), "manifest.json")
	set := func(bays ...manifest.Bay) {
		t.Helper()
		if err := manifest.LockedUpdate(path, func(m *manifest.Manifest) error {
			dock := m.FindDock("labs")
			first := *dock.FindBayByID("b1001")
			first.Item, first.Role, first.Path = bays[0].Item, bays[0].Role, bays[0].Path
			dock.Bays = append([]manifest.Bay{first}, bays[1:]...)
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	folders := func() []string {
		t.Helper()
		got, err := itemFolders(f.eng, "labs", "b1001")
		if err != nil {
			t.Fatal(err)
		}
		return got
	}

	set(manifest.Bay{Item: "search", Role: "review", Path: review},
		manifest.Bay{ID: "b1002", Name: "own", Item: "seek", Path: own},
		manifest.Bay{ID: "b1003", Name: "other", Item: "alone", Path: t.TempDir()},
		manifest.Bay{ID: "b1004", Name: "gone", Item: "search", Role: "old", Path: gone})
	if got := folders(); !slices.Equal(got, []string{own, review}) {
		t.Errorf("the item's folders are %q, want %q", got, []string{own, review})
	}
	if err := runEditItem(f.eng, "labs:b1001", "vim", "v"); err != nil {
		t.Fatal(err)
	}
	m, err := f.eng.LoadManifest()
	if err != nil {
		t.Fatal(err)
	}
	surfaces := m.FindDock("labs").FindBayByID("b1001").Surfaces
	if s := surfaces[len(surfaces)-1]; s.Type != manifest.SurfaceTypeEditor || s.Command == nil || *s.Command != "vim '"+own+"' '"+review+"'" {
		t.Errorf("the editor's pane is %+v", s)
	}

	set(manifest.Bay{Path: own}, manifest.Bay{ID: "b1002", Name: "r", Item: "search", Path: review})
	if got := folders(); !slices.Equal(got, []string{own}) {
		t.Errorf("a bay without an item gives %q", got)
	}

	set(manifest.Bay{Item: "search", Path: gone})
	if _, err := itemFolders(f.eng, "labs", "b1001"); err == nil || !strings.Contains(err.Error(), "no worktree") {
		t.Errorf("an item without a worktree: %v", err)
	}
}
