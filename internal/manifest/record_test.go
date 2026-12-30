package manifest

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

func noOlder() ([]string, error) { return nil, nil }

func strp(s string) *string { return &s }

// richManifest has what a record holds: several docks, bays of each type,
// windows with nested splits, a pane split from a pane of another window,
// a GUI pane, a dock's own pane, prepare steps and the times bay keeps.
func richManifest() *Manifest {
	m := New()
	m.Describe = &DescribeStatus{LastSuccessAt: 5, ConsecutiveFailures: 2, FailingSince: 6, LastFailureAt: 7, LastError: "codex: no login"}
	tmux := func(pane, window string, group, from int, dir string) *TmuxAttrs {
		return &TmuxAttrs{PaneID: pane, WindowID: window, LayoutGroup: group, SplitFrom: from, SplitDir: dir}
	}
	m.Docks = []Dock{
		{
			Name: "labs", Path: "/repo/labs", WorktreeDir: "/repo/labs-wt", Agent: "claude-code",
			AgentArgs: map[string][]string{"codex": {"--yolo"}},
			Host:      &GUIAttrs{AppCommand: "ghostty", BundleID: "com.mitchellh.ghostty", PID: 77},
			SessionID: "$4", TrustPromptDismissed: true,
			Surfaces:      []Surface{{ID: 1, Name: "editor", Type: SurfaceTypeEditor, Backend: SurfaceBackendTmux, Command: strp("nvim"), Tmux: tmux("%90", "@9", 1, 0, "")}},
			ClosedEntries: []ClosedEntry{{ClosedAt: 100, Kind: ClosedKindSurface, Surface: &ClosedSurface{Bay: "b2", Name: "shell", Type: SurfaceTypeShell, SplitDir: "h", LayoutGroup: 1}}},
			Bays: []Bay{
				{
					ID: "b2", Name: "auth-fix", Type: BayTypeWorktree, Path: "/repo/labs-wt/b2",
					Description: "fix auth", DescriptionSource: DescriptionSourceAuto, Item: "auth", ItemSince: 10, Role: "review", State: "pr",
					DescriptionSummarizedAt: 11, DescriptionInputHash: "h", DescriptionStableStreak: 3,
					LastFocused: 2, LastActive: 12, PendingCloseAt: 13, ClosingSince: 14, RemovingSince: 15,
					CloseBlocked:    &CloseBlock{Kind: BlockSession, Detail: "claude runs"},
					Left:            []LeftConversation{{ID: "c1", Login: "/l", File: "/l/c1.jsonl", Since: 17, LeftAt: 18, Resume: "claude --resume c1"}},
					Worktree:        &WorktreeAttrs{Branch: "fix-auth", PR: "52", PRCheckedAt: 16, Merged: true},
					Prepare:         []PrepareStep{{Name: "deps", Status: PrepareStatusReady, StartedAt: 1, FinishedAt: 2, PID: 3, DefinitionHash: "d"}},
					PendingSurfaces: []PendingLaunch{{CreatedAt: 4, Kind: SurfaceTypeShell, Name: "w", SplitDir: "v"}},
					Surfaces: []Surface{
						{ID: 1, Name: "agent", Type: SurfaceTypeAgent, Backend: SurfaceBackendTmux, Agent: strp("claude-code"), Account: "second", Lead: "neon-astra", State: "ci", CarriedAt: 19, Tmux: tmux("%1", "@1", 1, 0, "")},
						{ID: 2, Name: "shell", Type: SurfaceTypeShell, Backend: SurfaceBackendTmux, CarriedOn: &CarriedOn{Conversation: "c2", Surface: 1, Name: "agent", State: "pr", File: "/l/c2.jsonl", Size: 20, SHA256: "ab", PID: 21, Listed: 22, LeftOpen: "why", Moved: true, Working: true}, CarriedLimit: 23, Tmux: tmux("%2", "@1", 1, 1, "h")},
						{ID: 5, Name: "logs", Type: SurfaceTypeCmd, Backend: SurfaceBackendTmux, Command: strp("tail -f x"), Tmux: tmux("%5", "@2", 3, 0, "")},
						{ID: 3, Name: "test", Type: SurfaceTypeShell, Backend: SurfaceBackendTmux, Tmux: tmux("%3", "@1", 1, 2, "v")},
						{ID: 4, Name: "w2", Type: SurfaceTypeShell, Backend: SurfaceBackendTmux, Tmux: tmux("%4", "@1", 1, 1, "v")},
						{ID: 6, Name: "odd", Type: SurfaceTypeShell, Backend: SurfaceBackendTmux, Tmux: tmux("", "", 3, 2, "h")},
						{ID: 7, Name: "cursor", Type: SurfaceTypeEditor, Backend: SurfaceBackendGUI, GUI: &GUIAttrs{AppCommand: "cursor", PID: 99}},
					},
				},
				{ID: HomeBayID, Type: BayTypeHome, Path: "/repo/labs", Surfaces: []Surface{}},
				{ID: "w3", Name: "ext", Type: BayTypeExternal, Path: "/elsewhere"},
			},
		},
		{Name: "aaa-second", Path: "/repo/second", Bays: []Bay{}},
	}
	return m
}

