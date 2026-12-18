package running

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// listAt is a list made at t, on a tmux server started a day before t0.
func listAt(t time.Time) *List {
	return &List{Version: Version, Made: t.UTC().Format(time.RFC3339), ServerStarted: t0.Add(-24 * time.Hour).Format(time.RFC3339), Panes: []Pane{{PaneID: "%1"}}}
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

// After the tmux server starts again, the newest list made before it
// started is kept however many lists are saved after it, the reviewer's
// case of 3 lists before a crash and 12 after.
func TestSave_KeepsTheListBeforeTheServer(t *testing.T) {
	dir := t.TempDir()
	for i := range 3 {
		if _, err := Save(dir, listAt(t0.Add(time.Duration(i)*Interval)), 12); err != nil {
			t.Fatal(err)
		}
	}
	server := t0.Add(3 * Interval)
	for i := range 15 {
		l := listAt(server.Add(time.Minute + time.Duration(i)*Interval))
		l.ServerStarted = server.Format(time.RFC3339)
		if _, err := Save(dir, l, 12); err != nil {
			t.Fatal(err)
		}
	}
	saved, err := SavedLists(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(saved) != 13 || !saved[0].Made.Equal(t0.Add(2*Interval)) || !saved[1].Made.After(server) {
		t.Fatalf("saved lists: %d, first %v, second %v", len(saved), saved[0].Made, saved[1].Made)
	}
}

// A list that does not say when the tmux server started removes no
// saved list: it cannot tell which one recovery needs.
func TestSave_UnknownServerRemovesNone(t *testing.T) {
	dir := t.TempDir()
	for i := range 3 {
		if _, err := Save(dir, listAt(t0.Add(time.Duration(i)*Interval)), 2); err != nil {
			t.Fatal(err)
		}
	}
	l := listAt(t0.Add(3 * Interval))
	l.ServerStarted = ""
	if _, err := Save(dir, l, 2); err != nil {
		t.Fatal(err)
	}
	saved, err := SavedLists(dir)
	if err != nil || len(saved) != 3 {
		t.Fatalf("saved lists: %+v, %v", saved, err)
	}
}

// A temporary file of a save that did not finish is removed after an hour.
func TestSave_RemovesOldTemporaryFiles(t *testing.T) {
	dir := t.TempDir()
	if _, err := Save(dir, listAt(t0), 12); err != nil {
		t.Fatal(err)
	}
	old, fresh := filepath.Join(dir, Dir, ".save-1"), filepath.Join(dir, Dir, ".save-2")
	for _, f := range []string{old, fresh} {
		if err := os.WriteFile(f, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chtimes(old, t0.Add(-2*time.Hour), t0.Add(-2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(fresh, t0.Add(-time.Minute), t0.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err := Save(dir, listAt(t0.Add(Interval)), 12); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Error("an old temporary file is kept")
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Error("a temporary file of a save that may still run is removed")
	}
}

func TestNamesBays(t *testing.T) {
	if (&List{Panes: []Pane{{PaneID: "%1"}}}).NamesBays() {
		t.Error("a list of panes of no bay names bays")
	}
	if !(&List{Panes: []Pane{{PaneID: "%1"}, {PaneID: "%2", Dock: "d", Bay: "b1"}}}).NamesBays() {
		t.Error("a list with a bay's pane names no bays")
	}
}
