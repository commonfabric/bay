package engine

import (
	"errors"
	"testing"

	"github.com/commonfabric/bay/internal/manifest"
)

func TestAnEmptiedBayOfAMarkedItemIsLeft(t *testing.T) {
	for name, c := range map[string]struct {
		item   string
		marked bool
		err    error
		stays  bool
	}{
		"marked":           {"job", true, nil, true},
		"not marked":       {"job", false, nil, false},
		"unreadable":       {"job", false, errors.New("no"), true},
		"unreadable, none": {"", false, errors.New("no"), false},
	} {
		t.Run(name, func(t *testing.T) {
			eng, _ := testEngine(t)
			bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Shell: true, Item: c.item})
			if err != nil {
				t.Fatal(err)
			}
			if err := eng.withManifest(func(m *manifest.Manifest) error {
				b := m.FindDock("labs").FindBayByID(bay.ID)
				b.Surfaces, b.PendingCloseAt = nil, 1
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			eng.ItemCleanup = func(string) (bool, error) { return c.marked, c.err }
			eng.SyncAll()
			got, _ := eng.BayShow("labs", bay.ID)
			if (got != nil) != c.stays {
				t.Fatalf("%+v", got)
			}
			// One that docket could not be asked about is looked at again.
			if got != nil && (got.PendingCloseAt == 1) != (c.err != nil) {
				t.Errorf("pending %d", got.PendingCloseAt)
			}
		})
	}
}

func TestABayIsNotGivenAClosedItem(t *testing.T) {
	eng, _ := testEngine(t)
	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Shell: true, Item: "job"})
	if err != nil {
		t.Fatal(err)
	}
	asked := ""
	eng.ItemOpen = func(item, current string) error {
		asked = item + " " + current
		return errors.New("closed")
	}
	if err := eng.BaySetItem("labs", bay.ID, "done", nil, true); err == nil || asked != "done job" {
		t.Errorf("%v, asked %q", err, asked)
	}
	if got, _, _ := eng.BayItem("labs", bay.ID); got != "job" {
		t.Error(got)
	}
	if _, err := eng.BayNew(BayNewOptions{Dock: "labs", Shell: true, Item: "done"}); err == nil || asked != "done " {
		t.Errorf("%v, asked %q", err, asked)
	}
	m, _ := eng.LoadManifest()
	if n := len(m.FindDock("labs").Bays); n != 1 && m.FindDock("labs").FindBayByID("b2") != nil {
		t.Errorf("%d bays", n)
	}
	if _, err := eng.BayNew(BayNewOptions{Dock: "labs", Shell: true}); err != nil {
		t.Error(err)
	}
}