func richArchive() *Manifest {
	a := New()
	a.Docks = []Dock{
		{Name: "zed", Bays: []Bay{{ID: "b9", Name: "old", Type: BayTypeWorktree, Kept: true, KeptHolds: "a.txt",
			Surfaces: []Surface{{ID: 1, Name: "agent", Type: SurfaceTypeAgent, Backend: SurfaceBackendTmux, Conversation: &Conversation{Program: "claude", ID: "c1"}, Tmux: &TmuxAttrs{LayoutGroup: 1}}}}}},
		{Name: "labs", Bays: []Bay{{ID: "b1", Name: "first", Type: BayTypeWorktree}, {ID: "b1", Name: "first-2", Type: BayTypeWorktree}}},
	}
	return a
}

func writeJSON(t *testing.T, path string, v any) {
	t.Helper()
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

// migrated makes a data folder from m and archive, moves it into a record,
// and gives the path of its manifest.json.
func migrated(t *testing.T, m, archive *Manifest) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "manifest.json")
	writeJSON(t, path, m)
	if archive != nil {
		writeJSON(t, filepath.Join(dir, "archive.json"), archive)
	}
	moved, err := Migrate(path, noOlder)
	if err != nil || !moved {
		t.Fatalf("Migrate: %v, %v", moved, err)
	}
	return path
}

func TestMigrate_RoundTrip(t *testing.T) {
	path := migrated(t, richManifest(), richArchive())
	dir := filepath.Dir(path)

	got, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := sameRecord(richManifest(), got); err != nil {
		t.Errorf("open docks: %v", err)
	}
	if got.Docks[0].Name != "labs" {
		t.Errorf("the docks' order is not kept: %s first", got.Docks[0].Name)
	}
	archive, err := LoadArchive(filepath.Join(dir, "archive.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := sameRecord(richArchive(), archive); err != nil {
		t.Errorf("closed bays: %v", err)
	}

	for _, name := range []string{"manifest.json", "archive.json"} {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := Parse(data); err == nil {
			t.Errorf("an older program can still read %s", name)
		}
		if _, err := os.Stat(filepath.Join(dir, name+".migrated")); err != nil {
			t.Errorf("%s.migrated: %v", name, err)
		}
	}

	// The windows are trees of splits.
	var rb recordBay
	data, err := os.ReadFile(filepath.Join(dir, RecordDir, bayFile("labs", "b2")))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &rb); err != nil {
		t.Fatal(err)
	}
	if len(rb.Windows) != 2 || len(rb.Windows[0].Layout) != 1 {
		t.Fatalf("windows: %+v", rb.Windows)
	}
	agent := rb.Windows[0].Layout[0]
	if agent.Pane != 1 || len(agent.Splits) != 2 || agent.Splits[0].Pane != 2 || agent.Splits[0].Splits[0].Pane != 3 || agent.Splits[1].Pane != 4 {
		t.Errorf("window 1: %+v", agent)
	}
	if w := rb.Windows[1]; w.Group != 3 || len(w.Layout) != 2 || w.Layout[1].From != 2 {
		t.Errorf("window 3: %+v", w)
	}
	if strings.Contains(string(data), "%1") || strings.Contains(string(data), "last_active") {
		t.Errorf("the bay's file holds what belongs in state.json:\n%s", data)
	}

	again, err := Migrate(path, noOlder)
	if again || err != nil {
		t.Errorf("a second Migrate: %v, %v", again, err)
	}
}

