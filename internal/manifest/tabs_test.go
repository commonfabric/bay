package manifest

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// docketWith makes a docket folder beside dataDir whose items have the
// given folders, names and old names.
func docketWith(t *testing.T, dataDir string, items map[string][]string) string {
	t.Helper()
	dir := filepath.Join(filepath.Dir(dataDir), "docket")
	for id, names := range items {
		if err := os.MkdirAll(filepath.Join(dir, "items", id), 0o755); err != nil {
			t.Fatal(err)
		}
		writeJSON(t, filepath.Join(dir, "items", id, "item.json"), map[string]any{"id": id, "name": names[0], "aliases": names[1:]})
	}
	writeJSON(t, filepath.Join(dir, "layout.json"), map[string]string{"items": "id"})
	return dir
}

// tabbed makes a record whose bays' files are in the items of a docket
// folder with the items auth (id aaa1) and other (id bbb2).
func tabbed(t *testing.T) (path, docketDir string) {
	t.Helper()
	path = migrated(t, richManifest(), closedArchive())
	docketDir = docketWith(t, filepath.Dir(path), map[string][]string{"aaa1": {"auth", "login"}, "bbb2": {"other"}})
	if moved, err := MoveTabs(path, docketDir, noOlder); err != nil || !moved {
		t.Fatalf("MoveTabs: %v, %v", moved, err)
	}
	return path, docketDir
}

// closedArchive is closed bays of two docks. Three are on the item auth,
// one of them by its old name.
func closedArchive() *Manifest {
	a := New()
	a.Docks = []Dock{
		{Name: "labs", Bays: []Bay{
			{ID: "b1", Name: "first", Type: BayTypeWorktree, LastActive: 10},
			{ID: "b4", Name: "on-auth", Type: BayTypeWorktree, Item: "auth", LastActive: 20},
			{ID: "b1", Name: "first-2", Type: BayTypeWorktree, Item: "gone", LastActive: 30},
			{ID: "b5", Name: "on-login", Type: BayTypeWorktree, Item: "login", LastActive: 50},
			{ID: "b6", Name: "last", Type: BayTypeWorktree, LastActive: 60},
		}},
		{Name: "zed", Bays: []Bay{{ID: "b9", Name: "old", Type: BayTypeWorktree, Item: "auth", LastActive: 40, Kept: true, KeptHolds: "a.txt"}}},
	}
	return a
}

// movedArchive is closedArchive as it reads after the move.
func movedArchive() *Manifest {
	a := closedArchive()
	a.Docks[0].Bays[3].Item = "auth"
	return a
}

func archiveOf(path string) string { return filepath.Join(filepath.Dir(path), archiveName) }

func closeBay(t *testing.T, path, dock string, b Bay) {
	t.Helper()
	if err := UpdateDock(archiveOf(path), dock, func(m *Manifest, d *Dock) (bool, error) {
		return true, d.AddBay(b)
	}); err != nil {
		t.Fatal(err)
	}
}

// closedNames gives the names of the closed bays in the file, in order.
func closedNames(t *testing.T, file string) string {
	t.Helper()
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var f struct{ Bays []struct{ Name string } }
	if err := json.Unmarshal(data, &f); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, b := range f.Bays {
		names = append(names, b.Name)
	}
	return strings.Join(names, " ")
}

