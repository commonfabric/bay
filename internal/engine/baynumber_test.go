package engine

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/tmux"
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
			// Written by hand, the number is used whatever the damage.
			write(t, eng.bayNumberPath(), "1200\n")
			if id := reserve(t, eng); id != "b1200" {
				t.Errorf("got %s, want b1200", id)
			}
		})
	}
}

func TestReserveBayID_DamagedFile(t *testing.T) {
	for _, text := range []string{"", "x", "12"} {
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
	mock := eng.Tmux.(*tmux.Mock)
	eng.Tmux = windowHook{mock, func() {
		manifest.LockedUpdate(eng.manifestPath, func(m *manifest.Manifest) error {
			m.Docks[0].Bays = append(m.Docks[0].Bays, manifest.Bay{ID: "b1001", Name: "old"})
			return nil
		})
	}}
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
