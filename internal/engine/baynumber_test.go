package engine

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/panes"
)

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func reserve(t *testing.T, eng *Engine) string {
	t.Helper()
	id, err := eng.reserveBayID()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestReserveBayID_OldManifest(t *testing.T) {
	eng, dir := testEngine(t)
	old := `{"version":7,"docks":[{"name":"labs","path":"` + dir + `/repos/labs","bays":[{"id":"b30","name":"x","type":"worktree","path":"` + dir + `/repos/labs-worktrees/b30","surfaces":[]}]}]}`
	write(t, eng.manifestPath, old)
	if a, b := reserve(t, eng), reserve(t, eng); a != "b1001" || b != "b1002" {
		t.Errorf("got %s, %s", a, b)
	}
	if data, _ := os.ReadFile(eng.manifestPath); string(data) != old {
		t.Error("the manifest changed")
	}
}

// A manifest that loses everything, as a restored backup or an older bay
// can leave it, gives out no number again.
func TestReserveBayID_RestoredManifest(t *testing.T) {
	eng, dir := testEngine(t)
	backup, _ := os.ReadFile(eng.manifestPath)
	ext := filepath.Join(dir, "plain")
	os.MkdirAll(ext, 0o755)
	if _, err := eng.BayNew(BayNewOptions{Dock: "labs", Shell: true, Dir: ext}); err != nil {
		t.Fatal(err)
	}
	write(t, eng.manifestPath, string(backup))
	write(t, eng.archivePath, "not json")
	if id := reserve(t, eng); id != "b1002" {
		t.Errorf("got %s, want b1002", id)
	}
}

// With the stored number lost, each place a number is kept counts.
func TestRebuildBayNumber(t *testing.T) {
	sources := map[string]func(t *testing.T, eng *Engine, dir string){
		"manifest": func(t *testing.T, eng *Engine, dir string) {
			manifest.LockedUpdate(eng.manifestPath, func(m *manifest.Manifest) error {
				m.Docks[0].Bays = append(m.Docks[0].Bays, manifest.Bay{ID: "b1040"})
				return nil
			})
		},
		"archive": func(t *testing.T, eng *Engine, dir string) {
			write(t, eng.archivePath, `{"version":7,"docks":[{"name":"gone","bays":[{"id":"b1040","name":""}]}]}`)
		},
		"folder": func(t *testing.T, eng *Engine, dir string) {
			os.MkdirAll(filepath.Join(dir, "repos", "labs-worktrees", "b1040"), 0o755)
		},
		"folder of a closed dock": func(t *testing.T, eng *Engine, dir string) {
			write(t, eng.archivePath, `{"version":7,"docks":[{"name":"gone","bays":[{"id":"b7","name":"","type":"worktree","path":"`+dir+`/gone/b7"}]}]}`)
			os.MkdirAll(filepath.Join(dir, "gone", "b1040"), 0o755)
		},
		"item": func(t *testing.T, eng *Engine, dir string) {
			write(t, filepath.Join(eng.DocketState, "items", "x", "item.json"), `{"name":"x","questions":[{"bay":"loom/b1040"}]}`)
		},
		"record": func(t *testing.T, eng *Engine, dir string) {
			write(t, filepath.Join(eng.DocketState, "items", "x", "record.md"), "closed b1040, commit b8406141 or b123456, past b99999\n")
		},
	}
	for name, put := range sources {
		t.Run(name, func(t *testing.T) {
			eng, dir := testEngine(t)
			eng.DocketState = filepath.Join(dir, "docket")
			manifest.LockedUpdate(eng.manifestPath, func(m *manifest.Manifest) error {
				m.Docks[0].Bays = append(m.Docks[0].Bays, manifest.Bay{ID: "b30"})
				return nil
			})
			put(t, eng, dir)
			if id := reserve(t, eng); id != "b1041" {
				t.Errorf("got %s, want b1041", id)
			}
		})
	}
}

// When it is not certain which numbers were given out, none is.
func TestRebuildBayNumber_Refuses(t *testing.T) {
	cases := map[string]func(t *testing.T, eng *Engine, dir string){
		"archive": func(t *testing.T, eng *Engine, dir string) {
			write(t, eng.archivePath, "not json")
		},
		"stray folder": func(t *testing.T, eng *Engine, dir string) {
			os.MkdirAll(filepath.Join(dir, "repos", "labs-worktrees", "b999999"), 0o755)
		},
		"unreadable item": func(t *testing.T, eng *Engine, dir string) {
			os.MkdirAll(filepath.Join(eng.DocketState, "items", "a", "record.md"), 0o755)
		},
	}
	for name, put := range cases {
		t.Run(name, func(t *testing.T) {
			eng, dir := testEngine(t)
			eng.DocketState = filepath.Join(dir, "docket")
			put(t, eng, dir)
			_, err := eng.reserveBayID()
			if err == nil || !strings.Contains(err.Error(), eng.bayNumberPath()) {
				t.Fatalf("err = %v, want one that names the file", err)
			}
			if text := err.Error(); !strings.HasPrefix(text, "bay did not make a bay") || !strings.Contains(text, "echo <number> > ") || strings.Contains(text, "parsing manifest") {
				t.Errorf("the message does not say what happened and what to do:\n%s", text)
			}
			if name == "archive" && !strings.Contains(err.Error(), eng.archivePath) {
				t.Errorf("the message does not name the damaged file:\n%v", err)
			}
			// Written by hand, the number is used whatever the damage.
			write(t, eng.bayNumberPath(), "1200\n")
			if id := reserve(t, eng); id != "b1200" {
				t.Errorf("got %s, want b1200", id)
			}
		})
	}
}

func TestReserveBayID_DamagedFile(t *testing.T) {
	for _, text := range []string{"", "x", "12", "01005", "+1005", "-1005", "1005x", "1005 1006", "\x00", "99999999999999999999"} {
		eng, _ := testEngine(t)
		write(t, eng.bayNumberPath(), text)
		if id, err := eng.reserveBayID(); err == nil {
			t.Errorf("%q gave %s", text, id)
		}
	}
}

func TestReserveBayID_SkipsOneInUse(t *testing.T) {
	eng, dir := testEngine(t)
	write(t, eng.bayNumberPath(), "1001\n")
	os.MkdirAll(filepath.Join(dir, "repos", "labs-worktrees", "b1001"), 0o755)
	if id := reserve(t, eng); id != "b1002" {
		t.Errorf("got %s, want b1002", id)
	}
}

func TestReserveBayID_Concurrent(t *testing.T) {
	eng, _ := testEngine(t)
	var mu sync.Mutex
	seen := map[string]bool{}
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			id, err := eng.reserveBayID()
			mu.Lock()
			defer mu.Unlock()
			if err != nil || seen[id] {
				t.Errorf("id %q seen=%v err=%v", id, seen[id], err)
			}
			seen[id] = true
		})
	}
	wg.Wait()
}

