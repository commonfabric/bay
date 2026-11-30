package engine

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/manifest/manifesttest"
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

func TestReserveBayID_OldManifestGetsACounter(t *testing.T) {
	eng, dir := testEngine(t)
	old := `{"version":7,"docks":[{"name":"labs","path":"` + dir + `/repos/labs","bays":[{"id":"b30","name":"x","type":"worktree","path":"` + dir + `/repos/labs-worktrees/b30","surfaces":[]}]}]}`
	write(t, eng.manifestPath, old)

	if id := reserve(t, eng); id != "b1001" {
		t.Errorf("first = %s, want b1001", id)
	}
	if id := reserve(t, eng); id != "b1002" {
		t.Errorf("second = %s, want b1002", id)
	}
	m, _ := eng.LoadManifest()
	if m.NextBayNumber != 1003 || m.Docks[0].Bays[0].ID != "b30" {
		t.Errorf("counter %d, old bay %q", m.NextBayNumber, m.Docks[0].Bays[0].ID)
	}
	backup, err := os.ReadFile(eng.manifestPath + ".before-bay-numbers")
	if err != nil || string(backup) != old {
		t.Errorf("backup = %q, %v; want the manifest as it was", backup, err)
	}
}

// Each place a number is kept moves a missing counter, and one that a
// restored backup moved backwards, above it.
func TestNextBayNumber_Rebuilt(t *testing.T) {
	sources := map[string]func(t *testing.T, eng *Engine, dir string){
		"manifest": func(t *testing.T, eng *Engine, dir string) {
			m, _ := eng.LoadManifest()
			m.Docks[0].Bays = append(m.Docks[0].Bays, manifest.Bay{ID: "b1040"})
			if err := manifesttest.Save(eng.manifestPath, m); err != nil {
				t.Fatal(err)
			}
		},
		"archive": func(t *testing.T, eng *Engine, dir string) {
			write(t, eng.archivePath, `{"version":7,"docks":[{"name":"gone","bays":[{"id":"b1040","name":""}]}]}`)
		},
		"folder": func(t *testing.T, eng *Engine, dir string) {
			os.MkdirAll(filepath.Join(dir, "repos", "labs-worktrees", "b1040"), 0o755)
		},
		"item": func(t *testing.T, eng *Engine, dir string) {
			write(t, filepath.Join(eng.DocketState, "items", "x", "item.json"), `{"name":"x","questions":[{"bay":"loom/b1040"}]}`)
		},
		"record": func(t *testing.T, eng *Engine, dir string) {
			write(t, filepath.Join(eng.DocketState, "items", "x", "record.md"), "closed loom:b1040, commit x/b12345678, word b9999\n")
		},
	}
	for name, put := range sources {
		for _, counter := range []int{0, 1005} {
			t.Run(fmt.Sprintf("%s from %d", name, counter), func(t *testing.T) {
				eng, dir := testEngine(t)
				eng.DocketState = filepath.Join(dir, "docket")
				put(t, eng, dir)
				manifest.LockedUpdate(eng.manifestPath, func(m *manifest.Manifest) error {
					m.NextBayNumber = counter
					return nil
				})
				if id := reserve(t, eng); id != "b1041" {
					t.Errorf("got %s, want b1041", id)
				}
			})
		}
	}
}

func TestNextBayNumber_UnreadableArchive(t *testing.T) {
	eng, _ := testEngine(t)
	write(t, eng.archivePath, "not json")
	if _, err := eng.reserveBayID(); err == nil || !strings.Contains(err.Error(), "archive") {
		t.Fatalf("no counter: err = %v, want one about the archive", err)
	}
	manifest.LockedUpdate(eng.manifestPath, func(m *manifest.Manifest) error {
		m.NextBayNumber = 1010
		return nil
	})
	if id := reserve(t, eng); id != "b1010" {
		t.Errorf("with a counter: got %s, want b1010", id)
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

func TestBayNew_NumbersOverAllDocks(t *testing.T) {
	eng, dir := testEngine(t)
	other := makeCheckout(t, filepath.Join(dir, "repos", "other"))
	if err := eng.DockNew("other", other, "", "claude", ""); err != nil {
		t.Fatal(err)
	}
	ext := filepath.Join(dir, "plain")
	os.MkdirAll(ext, 0o755)
	var got []string
	for _, opts := range []BayNewOptions{{Dock: "labs", Shell: true}, {Dock: "other", Shell: true}, {Dock: "labs", Shell: true, Dir: ext}} {
		bay, err := eng.BayNew(opts)
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, bay.ID)
	}
	if fmt.Sprint(got) != "[b1001 b1002 b1003]" {
		t.Errorf("ids = %v", got)
	}
}

func TestNextBayNumber_TextFarAboveIsIgnored(t *testing.T) {
	eng, dir := testEngine(t)
	eng.DocketState = filepath.Join(dir, "docket")
	write(t, filepath.Join(eng.DocketState, "items", "x", "record.md"), "such as labs/b999999 or labs/b2001, after labs/b1003\n")
	if id := reserve(t, eng); id != "b1004" {
		t.Errorf("got %s, want b1004", id)
	}
}