func TestMoveTabs_Closed(t *testing.T) {
	path, docketDir := tabbed(t)
	record := filepath.Join(filepath.Dir(path), RecordDir)
	auth := filepath.Join(docketDir, "items", "aaa1", "tabs", "closed.json")
	check := func(want *Manifest, inItem, inDock string) {
		t.Helper()
		if err := sameRecord(want, mustLoad(t, archiveOf(path))); err != nil {
			t.Error(err)
		}
		if got := closedNames(t, auth); got != inItem {
			t.Errorf("the item has the closed bays %q, not %q", got, inItem)
		}
		if got := closedNames(t, filepath.Join(record, closedFile("labs"))); got != inDock {
			t.Errorf("the dock has the closed bays %q, not %q", got, inDock)
		}
		if problems := CheckRecord(path); len(problems) != 0 {
			t.Errorf("bay doctor: %v", problems)
		}
	}
	want := movedArchive()
	check(want, "on-auth old on-login", "first first-2 last")

	// A bay that closes goes to the end, in its item and in its dock.
	b := Bay{ID: "b7", Name: "newest", Type: BayTypeWorktree, Item: "auth", LastActive: 1}
	closeBay(t, path, "labs", b)
	want.Docks[0].Bays = append(want.Docks[0].Bays, b)
	check(want, "on-auth old on-login newest", "first first-2 last")

	// A closed bay of another record stays as it is, in its place.
	data, _ := os.ReadFile(auth)
	var f struct {
		Format int              `json:"format"`
		Bays   []map[string]any `json:"bays"`
	}
	if err := json.Unmarshal(data, &f); err != nil {
		t.Fatal(err)
	}
	f.Bays = append([]map[string]any{{"id": "b1", "name": "theirs", "dock": "labs", "record": "elsewhere", "order": 2, "new_field": 5}}, f.Bays...)
	writeJSON(t, auth, f)
	b.ID, b.Name, b.Item = "b8", "later", ""
	closeBay(t, path, "labs", b)
	want.Docks[0].Bays = append(want.Docks[0].Bays, b)
	check(want, "theirs on-auth old on-login newest", "first first-2 last later")
	if data, _ := os.ReadFile(auth); !strings.Contains(string(data), `"new_field": 5`) {
		t.Error("the closed bay of another record was changed")
	}

	// A bay program from before the move must stop at the dock's file.
	var head struct{ Format int }
	data, _ = os.ReadFile(filepath.Join(record, closedFile("labs")))
	if err := json.Unmarshal(data, &head); err != nil || head.Format != tabsFormat {
		t.Errorf("the dock's closed bays have format %d, %v", head.Format, err)
	}
}

