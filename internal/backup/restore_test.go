package backup

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/manifest"
)

// A writer that starts while a restore puts back a copy made before the
// record moved waits for the restore, and then changes what it put back.
func TestPlace_WriterWaitsForTheRestore(t *testing.T) {
	dataDir := t.TempDir()
	manifestPath := filepath.Join(dataDir, "manifest.json")
	m := manifest.New()
	if err := m.AddDock(manifest.Dock{Name: "labs", Path: "/old"}); err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(m)
	if err := os.WriteFile(manifestPath, data, 0o644); err != nil {
		t.Fatal(err)
	}
	if moved, err := manifest.Migrate(manifestPath, func() ([]string, error) { return nil, nil }); err != nil || !moved {
		t.Fatalf("Migrate: %v, %v", moved, err)
	}

	// The copy: a data folder from before the record moved.
	copyDir := t.TempDir()
	m.FindDock("labs").Path = "/copy"
	data, _ = json.Marshal(m)
	if err := os.WriteFile(filepath.Join(copyDir, "manifest.json"), data, 0o644); err != nil {
		t.Fatal(err)
	}

	locks := stateLocks(Index{State: []StateCopy{{Name: "bay", Path: dataDir}}}, dataDir)[dataDir]
	var placedAt time.Time
	wrote := make(chan time.Time, 1)
	before := func() error {
		if _, err := setAsideRecord(dataDir, time.Now()); err != nil {
			return err
		}
		go func() {
			err := manifest.LockedUpdate(manifestPath, func(m *manifest.Manifest) error {
				m.FindDock("labs").Path = "/after"
				return nil
			})
			if err != nil {
				t.Error(err)
			}
			wrote <- time.Now()
		}()
		time.Sleep(100 * time.Millisecond)
		placedAt = time.Now()
		return nil
	}
	if err := place(copyDir, dataDir, locks, before); err != nil {
		t.Fatal(err)
	}
	if at := <-wrote; at.Before(placedAt) {
		t.Error("the writer changed the record while the restore put back the copy")
	}
	got, err := manifest.Load(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	if p := got.FindDock("labs").Path; p != "/after" {
		t.Errorf("the dock's path = %q, want the writer's change to what the restore put back", p)
	}
}

// Updates that wait for the record's locks while a restore puts back a copy
// made before the record moved are made to the JSON files it put back.
func TestPlace_UpdatesThatWaitForTheRecord(t *testing.T) {
	dataDir := t.TempDir()
	manifestPath := filepath.Join(dataDir, "manifest.json")
	archivePath := filepath.Join(dataDir, "archive.json")
	m := manifest.New()
	if err := m.AddDock(manifest.Dock{Name: "labs"}); err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(m)
	copyDir := t.TempDir()
	for _, dir := range []string{dataDir, copyDir} {
		for _, name := range []string{"manifest.json", "archive.json"} {
			if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	none := func() ([]string, error) { return nil, nil }
	if moved, err := manifest.Migrate(manifestPath, none); err != nil || !moved {
		t.Fatalf("Migrate: %v, %v", moved, err)
	}

	updates := []func() error{
		func() error { // closing a bay
			return manifest.UpdateDock(archivePath, "labs", func(_ *manifest.Manifest, d *manifest.Dock) (bool, error) {
				return true, d.AddBay(manifest.Bay{ID: "b1", Name: "closed"})
			})
		},
		func() error {
			return manifest.UpdateDock(manifestPath, "labs", func(_ *manifest.Manifest, d *manifest.Dock) (bool, error) {
				return true, d.AddBay(manifest.Bay{ID: "b2", Name: "dock"})
			})
		},
		func() error {
			return manifest.UpdateDockAndItems(manifestPath, "labs", func(_ *manifest.Manifest, d *manifest.Dock) (bool, error) {
				return true, d.AddBay(manifest.Bay{ID: "b3", Name: "items"})
			})
		},
		func() error {
			return manifest.LockedUpdate(manifestPath, func(m *manifest.Manifest) error {
				return m.FindDock("labs").AddBay(manifest.Bay{ID: "b4", Name: "all"})
			})
		},
		func() error { return manifest.WithItemsLock(manifestPath, func() error { return nil }) },
	}
	done := make(chan error, len(updates))
	before := func() error {
		// They start while the record is there, and wait on its all.lock.
		for _, u := range updates {
			go func() { done <- u() }()
		}
		time.Sleep(200 * time.Millisecond)
		_, err := setAsideRecord(dataDir, time.Now())
		return err
	}
	locks := stateLocks(Index{State: []StateCopy{{Name: "bay", Path: dataDir}}}, dataDir)[dataDir]
	if err := place(copyDir, dataDir, locks, before); err != nil {
		t.Fatal(err)
	}
	for range updates {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}

	check := func(when string) {
		t.Helper()
		for path, want := range map[string][]string{manifestPath: {"b2", "b3", "b4"}, archivePath: {"b1"}} {
			got, err := manifest.Load(path)
			if err != nil {
				t.Fatalf("%s: %v", when, err)
			}
			var ids []string
			for _, b := range got.FindDock("labs").Bays {
				ids = append(ids, b.ID)
			}
			slices.Sort(ids)
			if !slices.Equal(ids, want) {
				t.Errorf("%s: %s has bays %v, want %v", when, filepath.Base(path), ids, want)
			}
		}
	}
	check("after the restore")
	if moved, err := manifest.Migrate(manifestPath, none); err != nil || !moved {
		t.Fatalf("the next move: %v, %v", moved, err)
	}
	check("after the next move")
}

// A restore where there is no record holds the all.lock of the record that
// it puts in place.
func TestStateLocks_NoRecord(t *testing.T) {
	dataDir := t.TempDir()
	got := stateLocks(Index{State: []StateCopy{{Name: "bay", Path: dataDir}}}, dataDir)[dataDir]
	want := []string{
		filepath.Join(dataDir, "manifest.json.lock"),
		filepath.Join(dataDir, "archive.json.lock"),
		filepath.Join(dataDir, "record", "locks", "all.lock"),
	}
	if !slices.Equal(got, want) {
		t.Errorf("locks = %v, want %v", got, want)
	}
}

// Setting the record aside moves its schema first, so that what is left
// when it stops part way is not read as a record.
func TestSetAsideRecord_StopsPartWay(t *testing.T) {
	dataDir := t.TempDir()
	root := filepath.Join(dataDir, manifest.RecordDir)
	docks := filepath.Join(root, "docks")
	if err := os.MkdirAll(docks, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, manifest.SchemaFile), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	// A folder that cannot be written cannot be moved.
	if err := os.Chmod(docks, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(docks, 0o755) })
	aside, err := setAsideRecord(dataDir, time.Now())
	if err == nil || aside == "" {
		t.Fatalf("setAsideRecord = %q, %v, want the folder and an error", aside, err)
	}
	if manifest.HasRecord(filepath.Join(dataDir, "manifest.json")) {
		t.Error("what is left is still read as a record")
	}
}