func TestMigrate_NoManifest(t *testing.T) {
	path := filepath.Join(t.TempDir(), "manifest.json")
	if moved, err := Migrate(path, noOlder); err != nil || !moved {
		t.Fatalf("Migrate: %v, %v", moved, err)
	}
	m, err := Load(path)
	if err != nil || len(m.Docks) != 0 {
		t.Fatalf("Load: %+v, %v", m, err)
	}
	if err := UpdateAll(path, func(m *Manifest) (bool, error) { return true, m.AddDock(Dock{Name: "labs"}) }); err != nil {
		t.Fatal(err)
	}
	if m, err := Load(path); err != nil || m.FindDock("labs") == nil {
		t.Fatalf("Load after adding a dock: %+v, %v", m, err)
	}
}

func TestMigrate_RefusesWhileOlderProgramsRun(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "manifest.json")
	writeJSON(t, path, richManifest())
	before, _ := os.ReadFile(path)
	moved, err := Migrate(path, func() ([]string, error) { return []string{"bay docket view (pid 12)"}, nil })
	if moved || !errors.Is(err, ErrOlderPrograms) || !strings.Contains(err.Error(), "pid 12") {
		t.Fatalf("Migrate: %v, %v", moved, err)
	}
	after, _ := os.ReadFile(path)
	if string(before) != string(after) || HasRecord(path) {
		t.Error("a refused migration changed something")
	}
}

// A record that cannot hold the manifest is not put in place.
func TestMigrate_StopsOnADifference(t *testing.T) {
	m := richManifest()
	m.Docks[0].Bays[0].Surfaces[1].Tmux.SplitFrom = 4
	m.Docks[0].Bays[0].Surfaces[4].Tmux.SplitFrom = 2
	dir := t.TempDir()
	path := filepath.Join(dir, "manifest.json")
	writeJSON(t, path, m)
	if moved, err := Migrate(path, noOlder); moved || err == nil || !strings.Contains(err.Error(), "loop") {
		t.Fatalf("Migrate: %v, %v", moved, err)
	}
	if HasRecord(path) {
		t.Error("the record was put in place")
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), RecordDir) {
			t.Errorf("left %s", e.Name())
		}
	}
	if _, err := Load(path); err != nil {
		t.Errorf("manifest.json can no longer be read: %v", err)
	}
}

func TestRecord_UpdateDockWritesOnlyItsDock(t *testing.T) {
	path := migrated(t, richManifest(), nil)
	root := filepath.Join(filepath.Dir(path), RecordDir)
	other := filepath.Join(root, dockFile("aaa-second"))
	stamp := func(p string) string {
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		return info.ModTime().String() + fmt.Sprint(info.Size())
	}
	otherBefore, bayBefore := stamp(other), stamp(filepath.Join(root, bayFile("labs", "w3")))
	changedBefore, err := ChangedAt(path)
	if err != nil {
		t.Fatal(err)
	}
	old := changedBefore.Add(-time.Hour)
	if err := os.Chtimes(filepath.Join(root, changedFile), old, old); err != nil {
		t.Fatal(err)
	}

	if err := UpdateDock(path, "labs", func(m *Manifest, d *Dock) (bool, error) {
		d.FindBayByID("b2").Description = "new words"
		return true, d.AddBay(Bay{ID: "b40", Type: BayTypeWorktree})
	}); err != nil {
		t.Fatal(err)
	}
	if stamp(other) != otherBefore || stamp(filepath.Join(root, bayFile("labs", "w3"))) != bayBefore {
		t.Error("a file the change did not touch was written")
	}
	if at, err := ChangedAt(path); err != nil || !at.After(old) {
		t.Errorf("ChangedAt after a change: %v, %v", at, err)
	}
	m, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if b := m.FindDock("labs").FindBayByID("b2"); b.Description != "new words" {
		t.Errorf("description: %q", b.Description)
	}
	if m.FindDock("labs").FindBayByID("b40") == nil {
		t.Error("the new bay is missing")
	}

	if err := UpdateDock(path, "labs", func(m *Manifest, d *Dock) (bool, error) {
		return true, d.RemoveBay("b40")
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, bayFile("labs", "b40"))); !os.IsNotExist(err) {
		t.Errorf("the removed bay's file is still there: %v", err)
	}

	err = UpdateDock(path, "labs", func(m *Manifest, d *Dock) (bool, error) {
		m.FindDock("aaa-second").Agent = "codex"
		return true, nil
	})
	if !errors.Is(err, ErrOutsideDock) {
		t.Errorf("a change to another dock: %v", err)
	}
	err = UpdateDock(path, "new", func(m *Manifest, d *Dock) (bool, error) {
		return true, m.AddDock(Dock{Name: "new"})
	})
	if err == nil {
		t.Error("UpdateDock added an open dock")
	}
}

