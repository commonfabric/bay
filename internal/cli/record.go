package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/commonfabric/bay/internal/config"
	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/occupant"
)

// recordMoves says whether bay commands move the record out of
// manifest.json. Tests turn it off, and turn it on in the tests of the
// move.
var recordMoves = true

// olderBayPrograms names the bay programs that read manifest.json of the
// data folder dataDir. Tests replace it.
var olderBayPrograms = findOlderBayPrograms

// recordMoveNote is the file, in bay's data folder, that holds why the
// last try to move the record did not, and when.
const recordMoveNote = "record-move.txt"

// How long after a try that did not move the record bay tries again:
// sooner when older bay programs ran, which end on their own.
const (
	recordRetryOlder = time.Minute
	recordRetryError = time.Hour
)

// moveRecord moves bay's record out of manifest.json into the record
// folder, once no older bay program runs. A try that does not move it is
// noted in the data folder, for bay doctor, and is not tried again for a
// while.
func moveRecord(p config.Paths, now time.Time) {
	if !recordMoves {
		return
	}
	note := filepath.Join(p.DataDir, recordMoveNote)
	if manifest.HasRecord(p.ManifestFile) {
		if _, err := manifest.Migrate(p.ManifestFile, nil); err != nil {
			fmt.Fprintf(os.Stderr, "bay: %v\n", err)
		}
		return
	}
	if info, err := os.Stat(note); err == nil {
		wait := recordRetryError
		if data, _ := os.ReadFile(note); strings.Contains(string(data), manifest.ErrOlderPrograms.Error()) {
			wait = recordRetryOlder
		}
		if now.Sub(info.ModTime()) < wait {
			return
		}
	}
	moved, err := manifest.Migrate(p.ManifestFile, func() ([]string, error) {
		return olderBayPrograms(p.DataDir)
	})
	if err != nil {
		_ = os.WriteFile(note, []byte(now.Format(time.RFC3339)+": "+err.Error()+"\n"), 0o644)
		if !errors.Is(err, manifest.ErrOlderPrograms) {
			fmt.Fprintf(os.Stderr, "bay: the record stays in manifest.json: %v\n", err)
		}
		return
	}
	if moved {
		os.Remove(note)
		fmt.Fprintf(os.Stderr, "bay: moved the record from manifest.json to %s\n", filepath.Join(p.DataDir, manifest.RecordDir))
	}
}

// recordMoveProblem is why the record has not moved out of manifest.json
// yet, from the note of the last try; "" when it has moved or none was
// noted.
func recordMoveProblem(p config.Paths) string {
	if manifest.HasRecord(p.ManifestFile) {
		return ""
	}
	data, err := os.ReadFile(filepath.Join(p.DataDir, recordMoveNote))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

// findOlderBayPrograms names the bay processes, other than this one, that
// use the data folder dataDir and run a program other than this one, or
// this program's file as it was before it last changed.
func findOlderBayPrograms(dataDir string) ([]string, error) {
	sys := occupant.RealSystem{}
	procs, err := sys.Processes()
	if err != nil {
		return nil, err
	}
	self, _ := os.Executable()
	self = realPath(self)
	want := realPath(dataDir)
	var names []string
	for _, p := range procs {
		if p.PID == os.Getpid() || filepath.Base(p.Comm) != "bay" {
			continue
		}
		exe := realPath(p.Comm)
		info, statErr := os.Stat(exe)
		current := exe == self && statErr == nil && !info.ModTime().After(p.Start)
		if current {
			continue
		}
		if dir, err := processDataDir(sys, p.PID); err == nil && realPath(dir) != want {
			continue
		}
		why := "an older build"
		if exe != self {
			why = "another program file"
		}
		names = append(names, fmt.Sprintf("pid %d, %s (%s), started %s", p.PID, p.Comm, why, p.Start.Local().Format("Jan 2 15:04")))
	}
	return names, nil
}

// processDataDir is bay's data folder for the process pid, from its
// environment.
func processDataDir(sys occupant.RealSystem, pid int) (string, error) {
	xdg, err := sys.Getenv(pid, "XDG_DATA_HOME")
	if err != nil {
		return "", err
	}
	if xdg != "" {
		return filepath.Join(xdg, "bay"), nil
	}
	home, err := sys.Getenv(pid, "HOME")
	if err != nil || home == "" {
		return "", fmt.Errorf("the home folder of pid %d is unknown", pid)
	}
	return filepath.Join(home, ".local", "share", "bay"), nil
}

func realPath(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return filepath.Clean(p)
}
