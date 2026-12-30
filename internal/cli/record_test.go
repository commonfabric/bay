package cli

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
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
	if !checkRecord(&out, p) || !strings.Contains(out.String(), "[OK] record") || !strings.Contains(out.String(), "every running bay program is this build") {
		t.Errorf("bay doctor: %s", out.String())
	}
	older = []string{"pid 14"}
	out.Reset()
	if !checkRecord(&out, p) || !strings.Contains(out.String(), "pid 14") {
		t.Errorf("bay doctor with another build running: %s", out.String())
	}
}

// A process of another data folder does not stop the move, nor does
// this program.
func TestFindOlderBayPrograms_OnlyThisDataFolder(t *testing.T) {
	pid := startBayByName(t, filepath.Dir(copyTestBinary(t, t.TempDir())), t.TempDir())
	names, err := findOlderBayPrograms(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if found := append(ofProcess(names, pid), ofProcess(names, os.Getpid())...); len(found) != 0 {
		t.Errorf("found %q", found)
	}
}

// ofProcess returns the names that are of the process pid. The names can
// have a bay that runs outside the test, when what it runs or uses cannot
// be read.
func ofProcess(names []string, pid int) []string {
	var of []string
	for _, name := range names {
		if strings.HasPrefix(name, fmt.Sprintf("pid %d, ", pid)) {
			of = append(of, name)
		}
	}
	return of
}

// waitingBayEnv makes the test binary stand in for a bay program that
// runs until its input ends.
const waitingBayEnv = "BAY_TEST_WAITING_BAY"

func runWaitingBay() {
	if os.Getenv(waitingBayEnv) == "" {
		return
	}
	fmt.Println("ready")
	_, _ = io.Copy(io.Discard, os.Stdin)
	os.Exit(0)
}

// copyTestBinary copies the test binary to dir/bay, last changed an hour
// ago.
func copyTestBinary(t *testing.T, dir string) string {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "bay")
	if err := os.WriteFile(path, data, 0o755); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	return path
}

// startBayByName has a shell start the bay in dir by its bare name,
// through PATH, with the data home xdg, and returns its process ID.
func startBayByName(t *testing.T, dir, xdg string) int {
	t.Helper()
	cmd := exec.Command("/bin/sh", "-c", "exec bay")
	cmd.Env = append(os.Environ(), "PATH="+dir, "XDG_DATA_HOME="+xdg, waitingBayEnv+"=1")
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { in.Close(); _ = cmd.Wait() })
	if line, err := bufio.NewReader(out).ReadString('\n'); line != "ready\n" {
		t.Fatalf("bay did not start: %q, %v", line, err)
	}
	return cmd.Process.Pid
}

// A bay started by its bare name is judged by the program file it runs.
func TestBayProgramsOlderThan_StartedByName(t *testing.T) {
	installed := copyTestBinary(t, t.TempDir())
	other := copyTestBinary(t, t.TempDir())
	tests := []struct {
		name   string
		start  string
		change func(t *testing.T)
		want   string
	}{
		{name: "this program file", start: installed},
		{name: "another program file", start: other, want: "another program file"},
		{name: "a file changed since the start", start: installed, want: "an older build",
			change: func(t *testing.T) {
				later := time.Now().Add(time.Minute)
				if err := os.Chtimes(installed, later, later); err != nil {
					t.Fatal(err)
				}
			}},
		{name: "a removed file", start: other, want: "pid ",
			change: func(t *testing.T) {
				if err := os.Remove(other); err != nil {
					t.Fatal(err)
				}
			}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			xdg := t.TempDir()
			pid := startBayByName(t, filepath.Dir(tt.start), xdg)
			if tt.change != nil {
				tt.change(t)
			}
			names, err := bayProgramsOlderThan(installed, filepath.Join(xdg, "bay"))
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("found %q", names)
			names = ofProcess(names, pid)
			if tt.want == "" {
				if len(names) != 0 {
					t.Errorf("found %q, want none", names)
				}
				return
			}
			if len(names) != 1 || !strings.Contains(names[0], tt.want) {
				t.Errorf("found %q, want one with %q", names, tt.want)
			}
		})
	}
}

// The bays' files move into docket's items only when bay's data and
// docket's are both the user's own, or both are not.
func TestMoveTabs_Command(t *testing.T) {
	dir := t.TempDir()
	dataDir, docketDir := filepath.Join(dir, "bay"), filepath.Join(dir, "docket")
	p := config.Paths{DataDir: dataDir, ManifestFile: filepath.Join(dataDir, "manifest.json"), ArchiveFile: filepath.Join(dataDir, "archive.json")}
	for path, text := range map[string]string{
		p.ManifestFile:                                         `{"version":7,"docks":[{"name":"labs","bays":[{"id":"b1","name":"","type":"worktree","item":"auth","surfaces":[]}]}]}`,
		filepath.Join(docketDir, "layout.json"):                `{"items": "id"}`,
		filepath.Join(docketDir, "items", "aaa1", "item.json"): `{"id": "aaa1", "name": "auth"}`,
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	recordMoves = true
	defer func() { recordMoves = false; olderBayPrograms = findOlderBayPrograms }()
	var older []string
	olderBayPrograms = func(string) ([]string, error) { return older, nil }
	t0 := time.Now()
	t.Setenv("DOCKET_STATE", "")
	moveRecord(p, t0)
	moveRecord(p, t0)
	if manifest.TabsMoved(p.ManifestFile) {
		t.Fatal("bay data that is not the user's own was joined to the user's docket")
	}

	t.Setenv("DOCKET_STATE", docketDir)
	older = []string{"pid 12"}
	moveRecord(p, t0)
	if manifest.TabsMoved(p.ManifestFile) || !strings.Contains(tabsMoveProblem(p), "pid 12") {
		t.Fatalf("with an older program: the note is %q", tabsMoveProblem(p))
	}
	older = nil
	moveRecord(p, time.Now())
	if manifest.TabsMoved(p.ManifestFile) {
		t.Error("tried again at once")
	}

	// Bay does not wait for a docket command that holds docket's lock.
	lock, err := os.Create(filepath.Join(docketDir, ".lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	moveRecord(p, start.Add(2*recordRetryOlder))
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("waited %s for docket's lock", took)
	}
	// The note keeps the time of the first try, with the reason of the last.
	if want := t0.Format(time.RFC3339) + ": " + manifest.ErrDocketBusy.Error(); manifest.TabsMoved(p.ManifestFile) || tabsMoveProblem(p) != want {
		t.Fatalf("with docket busy: the note is %q, want %q", tabsMoveProblem(p), want)
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	moveRecord(p, time.Now().Add(2*recordRetryOlder))
	if !manifest.TabsMoved(p.ManifestFile) || tabsMoveProblem(p) != "" {
		t.Errorf("not moved: %q", tabsMoveProblem(p))
	}
	if _, err := os.Stat(filepath.Join(docketDir, "items", "aaa1", "tabs", "labs-b1.json")); err != nil {
		t.Error(err)
	}
}