// An older bay can give a number to a bay while a new one is being made.
func TestBayNew_RefusesAnIDInUse(t *testing.T) {
	eng, dir := testEngine(t)
	ext := filepath.Join(dir, "plain")
	os.MkdirAll(ext, 0o755)
	mock := mockOf(eng)
	eng.Panes = panes.Tmux(windowHook{mock, func() {
		manifest.LockedUpdate(eng.manifestPath, func(m *manifest.Manifest) error {
			m.Docks[0].Bays = append(m.Docks[0].Bays, manifest.Bay{ID: "b1001", Name: "old"})
			return nil
		})
	}})
	if _, err := eng.BayNew(BayNewOptions{Dock: "labs", Shell: true, Dir: ext}); err == nil || !strings.Contains(err.Error(), "b1001") {
		t.Errorf("err = %v, want a refusal of b1001", err)
	}
}

func TestBayNew_NumbersOverAllDocks(t *testing.T) {
	eng, dir := testEngine(t)
	other := makeCheckout(t, filepath.Join(dir, "repos", "other"))
	if err := eng.DockNew("other", other, "", "claude", ""); err != nil {
		t.Fatal(err)
	}
	ext := filepath.Join(dir, "b1005")
	os.MkdirAll(ext, 0o755)
	var got []string
	for _, opts := range []BayNewOptions{{Dock: "labs", Shell: true}, {Dock: "other", Shell: true}, {Dock: "labs", Shell: true, Dir: ext}} {
		bay, err := eng.BayNew(opts)
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, bay.ID+"="+BayCompactLabel(bay))
	}
	if fmt.Sprint(got) != "[b1001=b1001 b1002=b1002 b1003=b1003]" {
		t.Errorf("ids = %v", got)
	}
}

// A bay that an older program made and closed holds its number in the
// archive, above the stored one.
func TestReserveBayID_ArchiveAboveStored(t *testing.T) {
	eng, _ := testEngine(t)
	write(t, eng.bayNumberPath(), "1001\n")
	write(t, eng.archivePath, `{"version":7,"docks":[{"name":"labs","bays":[{"id":"b1002","name":""}]}]}`)
	if id := reserve(t, eng); id != "b1003" {
		t.Errorf("got %s, want b1003", id)
	}
}

func TestBayLabel_FolderNamedLikeAnotherBay(t *testing.T) {
	for _, dir := range []string{"b30", "b1005"} {
		b := &manifest.Bay{ID: "b1001", Path: "/x/" + dir}
		if got := BayCompactLabel(b); got != "b1001" {
			t.Errorf("%s: label %q", dir, got)
		}
	}
}

