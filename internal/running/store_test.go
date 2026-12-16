package running

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func listAt(t time.Time) *List {
	return &List{Version: Version, Made: t.UTC().Format(time.RFC3339), Panes: []Pane{{PaneID: "%1"}}}
}

func TestSave_KeepsTheNewest(t *testing.T) {
	dir := t.TempDir()
	if !Due(dir, t0, Interval) {
		t.Error("a list is due when none is saved")
	}
	for i := range 5 {
		if _, err := Save(dir, listAt(t0.Add(time.Duration(i)*Interval)), 3); err != nil {
			t.Fatal(err)
		}
	}
	saved, err := SavedLists(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(saved) != 3 || !saved[0].Made.Equal(t0.Add(2*Interval)) || !saved[2].Made.Equal(t0.Add(4*Interval)) {
		t.Fatalf("saved lists: %+v", saved)
	}
	entries, _ := os.ReadDir(filepath.Join(dir, Dir))
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			t.Errorf("a temporary file is left: %s", e.Name())
		}
	}
	newest, err := Newest(dir)
	if err != nil || newest == nil || newest.Made != t0.Add(4*Interval).Format(time.RFC3339) {
		t.Fatalf("Newest: %+v, %v", newest, err)
	}
	if Due(dir, t0.Add(4*Interval+Interval-time.Second), Interval) {
		t.Error("a list is not due before an interval has passed")
	}
	if !Due(dir, t0.Add(5*Interval), Interval) {
		t.Error("a list is due once an interval has passed")
	}
}

func TestNewest_None(t *testing.T) {
	l, err := Newest(t.TempDir())
	if l != nil || err != nil {
		t.Errorf("Newest of an empty folder: %+v, %v", l, err)
	}
}

func TestLoad_RefusesANewerFormat(t *testing.T) {
	path := filepath.Join(t.TempDir(), "l.json")
	if err := os.WriteFile(path, []byte(`{"version":99}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil || !strings.Contains(err.Error(), "newer bay") {
		t.Errorf("Load: %v", err)
	}
}

func TestSavedLists_IgnoresOtherFiles(t *testing.T) {
	dir := t.TempDir()
	if _, err := Save(dir, listAt(t0), Keep); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"notes.json", ".save-123", "20261216T100000Z.txt"} {
		if err := os.WriteFile(filepath.Join(dir, Dir, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	saved, err := SavedLists(dir)
	if err != nil || len(saved) != 1 {
		t.Errorf("SavedLists: %+v, %v", saved, err)
	}
}