// Many changes to one dock at once, and to two docks at once, are all
// kept.
func TestRecord_ChangesAtOnce(t *testing.T) {
	path := migrated(t, richManifest(), nil)
	const each = 15
	var wg sync.WaitGroup
	errs := make(chan error, 5*each)
	for w := range 4 {
		dock := []string{"labs", "aaa-second"}[w%2]
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range each {
				id := fmt.Sprintf("b%d", 1000+w*100+i)
				errs <- UpdateDock(path, dock, func(m *Manifest, d *Dock) (bool, error) {
					return true, d.AddBay(Bay{ID: id, Type: BayTypeWorktree})
				})
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for range each {
			errs <- UpdateAll(path, func(m *Manifest) (bool, error) {
				m.RecordDescribeFailure(1, "x")
				return true, nil
			})
		}
	}()
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	m, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(m.FindDock("labs").Bays); n != 3+2*each {
		t.Errorf("labs has %d bays, want %d", n, 3+2*each)
	}
	if n := len(m.FindDock("aaa-second").Bays); n != 2*each {
		t.Errorf("aaa-second has %d bays, want %d", n, 2*each)
	}
	if m.Describe.ConsecutiveFailures != 2+each {
		t.Errorf("describe failures: %d", m.Describe.ConsecutiveFailures)
	}
}

// A dock whose removal stopped part way is gone to readers, and the next
// change to the whole record removes the rest of its files.
// A rename of a dock that stopped before whole.json was written leaves
// the dock under its old name; the next change to the whole record
// removes the new name's files.
func TestRecord_RenameStoppedPartWay(t *testing.T) {
	path := migrated(t, richManifest(), richArchive())
	root := filepath.Join(filepath.Dir(path), RecordDir)
	renamed, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	renamed.FindDock("labs").Name = "lab"
	files, err := encodeRecord(renamed)
	if err != nil {
		t.Fatal(err)
	}
	for rel, data := range files {
		if inDock(rel, "lab") {
			if err := os.MkdirAll(filepath.Dir(filepath.Join(root, rel)), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, rel), data, 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}

	m, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if m.FindDock("labs") == nil || m.FindDock("lab") != nil {
		t.Errorf("docks after the stopped rename: %d, labs %v, lab %v", len(m.Docks), m.FindDock("labs") != nil, m.FindDock("lab") != nil)
	}
	if problems := CheckRecord(path); len(problems) == 0 {
		t.Error("bay doctor finds nothing")
	}
	if err := UpdateAll(path, func(m *Manifest) (bool, error) { return true, nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, dockFile("lab"))); !os.IsNotExist(err) {
		t.Errorf("dock.json of the new name: %v", err)
	}
	if problems := CheckRecord(path); len(problems) != 0 {
		t.Errorf("bay doctor: %v", problems)
	}
}

// A dock that whole.json names and that has no dock.json is an error, not
// a dock that is gone.
func TestRecord_MissingDockFile(t *testing.T) {
	path := migrated(t, richManifest(), nil)
	root := filepath.Join(filepath.Dir(path), RecordDir)
	if err := os.Remove(filepath.Join(root, dockFile("labs"))); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Error("loaded a record whose dock has no dock.json")
	}
	if err := UpdateAll(path, func(m *Manifest) (bool, error) { return true, nil }); err == nil {
		t.Error("changed a record whose dock has no dock.json")
	}
	if _, err := os.Stat(filepath.Join(root, bayFile("labs", "w3"))); err != nil {
		t.Errorf("a bay of the dock with no dock.json: %v", err)
	}
}

// An update that waits for manifest.json's lock while the record moves
// makes its change in the record, and an older program's write cannot
// undo the move.
func TestMigrate_UpdateThatWaits(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "manifest.json")
	writeJSON(t, path, richManifest())
	done := make(chan error, 1)
	older := func() ([]string, error) {
		go func() {
			done <- LockedUpdate(path, func(m *Manifest) error {
				m.FindDock("labs").Path = "/changed"
				return nil
			})
		}()
		time.Sleep(100 * time.Millisecond)
		return nil, nil
	}
	if moved, err := Migrate(path, older); err != nil || !moved {
		t.Fatalf("Migrate: %v, %v", moved, err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	m, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := m.FindDock("labs").Path; got != "/changed" {
		t.Errorf("the dock's path = %q, want the change made while the record moved", got)
	}
	if data, _ := os.ReadFile(path); !IsMovedNotice(data) {
		t.Errorf("manifest.json = %.40q, want the notice", data)
	}
	if _, err := os.Stat(path + ".after-migration"); !os.IsNotExist(err) {
		t.Errorf("manifest.json.after-migration: %v", err)
	}
}

func TestRecord_RemoveDock(t *testing.T) {
	path := migrated(t, richManifest(), nil)
	if err := UpdateAll(path, func(m *Manifest) (bool, error) { return true, m.RemoveDock("labs") }); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(path), RecordDir, dockDir("labs"))); !os.IsNotExist(err) {
		t.Errorf("the removed dock's folder: %v", err)
	}
	m, err := Load(path)
	if err != nil || len(m.Docks) != 1 {
		t.Fatalf("Load: %+v, %v", m, err)
	}
}