func item(t *testing.T, eng *Engine, dir, name, text string) {
	t.Helper()
	eng.DocketState = filepath.Join(dir, "docket")
	write(t, filepath.Join(eng.DocketState, "items", "x", name), text)
}

// A stored number that is too low, as a restored data folder or a person
// leaves it, does not give out a number that an item names.
func TestReserveBayID_StoredBelowItems(t *testing.T) {
	for name, c := range map[string]struct{ file, text, want string }{
		"text":            {"record.md", "closed labs/b1040", "b1041"},
		"reference":       {"item.json", `{"questions":[{"bay":"labs/b2500"}]}`, "b2501"},
		"text above both": {"item.json", `{"questions":[{"bay":"labs/b2500"}],"x":"and b2600, to b99999"}`, "b2601"},
	} {
		t.Run(name, func(t *testing.T) {
			eng, dir := testEngine(t)
			write(t, eng.bayNumberPath(), "1001\n")
			item(t, eng, dir, c.file, c.text)
			if id := reserve(t, eng); id != c.want {
				t.Errorf("got %s, want %s", id, c.want)
			}
		})
	}
}

// The data folder is gone, and items name bays: refuse.
func TestReserveBayID_DataFolderLost(t *testing.T) {
	eng, dir := testEngine(t)
	item(t, eng, dir, "item.json", `{"questions":[{"bay":"labs/b2500"}],"x":"labs/b1040"}`)
	os.Remove(eng.manifestPath)
	if _, err := eng.reserveBayID(); err == nil || !strings.Contains(err.Error(), eng.bayNumberPath()) {
		t.Fatalf("err = %v, want a refusal that names the file", err)
	}
}

func TestReserveBayID_LeftoverTemporaryFile(t *testing.T) {
	eng, _ := testEngine(t)
	write(t, eng.bayNumberPath()+".tmp", "77777 and a long leftover from a crash")
	if a, b := reserve(t, eng), reserve(t, eng); a != "b1001" || b != "b1002" {
		t.Errorf("got %s, %s", a, b)
	}
}

// The number cannot be stored: nothing is given out, and the stored one
// stays.
func TestReserveBayID_FailedWrite(t *testing.T) {
	eng, _ := testEngine(t)
	write(t, eng.bayNumberPath(), "1007\n")
	os.Mkdir(eng.bayNumberPath()+".tmp", 0o755)
	if id, err := eng.reserveBayID(); err == nil {
		t.Fatalf("gave %s", id)
	}
	os.Remove(eng.bayNumberPath() + ".tmp")
	if id := reserve(t, eng); id != "b1007" {
		t.Errorf("got %s, want b1007", id)
	}
}

// The bay is not added after its number is stored: the number is skipped.
func TestBayNew_FailureAfterReserving(t *testing.T) {
	eng, _ := testEngine(t)
	mock := mockOf(eng)
	old := eng.manifestPath
	eng.Panes = panes.Tmux(windowHook{mock, func() { eng.manifestPath = filepath.Join(old, "gone") }})
	if _, err := eng.BayNew(BayNewOptions{Dock: "labs", Shell: true}); err == nil {
		t.Fatal("expected a failure")
	}
	eng.manifestPath, eng.Panes = old, panes.Tmux(mock)
	if id := reserve(t, eng); id != "b1002" {
		t.Errorf("got %s, want b1002", id)
	}
}

// Processes, not only goroutines, get different numbers.
func TestReserveBayID_Processes(t *testing.T) {
	if path := os.Getenv("BAY_TEST_MANIFEST"); path != "" {
		eng := &Engine{manifestPath: path, archivePath: path + ".archive"}
		for range 10 {
			fmt.Println("ID", reserve(t, eng))
		}
		return
	}
	eng, _ := testEngine(t)
	var mu sync.Mutex
	var wg sync.WaitGroup
	seen := map[string]bool{}
	for range 6 {
		wg.Go(func() {
			cmd := exec.Command(os.Args[0], "-test.run=^TestReserveBayID_Processes$", "-test.v")
			cmd.Env = append(os.Environ(), "BAY_TEST_MANIFEST="+eng.manifestPath)
			out, err := cmd.CombinedOutput()
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				t.Errorf("%v: %s", err, out)
			}
			for _, line := range strings.Split(string(out), "\n") {
				if id, ok := strings.CutPrefix(line, "ID "); ok {
					if seen[id] {
						t.Errorf("%s given twice", id)
					}
					seen[id] = true
				}
			}
		})
	}
	wg.Wait()
	if len(seen) != 60 {
		t.Errorf("%d numbers, want 60", len(seen))
	}
}
