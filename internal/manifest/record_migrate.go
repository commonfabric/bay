package manifest

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// movedNotice is what manifest.json and archive.json hold once the record
// has moved. It is not JSON, so that a bay program older than the record
// stops at it with a parse error and writes nothing.
const movedNotice = "This file is no longer bay's record.\n" +
	"Bay keeps its record in the folder record/ beside this file; record/schema.json says what each file holds.\n" +
	"A bay program that reads this file is older than that record: install a newer bay.\n" +
	"The last record this file held is beside it, with .migrated after its name.\n"

// ErrOlderPrograms means that the record was not moved, because bay
// programs that read manifest.json still run.
var ErrOlderPrograms = errors.New("bay programs that read manifest.json still run")

// IsMovedNotice reports whether data is what manifest.json holds once the
// record has moved.
func IsMovedNotice(data []byte) bool {
	return bytes.HasPrefix(data, []byte(movedNotice[:30]))
}

// Migrate moves bay's record out of manifest.json and archive.json, beside
// manifestPath, into the record folder. It reports whether it moved them.
//
// It moves nothing, and returns an error wrapping ErrOlderPrograms, when
// older names bay programs that still read manifest.json. It builds the
// record in a temporary folder, reads it back, and stops with an error
// when what it reads differs from what manifest.json and archive.json
// held. Only then does it put the record in place, rename each JSON file
// to <name>.migrated, and write in its place a notice that is not JSON.
// The panes of open bays do not keep the conversation that the per-pane
// record gave them.
func Migrate(manifestPath string, older func() ([]string, error)) (bool, error) {
	archivePath := filepath.Join(filepath.Dir(manifestPath), archiveName)
	moved := false
	err := withLock(manifestPath, 0, func() error {
		return withLock(archivePath, 0, func() error {
			if HasRecord(manifestPath) {
				return finishMove(manifestPath)
			}
			if names, err := older(); err != nil {
				return fmt.Errorf("finding bay programs that read manifest.json: %w", err)
			} else if len(names) > 0 {
				return fmt.Errorf("%w: %s", ErrOlderPrograms, strings.Join(names, "; "))
			}
			if err := buildRecord(manifestPath, archivePath); err != nil {
				return err
			}
			moved = true
			return finishMove(manifestPath)
		})
	})
	return moved, err
}

// buildRecord builds the record from manifest.json and archive.json, checks
// it, and puts it in place.
func buildRecord(manifestPath, archivePath string) error {
	open, err := readOld(manifestPath)
	if err != nil {
		return err
	}
	// An open bay's panes may hold the conversation of the per-pane
	// record that came before the list of what runs in each pane. Only a
	// closed bay keeps a conversation: closing a bay records it from the
	// list.
	for i := range open.Docks {
		for j := range open.Docks[i].Bays {
			for k := range open.Docks[i].Bays[j].Surfaces {
				open.Docks[i].Bays[j].Surfaces[k].Conversation = nil
			}
		}
	}
	closed, err := readOld(archivePath)
	if err != nil {
		return err
	}
	files, err := encodeRecord(open)
	if err != nil {
		return fmt.Errorf("the record cannot hold %s: %w", manifestPath, err)
	}
	closedFiles, err := encodeClosed(closed)
	if err != nil {
		return fmt.Errorf("the record cannot hold %s: %w", archivePath, err)
	}
	for rel, data := range closedFiles {
		files[rel] = data
	}
	files[SchemaFile] = []byte(schemaJSON)

	root := filepath.Join(filepath.Dir(manifestPath), RecordDir)
	if entries, err := os.ReadDir(root); err == nil {
		// A restore of a copy made before the record moved leaves the
		// record's locks.
		for _, e := range entries {
			if e.Name() != RecordLocksDir {
				return fmt.Errorf("%s exists but has no %s; move it aside to let bay build the record", root, SchemaFile)
			}
		}
		if err := os.RemoveAll(root); err != nil {
			return err
		}
	}
	tmp := root + ".tmp-" + strconv.Itoa(os.Getpid())
	if err := os.RemoveAll(tmp); err != nil {
		return err
	}
	ok := false
	defer func() {
		if !ok {
			os.RemoveAll(tmp)
		}
	}()
	building := store{root: tmp}
	for rel, data := range files {
		if err := building.writeFile(rel, data); err != nil {
			return err
		}
	}

	readOpen, _, err := building.load()
	if err != nil {
		return fmt.Errorf("reading back the record built from %s: %w", manifestPath, err)
	}
	if err := sameRecord(open, readOpen); err != nil {
		return fmt.Errorf("the record built from %s differs from it: %w", manifestPath, err)
	}
	building.closed = true
	readClosed, _, err := building.load()
	if err != nil {
		return fmt.Errorf("reading back the record built from %s: %w", archivePath, err)
	}
	if err := sameRecord(closed, readClosed); err != nil {
		return fmt.Errorf("the record built from %s differs from it: %w", archivePath, err)
	}

	if err := os.MkdirAll(building.lockPath(""), 0o755); err != nil {
		return err
	}
	if err := building.touchChanged(); err != nil {
		return err
	}
	if err := os.Rename(tmp, root); err != nil {
		return fmt.Errorf("putting the record in place: %w", err)
	}
	ok = true
	return nil
}

