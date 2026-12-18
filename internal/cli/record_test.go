package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/config"
	"github.com/commonfabric/bay/internal/manifest"
)

func TestMoveRecord(t *testing.T) {
	dir := t.TempDir()
	p := config.Paths{DataDir: dir, ManifestFile: filepath.Join(dir, "manifest.json"), ArchiveFile: filepath.Join(dir, "archive.json")}
	if err := os.WriteFile(p.ManifestFile, []byte(`{"version":7,"docks":[{"name":"labs","bays":[]}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	recordMoves = true
	defer func() { recordMoves = false; olderBayPrograms = findOlderBayPrograms }()
	asked := 0
	older := []string{"pid 12, /usr/local/bin/bay (an older build), started Dec 1 10:00"}
	olderBayPrograms = func(string) ([]string, error) { asked++; return older, nil }

	t0 := time.Now()
	moveRecord(p, t0)
	if manifest.HasRecord(p.ManifestFile) || asked != 1 {
		t.Fatalf("moved while an older program runs (asked %d)", asked)
	}
	var out bytes.Buffer
	if checkRecord(&out, p) || !strings.Contains(out.String(), "pid 12") {
		t.Errorf("bay doctor: %s", out.String())
	}

	moveRecord(p, t0.Add(10*time.Second))
	if asked != 1 {
		t.Error("tried again within a minute")
	}

	older = nil
	note := filepath.Join(dir, recordMoveNote)
	old := t0.Add(-2 * recordRetryOlder)
	if err := os.Chtimes(note, old, old); err != nil {
		t.Fatal(err)
	}
	moveRecord(p, t0)
	if !manifest.HasRecord(p.ManifestFile) || asked != 2 {
		t.Fatalf("not moved once no older program runs (asked %d)", asked)
	}
	if _, err := os.Stat(note); !os.IsNotExist(err) {
		t.Errorf("the note is kept: %v", err)
	}
	m, err := manifest.Load(p.ManifestFile)
	if err != nil || m.FindDock("labs") == nil {
		t.Fatalf("Load: %+v, %v", m, err)
	}
	out.Reset()
	if !checkRecord(&out, p) || !strings.Contains(out.String(), "[OK] record") {
		t.Errorf("bay doctor: %s", out.String())
	}
}

// A process of another data folder does not stop the move, nor does
// this program.
func TestFindOlderBayPrograms_OnlyThisDataFolder(t *testing.T) {
	names, err := findOlderBayPrograms(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if len(names) != 0 {
		t.Errorf("found %v", names)
	}
}
