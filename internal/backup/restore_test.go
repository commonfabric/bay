package backup

import (
	"encoding/json"
	"os"
	"path/filepath"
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