// readOld reads manifest.json or archive.json; a file that does not exist
// is an empty record.
func readOld(path string) (*Manifest, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return New(), nil
	}
	if err != nil {
		return nil, err
	}
	if IsMovedNotice(data) {
		return nil, fmt.Errorf("%s says the record moved, but %s has no %s", path, RecordDir, SchemaFile)
	}
	m, err := Parse(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return m, nil
}

// finishMove renames manifest.json and archive.json to <name>.migrated
// and writes the notice in their place, for each that still holds a
// record. A file that does not exist gets the notice too. The caller
// holds the locks of both files.
func finishMove(manifestPath string) error {
	for _, path := range []string{manifestPath, filepath.Join(filepath.Dir(manifestPath), archiveName)} {
		data, err := os.ReadFile(path)
		if err == nil && IsMovedNotice(data) {
			continue
		}
		if err == nil {
			kept := path + ".migrated"
			if _, statErr := os.Stat(kept); statErr == nil {
				kept = path + ".after-migration"
			}
			if err := os.Rename(path, kept); err != nil {
				return err
			}
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if err := writeDurably(filepath.Dir(path), path, []byte(movedNotice)); err != nil {
			return err
		}
	}
	return nil
}

// sameRecord reports, as an error naming the first place they differ,
// whether two records hold the same docks and bays. The order of the docks
// of the archive of closed bays does not count.
func sameRecord(want, got *Manifest) error {
	w, g := comparable(want), comparable(got)
	if w.Describe == nil != (g.Describe == nil) || (w.Describe != nil && *w.Describe != *g.Describe) {
		return fmt.Errorf("the describe status")
	}
	if len(w.Docks) != len(g.Docks) {
		return fmt.Errorf("%d docks, not %d", len(g.Docks), len(w.Docks))
	}
	for i := range w.Docks {
		wd, gd := w.Docks[i], g.Docks[i]
		if wd.Name != gd.Name {
			return fmt.Errorf("dock %s in the place of %s", gd.Name, wd.Name)
		}
		if len(wd.Bays) != len(gd.Bays) {
			return fmt.Errorf("dock %s: %d bays, not %d", wd.Name, len(gd.Bays), len(wd.Bays))
		}
		for j := range wd.Bays {
			if a, b := mustJSON(wd.Bays[j]), mustJSON(gd.Bays[j]); !bytes.Equal(a, b) {
				return fmt.Errorf("bay %s/%s: %s", wd.Name, wd.Bays[j].ID, firstDifference(a, b))
			}
		}
		wd.Bays, gd.Bays = nil, nil
		if a, b := mustJSON(wd), mustJSON(gd); !bytes.Equal(a, b) {
			return fmt.Errorf("dock %s: %s", wd.Name, firstDifference(a, b))
		}
	}
	return nil
}

// comparable is a copy of m with the forms that mean the same made one:
// a bay with no panes or prepare steps, and docks in order of name when all have no fields
// but their bays.
func comparable(m *Manifest) *Manifest {
	var c Manifest
	_ = json.Unmarshal(mustJSON(m), &c)
	ensureV7Defaults(&c)
	for i := range c.Docks {
		for j := range c.Docks[i].Bays {
			if c.Docks[i].Bays[j].Surfaces == nil {
				c.Docks[i].Bays[j].Surfaces = []Surface{}
			}
		}
	}
	closedOnly := true
	for _, d := range c.Docks {
		bare := d
		bare.Bays = nil
		if !bytes.Equal(mustJSON(bare), mustJSON(Dock{Name: d.Name})) {
			closedOnly = false
		}
	}
	if closedOnly {
		slices.SortStableFunc(c.Docks, func(a, b Dock) int { return strings.Compare(a.Name, b.Name) })
	}
	return &c
}

func mustJSON(v any) []byte {
	data, _ := json.Marshal(v)
	return data
}

// firstDifference shows where two encodings first differ.
func firstDifference(a, b []byte) string {
	i := 0
	for i < len(a) && i < len(b) && a[i] == b[i] {
		i++
	}
	from := max(0, i-40)
	show := func(s []byte) string { return string(s[from:min(len(s), i+40)]) }
	return fmt.Sprintf("was …%s…, is …%s…", show(a), show(b))
}
