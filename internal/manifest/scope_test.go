package manifest

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestUpdateDock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "manifest.json")
	if err := UpdateAll(path, func(m *Manifest) (bool, error) {
		m.Docks = []Dock{{Name: "a"}, {Name: "b"}}
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}

	if err := UpdateDock(path, "a", func(m *Manifest, d *Dock) (bool, error) {
		return true, d.AddBay(Bay{ID: "b1", Type: BayTypeWorktree})
	}); err != nil {
		t.Fatal(err)
	}

	err := UpdateDock(path, "a", func(m *Manifest, d *Dock) (bool, error) {
		return true, m.FindDock("b").AddBay(Bay{ID: "b2", Type: BayTypeWorktree})
	})
	if !errors.Is(err, ErrOutsideDock) {
		t.Errorf("a change to another dock: %v", err)
	}
	err = UpdateDock(path, "a", func(m *Manifest, d *Dock) (bool, error) {
		m.RecordDescribeSuccess(1)
		return true, nil
	})
	if !errors.Is(err, ErrOutsideDock) {
		t.Errorf("a change to the whole record's fields: %v", err)
	}

	if err := UpdateDock(path, "c", func(m *Manifest, d *Dock) (bool, error) {
		if d != nil {
			t.Error("a dock that does not exist is not nil")
		}
		return true, m.AddDock(Dock{Name: "c"})
	}); err != nil {
		t.Errorf("adding the dock named: %v", err)
	}

	m, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.FindDock("a").Bays) != 1 || len(m.FindDock("b").Bays) != 0 || m.FindDock("c") == nil || m.Describe != nil {
		t.Errorf("record: %+v", m)
	}
}
