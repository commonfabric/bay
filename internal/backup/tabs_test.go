package backup

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/manifest"
)

// tabbedData makes bay's and docket's data folders under root, with one
// bay on the item auth, whose file is in the item's folder.
func tabbedData(t *testing.T, root string) (dataDir, docketDir, tab string) {
	t.Helper()
	dataDir, docketDir = filepath.Join(root, "bay"), filepath.Join(root, "docket")
	m := manifest.New()
	if err := m.AddDock(manifest.Dock{Name: "labs", Bays: []manifest.Bay{{ID: "b1", Type: manifest.BayTypeWorktree, Item: "auth"}}}); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dataDir, "manifest.json"), string(data))
	write(t, filepath.Join(docketDir, "layout.json"), `{"items": "id"}`)
	write(t, filepath.Join(docketDir, "items", "aaa1", "item.json"), `{"id": "aaa1", "name": "auth"}`)
	write(t, filepath.Join(docketDir, "items", "bbb2", "item.json"), `{"id": "bbb2", "name": "other"}`)
	none := func() ([]string, error) { return nil, nil }
	path := filepath.Join(dataDir, "manifest.json")
	if moved, err := manifest.Migrate(path, none); err != nil || !moved {
		t.Fatalf("Migrate: %v, %v", moved, err)
	}
	if moved, err := manifest.MoveTabs(path, docketDir, none); err != nil || !moved {
		t.Fatalf("MoveTabs: %v, %v", moved, err)
	}
	return dataDir, docketDir, filepath.Join(docketDir, "items", "aaa1", "tabs", "labs-b1.json")
}

// A copy waits for a change that is being made in either folder.
func TestStage_HoldsBothLocks(t *testing.T) {
	root := t.TempDir()
	dataDir, docketDir, _ := tabbedData(t, root)
	path := filepath.Join(dataDir, "manifest.json")
	unlock, err := flockWait(filepath.Join(docketDir, ".lock"), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	staged := make(chan error, 1)
	go func() {
		_, err := Stage(context.Background(), Source{DataDir: dataDir, ManifestFile: path, DocketDir: docketDir, Home: root})
		staged <- err
	}()
	// While the copy waits for docket's lock it holds bay's.
	deadline := time.Now().Add(5 * time.Second)
	for {
		free, err := flockWait(manifest.WholeLockPath(path), 0)
		if err != nil {
			break
		}
		free()
		if time.Now().After(deadline) {
			t.Fatal("the copy did not hold bay's lock while it waited for docket's")
		}
		time.Sleep(5 * time.Millisecond)
	}
	unlock()
	if err := <-staged; err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(dataDir, WorkDir, StateDir)
	m, err := manifest.Load(filepath.Join(state, "bay", "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	if b := m.FindDock("labs").FindBayByID("b1"); b == nil || b.Item != "auth" {
		t.Errorf("the copy holds the bay as %+v", b)
	}
}

// A bay's file that is in an item's folder before a restore is set aside
// with the rest of the record, so that the copy's file is the only one.
func TestSetAsideTabs(t *testing.T) {
	dataDir, _, tab := tabbedData(t, t.TempDir())
	tabs, err := manifest.TabFiles(filepath.Join(dataDir, "manifest.json"))
	if err != nil || len(tabs) != 1 {
		t.Fatalf("TabFiles: %v, %v", tabs, err)
	}
	aside, err := setAsideRecord(dataDir, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := setAsideTabs(tabs, aside); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(tab); !os.IsNotExist(err) {
		t.Errorf("the file is still in the item's folder: %v", err)
	}
	if _, err := os.Stat(filepath.Join(aside, "items", "aaa1", "tabs", "labs-b1.json")); err != nil {
		t.Errorf("the file was not kept: %v", err)
	}
}

// A restore puts back a bay's file in its item's folder, and leaves none
// in the folder of the item it was on since.
func TestPlaceAll_Tabs(t *testing.T) {
	root := t.TempDir()
	dataDir, docketDir, tab := tabbedData(t, root)
	path := filepath.Join(dataDir, "manifest.json")
	src := Source{DataDir: dataDir, ManifestFile: path, DocketDir: docketDir, Home: root}
	if _, err := Stage(context.Background(), src); err != nil {
		t.Fatal(err)
	}
	copied := filepath.Join(root, "copied")
	if err := os.Rename(filepath.Join(dataDir, WorkDir), copied); err != nil {
		t.Fatal(err)
	}
	if err := manifest.UpdateDock(path, "labs", func(m *manifest.Manifest, d *manifest.Dock) (bool, error) {
		d.Bays[0].Item = "other"
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(tab); !os.IsNotExist(err) {
		t.Fatalf("the bay's file did not leave its first item: %v", err)
	}
	idx := Index{State: []StateCopy{{Name: "bay", Path: dataDir}, {Name: "docket", Path: docketDir}}}
	state := filepath.Join(copied, StateDir)
	var res RestoreResult
	if err := placeAll(idx, dataDir, []string{filepath.Join(state, "bay"), filepath.Join(state, "docket")}, []string{dataDir, docketDir}, &res); err != nil {
		t.Fatal(err)
	}
	m, err := manifest.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := m.FindDock("labs").Bays[0].Item; got != "auth" {
		t.Errorf("the bay is on %q", got)
	}
	if tabs, err := manifest.TabFiles(path); err != nil || len(tabs) != 1 || filepath.Base(filepath.Dir(filepath.Dir(tabs[0]))) != "aaa1" {
		t.Errorf("the bays' files are %v, %v", tabs, err)
	}
	if problems := manifest.CheckRecord(path); len(problems) != 0 {
		t.Errorf("bay doctor: %v", problems)
	}
}