// A bay program without closed.lock holds only the dock's own lock while it
// changes closed bays. A change here waits for it, in both forms of the
// record.
func TestClosed_WaitsForTheDocksLock(t *testing.T) {
	moved, _ := tabbed(t)
	for name, path := range map[string]string{"not moved": migrated(t, richManifest(), closedArchive()), "moved": moved} {
		lock := filepath.Join(filepath.Dir(path), RecordDir, RecordLocksDir, "closed-labs.lock")
		unlock, err := lockFile(lock, time.Second)
		if err != nil {
			t.Fatal(err)
		}
		change := func(wait time.Duration) error {
			return UpdateDockWithin(archiveOf(path), "labs", wait, func(m *Manifest, d *Dock) (bool, error) {
				return true, d.AddBay(Bay{ID: "b90", Type: BayTypeWorktree})
			})
		}
		if err := change(100 * time.Millisecond); !errors.Is(err, ErrLocked) {
			t.Errorf("%s: a change while the dock's lock is held: %v", name, err)
		}
		unlock()
		if err := change(time.Second); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// Bays of two docks that close at once on one item are both kept.
func TestTabs_CloseAtOnce(t *testing.T) {
	path, _ := tabbed(t)
	var wg sync.WaitGroup
	for _, dock := range []string{"labs", "zed"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 15 {
				if err := UpdateDock(archiveOf(path), dock, func(m *Manifest, d *Dock) (bool, error) {
					return true, d.AddBay(Bay{ID: fmt.Sprintf("b%d", 100+i), Type: BayTypeWorktree, Item: "auth"})
				}); err != nil {
					t.Error(err)
				}
			}
		}()
	}
	wg.Wait()
	m := mustLoad(t, archiveOf(path))
	if a, b := len(m.FindDock("labs").Bays), len(m.FindDock("zed").Bays); a != 20 || b != 16 {
		t.Errorf("%d and %d closed bays, not 20 and 16", a, b)
	}
}

// A move that stops before any one of its steps loses nothing, and can go
// on: the record reads the same, a second try moves it, and the next change
// leaves one file for each bay.
func TestMoveTabs_StopsAtEachStep(t *testing.T) {
	defer func() { beforeStep = func() error { return nil } }()
	stopped := errors.New("stopped")
	for n := 0; ; n++ {
		if n > 200 {
			t.Fatal("the move does not end")
		}
		path := migrated(t, richManifest(), closedArchive())
		docketDir := docketWith(t, filepath.Dir(path), map[string][]string{"aaa1": {"auth", "login"}, "bbb2": {"other"}})
		steps := 0
		beforeStep = func() error {
			if steps++; steps > n {
				return stopped
			}
			return nil
		}
		_, err := MoveTabs(path, docketDir, noOlder)
		beforeStep = func() error { return nil }
		if err == nil {
			if n < 8 {
				t.Errorf("the move has only %d steps", n)
			}
			return
		}
		if !errors.Is(err, stopped) {
			t.Fatal(err)
		}
		wantClosed := closedArchive()
		if TabsMoved(path) {
			wantClosed = movedArchive()
		}
		if err := sameRecord(richManifest(), mustLoad(t, path)); err != nil {
			t.Errorf("stopped at step %d: %v", n, err)
		}
		if err := sameRecord(wantClosed, mustLoad(t, archiveOf(path))); err != nil {
			t.Errorf("stopped at step %d, closed bays: %v", n, err)
		}

		// The bay leaves its item, so what the first try left there is wrong.
		setItem(t, path, "other")
		closeBay(t, path, "labs", Bay{ID: "b70", Type: BayTypeWorktree, Item: "other"})
		if _, err := MoveTabs(path, docketDir, noOlder); err != nil {
			t.Fatalf("stopped at step %d, the second try: %v", n, err)
		}
		if got := mustLoad(t, path).FindDock("labs").FindBayByID("b2").Item; got != "other" {
			t.Errorf("stopped at step %d: the bay is on %q", n, got)
		}
		want := movedArchive()
		want.Docks[0].Bays = append(want.Docks[0].Bays, Bay{ID: "b70", Type: BayTypeWorktree, Item: "other"})
		if err := sameRecord(want, mustLoad(t, archiveOf(path))); err != nil {
			t.Errorf("stopped at step %d, closed bays after the second try: %v", n, err)
		}
		if problems := CheckRecord(path); len(problems) != 0 {
			t.Errorf("stopped at step %d: bay doctor: %v", n, problems)
		}
	}
}

// A read that finds a bay's file elsewhere than state.json says still
// finds it.
func TestTabs_WrongHint(t *testing.T) {
	path, docketDir := tabbed(t)
	from := filepath.Join(docketDir, "items", "aaa1", "tabs", "labs-b2.json")
	to := filepath.Join(docketDir, "items", "bbb2", "tabs", "labs-b2.json")
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(from, to); err != nil {
		t.Fatal(err)
	}
	if got := mustLoad(t, path).FindDock("labs").FindBayByID("b2").Item; got != "other" {
		t.Errorf("item %q", got)
	}
}

func there(t *testing.T, path string) bool {
	t.Helper()
	_, err := os.Stat(path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return err == nil
}

func mustLoad(t *testing.T, path string) *Manifest {
	t.Helper()
	m, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func setItem(t *testing.T, path, item string) {
	t.Helper()
	if err := UpdateDockAndItems(path, "labs", func(m *Manifest, d *Dock) (bool, error) {
		d.FindBayByID("b2").Item = item
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestMoveTabs(t *testing.T) {
	path, docketDir := tabbed(t)
	root := filepath.Join(filepath.Dir(path), RecordDir)
	tab := filepath.Join(docketDir, "items", "aaa1", "tabs", "labs-b2.json")
	if !there(t, tab) || there(t, filepath.Join(root, bayFile("labs", "b2"))) {
		t.Error("the bay's file is not in its item's folder alone")
	}
	if !there(t, filepath.Join(root, bayFile("labs", "w3"))) {
		t.Error("the file of a bay with no item left the record's folder")
	}
	data, _ := os.ReadFile(tab)
	var fields map[string]any
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	if _, ok := fields["item"]; ok || fields["dock"] != "labs" || fields["record"] == "" {
		t.Errorf("the tab file: %s", data)
	}
	if err := sameRecord(richManifest(), mustLoad(t, path)); err != nil {
		t.Errorf("after the move: %v", err)
	}
	if problems := CheckRecord(path); len(problems) != 0 {
		t.Errorf("bay doctor: %v", problems)
	}
	if !there(t, filepath.Join(filepath.Dir(path), beforeTabsFile)) {
		t.Error("the record from before the move was not kept")
	}
	if moved, err := MoveTabs(path, docketDir, noOlder); moved || err != nil {
		t.Errorf("a second move: %v, %v", moved, err)
	}
}

func TestMoveTabs_NotReady(t *testing.T) {
	path := migrated(t, richManifest(), nil)
	docketDir := filepath.Join(filepath.Dir(filepath.Dir(path)), "docket")
	if moved, err := MoveTabs(path, docketDir, noOlder); moved || err != nil {
		t.Errorf("without docket: %v, %v", moved, err)
	}
	docketWith(t, filepath.Dir(path), map[string][]string{"aaa1": {"auth"}})
	older := func() ([]string, error) { return []string{"pid 1"}, nil }
	if moved, err := MoveTabs(path, docketDir, older); moved || !errors.Is(err, ErrOlderPrograms) {
		t.Errorf("with an older program: %v, %v", moved, err)
	}
	if TabsMoved(path) {
		t.Error("moved")
	}
}

// A move that stops before whole.json names docket's items leaves the
// record as it was, and is done again. One that stops after it has moved
// the bays, and the next change removes the old files.
func TestMoveTabs_StopsPartWay(t *testing.T) {
	path, docketDir := tabbed(t)
	root := filepath.Join(filepath.Dir(path), RecordDir)
	old := filepath.Join(root, bayFile("labs", "b2"))
	whole, _ := os.ReadFile(filepath.Join(root, wholeFile))
	files, err := encodeRecord(richManifest())
	if err != nil {
		t.Fatal(err)
	}

	// After: the old file is still there, and its words are out of date.
	if err := os.WriteFile(old, files[bayFile("labs", "b2")], 0o644); err != nil {
		t.Fatal(err)
	}
	if err := UpdateDock(path, "labs", func(m *Manifest, d *Dock) (bool, error) {
		d.FindBayByID("b2").Description = "newer"
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
	if there(t, old) || mustLoad(t, path).FindDock("labs").FindBayByID("b2").Description != "newer" {
		t.Error("the file left in the record's folder was used or kept")
	}

	// Before: whole.json has the id and not the place of the items.
	var w recordWhole
	if err := json.Unmarshal(whole, &w); err != nil {
		t.Fatal(err)
	}
	w.Items, w.Format = "", RecordFormat
	writeJSON(t, filepath.Join(root, wholeFile), w)
	if err := os.WriteFile(old, files[bayFile("labs", "b2")], 0o644); err != nil {
		t.Fatal(err)
	}
	if b := mustLoad(t, path).FindDock("labs").FindBayByID("b2"); b.Description != "fix auth" {
		t.Errorf("before the move counts: %q", b.Description)
	}
	if moved, err := MoveTabs(path, docketDir, noOlder); err != nil || !moved {
		t.Fatalf("the second try: %v, %v", moved, err)
	}
	if err := sameRecord(richManifest(), mustLoad(t, path)); err != nil {
		t.Error(err)
	}
	if problems := CheckRecord(path); len(problems) != 0 {
		t.Errorf("bay doctor: %v", problems)
	}
}

func TestTabs_ItemChanges(t *testing.T) {
	path, docketDir := tabbed(t)
	root := filepath.Join(filepath.Dir(path), RecordDir)
	places := map[string]string{
		"aaa1": filepath.Join(docketDir, "items", "aaa1", "tabs", "labs-b2.json"),
		"bbb2": filepath.Join(docketDir, "items", "bbb2", "tabs", "labs-b2.json"),
		"bay":  filepath.Join(root, bayFile("labs", "b2")),
	}
	for _, step := range []struct{ item, place, name string }{
		{"other", "bbb2", "other"},
		{"login", "aaa1", "auth"}, // an old name gives the item's name now
		{"unknown", "bay", "unknown"},
		{"auth", "aaa1", "auth"},
		{"", "bay", ""},
	} {
		setItem(t, path, step.item)
		for place, file := range places {
			if there(t, file) != (place == step.place) {
				t.Errorf("item %q: %s there is %v", step.item, file, !(place == step.place))
			}
		}
		if got := mustLoad(t, path).FindDock("labs").FindBayByID("b2").Item; got != step.name {
			t.Errorf("item %q reads back as %q", step.item, got)
		}
	}
	if problems := CheckRecord(path); len(problems) != 0 {
		t.Errorf("bay doctor: %v", problems)
	}
}

func TestTabs_FollowARenamedItem(t *testing.T) {
	path, docketDir := tabbed(t)
	writeJSON(t, filepath.Join(docketDir, "items", "aaa1", "item.json"), map[string]any{"id": "aaa1", "name": "sign-in", "aliases": []string{"auth"}})
	if got := mustLoad(t, path).FindDock("labs").FindBayByID("b2").Item; got != "sign-in" {
		t.Errorf("item %q", got)
	}
	if err := os.WriteFile(filepath.Join(docketDir, "items", "aaa1", "item.json"), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := UpdateDock(path, "labs", func(m *Manifest, d *Dock) (bool, error) {
		d.FindBayByID("b2").Description = "x"
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
	if !there(t, filepath.Join(docketDir, "items", "aaa1", "tabs", "labs-b2.json")) {
		t.Error("a bay left its item because the item's file could not be read")
	}
}

func TestTabs_DockRenameAndClose(t *testing.T) {
	path, docketDir := tabbed(t)
	tabs := filepath.Join(docketDir, "items", "aaa1", "tabs")
	if err := UpdateAll(path, func(m *Manifest) (bool, error) {
		m.FindDock("labs").Name = "new-labs"
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
	if !there(t, filepath.Join(tabs, "new-labs-b2.json")) || there(t, filepath.Join(tabs, "labs-b2.json")) {
		t.Error("the file did not follow its dock's name")
	}
	if err := UpdateDock(path, "new-labs", func(m *Manifest, d *Dock) (bool, error) {
		return true, d.RemoveBay("b2")
	}); err != nil {
		t.Fatal(err)
	}
	if there(t, filepath.Join(tabs, "new-labs-b2.json")) {
		t.Error("a removed bay's file is still in its item's folder")
	}
}

// A file of another record is neither read nor removed.
func TestTabs_OfAnotherRecord(t *testing.T) {
	path, docketDir := tabbed(t)
	other := filepath.Join(docketDir, "items", "bbb2", "tabs", "labs-b77.json")
	if err := os.MkdirAll(filepath.Dir(other), 0o755); err != nil {
		t.Fatal(err)
	}
	writeJSON(t, other, map[string]any{"format": 1, "id": "b77", "dock": "labs", "record": "elsewhere", "type": "worktree", "panes": []any{}})
	setItem(t, path, "other")
	if mustLoad(t, path).FindDock("labs").FindBayByID("b77") != nil || !there(t, other) {
		t.Error("another record's file was read or removed")
	}
	if problems := CheckRecord(path); len(problems) != 0 {
		t.Errorf("bay doctor: %v", problems)
	}
}

// A copy of bay's data folder without docket's cannot reach the items of
// the record it was copied from.
func TestTabs_CopyWithoutDocket(t *testing.T) {
	path, _ := tabbed(t)
	copied := filepath.Join(t.TempDir(), "copy", "bay")
	if err := os.CopyFS(copied, os.DirFS(filepath.Dir(path))); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(filepath.Join(copied, "manifest.json")); !errors.Is(err, ErrNoItems) {
		t.Errorf("Load: %v", err)
	}
}

func TestTabs_ReadsWhileMoving(t *testing.T) {
	path, _ := tabbed(t)
	stop := make(chan struct{})
	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				m, err := Load(path)
				if err == nil {
					if b := m.FindDock("labs").FindBayByID("b2"); b == nil || (b.Item != "auth" && b.Item != "other") {
						err = fmt.Errorf("read the bay as %+v", b)
					}
				}
				if err != nil {
					errs <- err
					return
				}
			}
		}()
	}
	for i := range 60 {
		setItem(t, path, []string{"other", "auth"}[i%2])
	}
	close(stop)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}

func TestCheckRecord_Tabs(t *testing.T) {
	path, docketDir := tabbed(t)
	tab := filepath.Join(docketDir, "items", "aaa1", "tabs", "labs-b2.json")
	data, _ := os.ReadFile(tab)
	twin := filepath.Join(docketDir, "items", "bbb2", "tabs")
	if err := os.MkdirAll(twin, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, was := range map[string]string{"labs-b2.json": "b2", "labs-b50.json": "b50"} {
		if err := os.WriteFile(filepath.Join(twin, name), []byte(strings.Replace(string(data), `"b2"`, `"`+was+`"`, 1)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got := strings.Join(CheckRecord(path), "\n")
	for _, want := range []string{"one bay has 2 files", "labs-b50.json is not among the bays"} {
		if !strings.Contains(got, want) {
			t.Errorf("bay doctor does not say %q:\n%s", want, got)
		}
	}
	if got := mustLoad(t, path).FindDock("labs").FindBayByID("b2").Item; got != "auth" {
		t.Errorf("the bay with two files is on %q", got)
	}
}

// TestMoveTabs_Copy moves the bays' files in $BAY_TABS_COPY, a folder kept
// outside the repository that holds copies of real data folders of bay and
// docket, named bay and docket.
func TestMoveTabs_Copy(t *testing.T) {
	root := os.Getenv("BAY_TABS_COPY")
	if root == "" {
		t.Skip("BAY_TABS_COPY names no folder of copies")
	}
	path := filepath.Join(root, "bay", "manifest.json")
	if TabsMoved(path) {
		t.Fatal("the copy has moved already; make a new one")
	}
	took := func() time.Duration {
		start := time.Now()
		for range 20 {
			mustLoad(t, path)
		}
		return time.Since(start) / 20
	}
	before, slow := mustLoad(t, path), took()
	closed := mustLoad(t, archiveOf(path))
	if moved, err := MoveTabs(path, filepath.Join(root, "docket"), noOlder); err != nil || !moved {
		t.Fatalf("MoveTabs: %v, %v", moved, err)
	}
	if err := sameRecord(withItemNames(before, filepath.Join(root, "docket", "items")), mustLoad(t, path)); err != nil {
		t.Error(err)
	}
	if err := sameRecord(withItemNames(closed, filepath.Join(root, "docket", "items")), mustLoad(t, archiveOf(path))); err != nil {
		t.Errorf("closed bays: %v", err)
	}
	for _, problem := range CheckRecord(path) {
		t.Errorf("bay doctor: %s", problem)
	}
	tabs, err := TabFiles(path)
	if err != nil {
		t.Fatal(err)
	}
	left, _ := filepath.Glob(filepath.Join(root, "bay", RecordDir, "docks", "*", "bays", "*.json"))
	t.Logf("%d files in items' folders, %d bays in the record's: %v", len(tabs), len(left), left)
	t.Logf("a read took %v before the move and %v after it", slow, took())
}
