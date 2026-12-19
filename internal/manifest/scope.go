package manifest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"time"
)

// The update functions below name what a change covers, so that each can
// take only the locks it needs:
//
//   - UpdateDock changes one dock: its bays, its panes and its queue of
//     closed panes.
//   - UpdateDockAndItems changes one dock under a rule that spans docks as
//     well: one primary bay for each docket item, and bay numbers that are
//     unique over all docks.
//   - UpdateAll changes any part of the record: several docks, a dock's
//     name, or the fields of the whole record.
//
// In a data folder with a record, UpdateAll runs alone, and the others
// take the items lock, if they need it, and then the dock's lock. In one
// whose record is still manifest.json, all of them take its one lock.

// ErrOutsideDock means that a change made by UpdateDock reached past its
// dock.
var ErrOutsideDock = fmt.Errorf("a change to one dock changed another part of the record")

// UpdateDock reads the record, calls fn with it and with the dock named
// dock, and saves the record if fn reports a change. The dock is nil when
// the record has none of that name. fn may change only that dock: a change
// to any other part of the record is refused with ErrOutsideDock, and
// nothing is saved. In the record, only the archive's docks can be added
// this way; an open dock is added or removed by UpdateAll.
func UpdateDock(path, dock string, fn func(m *Manifest, d *Dock) (bool, error)) error {
	return UpdateDockWithin(path, dock, 0, fn)
}

// UpdateDockWithin is UpdateDock that gives up with ErrLocked when a lock
// is not free within wait. A wait of 0 has no limit.
func UpdateDockWithin(path, dock string, wait time.Duration, fn func(m *Manifest, d *Dock) (bool, error)) error {
	return inStore(path,
		func(s store) error { return s.updateDock(path, dock, wait, false, scoped(dock, fn)) },
		func() error { return updateJSON(path, wait, scoped(dock, fn)) })
}

// UpdateDockAndItems is UpdateDock for a change that also keeps a rule
// that spans docks: one primary bay for each docket item, or bay numbers
// unique over all docks. It still changes only the one dock.
func UpdateDockAndItems(path, dock string, fn func(m *Manifest, d *Dock) (bool, error)) error {
	return inStore(path,
		func(s store) error { return s.updateDock(path, dock, 0, true, scoped(dock, fn)) },
		func() error { return updateJSON(path, 0, scoped(dock, fn)) })
}

// WithItemsLock runs fn while no other change under a rule that spans
// docks can run: the record's items lock, or the manifest's one lock.
func WithItemsLock(path string, fn func() error) error {
	return inStore(path,
		func(s store) error { return s.withItems(fn) },
		func() error {
			return WithLock(path, func() error {
				if HasRecord(path) {
					return errRecordMoved
				}
				return fn()
			})
		})
}

// UpdateAll reads the record, calls fn with it, and saves it if fn reports
// a change. fn may change any part of the record.
func UpdateAll(path string, fn func(m *Manifest) (bool, error)) error {
	return LockedUpdateMaybeWithin(path, 0, fn)
}

// scoped wraps fn so that it gets the dock named dock, and so that a
// change outside that dock is refused.
func scoped(dock string, fn func(m *Manifest, d *Dock) (bool, error)) func(m *Manifest) (bool, error) {
	return func(m *Manifest) (bool, error) {
		before, err := outside(m, dock)
		if err != nil {
			return false, err
		}
		changed, err := fn(m, m.FindDock(dock))
		if err != nil || !changed {
			return changed, err
		}
		after, err := outside(m, dock)
		if err != nil {
			return false, err
		}
		if !bytes.Equal(before, after) {
			return false, fmt.Errorf("%w (dock %s)", ErrOutsideDock, dock)
		}
		return true, nil
	}
}

// outside encodes every part of m but the dock named dock.
func outside(m *Manifest, dock string) ([]byte, error) {
	rest := *m
	rest.Docks = nil
	for _, d := range m.Docks {
		if d.Name != dock {
			rest.Docks = append(rest.Docks, d)
		}
	}
	return json.Marshal(rest)
}