func TestRecord_ArchiveAddsADock(t *testing.T) {
	path := migrated(t, richManifest(), nil)
	archivePath := filepath.Join(filepath.Dir(path), "archive.json")
	if err := UpdateDock(archivePath, "labs", func(a *Manifest, d *Dock) (bool, error) {
		if d == nil {
			_ = a.AddDock(Dock{Name: "labs"})
			d = a.FindDock("labs")
		}
		return true, d.AddBay(Bay{ID: "b2", Name: "auth-fix", Type: BayTypeWorktree})
	}); err != nil {
		t.Fatal(err)
	}
	a, err := LoadArchive(archivePath)
	if err != nil || a.FindDock("labs") == nil || a.FindDock("labs").FindBayByID("b2") == nil {
		t.Fatalf("archive: %+v, %v", a, err)
	}
	m, err := Load(path)
	if err != nil || len(m.FindDock("labs").Bays) != 3 {
		t.Fatalf("the open docks changed: %v", err)
	}
}

func TestRecord_RefusesANewerFormat(t *testing.T) {
	path := migrated(t, richManifest(), nil)
	file := filepath.Join(filepath.Dir(path), RecordDir, bayFile("labs", "w3"))
	data, _ := os.ReadFile(file)
	data = []byte(strings.Replace(string(data), `"format": 1`, `"format": 3`, 1))
	if err := os.WriteFile(file, data, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil || !strings.Contains(err.Error(), "newer") {
		t.Errorf("Load: %v", err)
	}
}

// A crash after the record is in place, before manifest.json is replaced,
// is finished by the next Migrate.
func TestMigrate_FinishesTheMove(t *testing.T) {
	path := migrated(t, richManifest(), nil)
	dir := filepath.Dir(path)
	kept, err := os.ReadFile(path + ".migrated")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, kept, 0o644); err != nil {
		t.Fatal(err)
	}
	if moved, err := Migrate(path, noOlder); moved || err != nil {
		t.Fatalf("Migrate: %v, %v", moved, err)
	}
	data, _ := os.ReadFile(path)
	if !IsMovedNotice(data) {
		t.Error("manifest.json was not replaced")
	}
	if _, err := os.Stat(filepath.Join(dir, "manifest.json.after-migration")); err != nil {
		t.Errorf("the second copy: %v", err)
	}
}

// Every field the record's files are written with is named in the schema.
func TestSchema_NamesEveryField(t *testing.T) {
	path := migrated(t, richManifest(), richArchive())
	if problems := CheckRecord(path); len(problems) != 0 {
		t.Errorf("bay doctor: %v", problems)
	}
	var schema map[string]any
	if err := json.Unmarshal([]byte(schemaJSON), &schema); err != nil {
		t.Fatalf("schema.json is not JSON: %v", err)
	}
}

// TestMigrate_Copies moves each data folder in $BAY_RECORD_COPIES, copies
// of real data kept outside the repository, into a record.
func TestMigrate_Copies(t *testing.T) {
	root := os.Getenv("BAY_RECORD_COPIES")
	if root == "" {
		t.Skip("BAY_RECORD_COPIES names no folder of copies")
	}
	dirs, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range dirs {
		t.Run(d.Name(), func(t *testing.T) {
			path := filepath.Join(root, d.Name(), "manifest.json")
			if HasRecord(path) {
				t.Skip("already moved")
			}
			moved, err := Migrate(path, noOlder)
			if err != nil || !moved {
				t.Fatalf("Migrate: %v, %v", moved, err)
			}
			if problems := CheckRecord(path); len(problems) > 0 {
				t.Errorf("bay doctor: %v", problems)
			}
		})
	}
}

// Reads while bays are added and removed see whole records.
func TestRecord_ReadsWhileChanging(t *testing.T) {
	path := migrated(t, richManifest(), nil)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := range 30 {
			id := fmt.Sprintf("b%d", 2000+i)
			_ = UpdateDock(path, "labs", func(m *Manifest, d *Dock) (bool, error) { return true, d.AddBay(Bay{ID: id, Type: BayTypeWorktree}) })
			_ = UpdateDock(path, "labs", func(m *Manifest, d *Dock) (bool, error) { return true, d.RemoveBay(id) })
		}
	}()
	for {
		select {
		case <-done:
			return
		default:
		}
		if _, err := Load(path); err != nil {
			t.Fatalf("Load while changing: %v", err)
		}
	}
}

// The move keeps the conversation that an older bay recorded for a pane of
// an open bay, under its old name too.
func TestMigrate_KeepsOpenConversations(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "manifest.json")
	old := `{"version": 7, "docks": [{"name": "labs", "path": "/labs", "bays": [{"id": "b1", "name": "one", "type": "worktree", "surfaces": [
		{"id": 1, "name": "agent", "type": "agent", "backend": "tmux-pane", "session": {"program": "claude", "login": "/l", "id": "x", "transcript": "/l/x.jsonl"}},
		{"id": 2, "name": "other", "type": "agent", "backend": "tmux-pane", "conversation": {"program": "codex", "id": "y"}}]}]}]}`
	if err := os.WriteFile(path, []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	if moved, err := Migrate(path, func() ([]string, error) { return nil, nil }); err != nil || !moved {
		t.Fatalf("Migrate: %v, %v", moved, err)
	}
	m, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	s := m.FindDock("labs").FindBayByID("b1").Surfaces
	if want := (Conversation{Program: "claude", Login: "/l", ID: "x", File: "/l/x.jsonl"}); s[0].Conversation == nil || !reflect.DeepEqual(*s[0].Conversation, want) {
		t.Errorf("recorded as session: %+v, want %+v", s[0].Conversation, want)
	}
	if s[1].Conversation == nil || s[1].Conversation.ID != "y" {
		t.Errorf("recorded as conversation: %+v", s[1].Conversation)
	}
}

// The move builds the record where a restore left only the record's locks.
func TestMigrate_WhereOnlyLocksAre(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "manifest.json")
	writeJSON(t, path, richManifest())
	if err := os.MkdirAll(filepath.Join(dir, RecordDir, RecordLocksDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(RecordLockPath(path), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	was, err := os.Stat(RecordLockPath(path))
	if err != nil {
		t.Fatal(err)
	}
	if moved, err := Migrate(path, func() ([]string, error) { return nil, nil }); err != nil || !moved {
		t.Fatalf("Migrate: %v, %v", moved, err)
	}
	if !HasRecord(path) {
		t.Error("no record after the move")
	}
	if is, err := os.Stat(RecordLockPath(path)); err != nil || !os.SameFile(was, is) {
		t.Errorf("the move replaced all.lock, which an update can be waiting on: %v", err)
	}
}
