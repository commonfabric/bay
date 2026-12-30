package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/commonfabric/bay/internal/config"
	"github.com/commonfabric/bay/internal/docket"
	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/occupant"
)

// recordMoves says whether bay commands move the record out of
// manifest.json. Tests turn it off, and turn it on in the tests of the
// move.
var recordMoves = true

// olderBayPrograms names the running bay programs of another build that use
// the data folder dataDir. Tests replace it.
var olderBayPrograms = findOlderBayPrograms

// recordMoveNote is the file, in bay's data folder, that holds why the
// last try to move the record did not, and since when the move waits.
const recordMoveNote = "record-move.txt"

// How long after a try that did not move the record bay tries again:
// sooner when what it waits for ends on its own.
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
		moveTabs(p, docketDirFor(), now)
		return
	}
	if triedLately(note, now) {
		return
	}
	moved, err := manifest.Migrate(p.ManifestFile, func() ([]string, error) {
		return olderBayPrograms(p.DataDir)
	})
	if err != nil {
		noteTry(note, now, err)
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

// tabsMoveNote is the file, in bay's data folder, that holds why the last
// try to move bays' files into docket's items did not, and since when the
// move waits.
const tabsMoveNote = "tabs-move.txt"

// docketDirFor is the docket folder whose items this bay's record names:
// docket's own for the user's own bay data, and the one DOCKET_STATE names
// for other bay data. It is "" when only one of the two is the user's own.
func docketDirFor() string {
	if usesOwnState() != (os.Getenv("DOCKET_STATE") == "") {
		return ""
	}
	dir, err := docket.StateDir()
	if err != nil {
		return ""
	}
	return dir
}

// moveTabs moves the files of bays that have an item into the folders of
// docketDir's items, once no older bay program runs. A try that does not
// move them is noted and repeated as moveRecord does.
func moveTabs(p config.Paths, docketDir string, now time.Time) {
	if docketDir == "" || manifest.TabsMoved(p.ManifestFile) || !manifest.CanMoveTabs(docketDir) {
		return
	}
	note := filepath.Join(p.DataDir, tabsMoveNote)
	if triedLately(note, now) {
		return
	}
	moved, err := manifest.MoveTabs(p.ManifestFile, docketDir, func() ([]string, error) {
		return olderBayPrograms(p.DataDir)
	})
	if err != nil {
		noteTry(note, now, err)
		if !endsOnItsOwn(err.Error()) {
			fmt.Fprintf(os.Stderr, "bay: the bays' files stay in %s: %v\n", filepath.Join(p.DataDir, manifest.RecordDir), err)
		}
		return
	}
	os.Remove(note)
	if moved {
		fmt.Fprintf(os.Stderr, "bay: moved the bays' files into the folders of their items in %s\n", docketDir)
	}
}

// noteTry writes to the file note why a try at now did not make its move.
// The note begins with the time of the first such try, which later tries
// keep. The file's own time is that of the last.
func noteTry(note string, now time.Time, why error) {
	since := now.Format(time.RFC3339)
	if data, err := os.ReadFile(note); err == nil {
		first, _, _ := strings.Cut(string(data), ": ")
		if _, err := time.Parse(time.RFC3339, first); err == nil {
			since = first
		}
	}
	_ = os.WriteFile(note, []byte(since+": "+why.Error()+"\n"), 0o644)
}

// triedLately reports whether the move that note is about was tried too
// short a time ago to try it again.
func triedLately(note string, now time.Time) bool {
	info, err := os.Stat(note)
	if err != nil {
		return false
	}
	wait := recordRetryError
	if data, _ := os.ReadFile(note); endsOnItsOwn(string(data)) {
		wait = recordRetryOlder
	}
	return now.Sub(info.ModTime()) < wait
}

// endsOnItsOwn reports whether why, the text of a move's error, names
// something that ends without a repair: older bay programs, or a docket
// command.
func endsOnItsOwn(why string) bool {
	return strings.Contains(why, manifest.ErrOlderPrograms.Error()) || strings.Contains(why, manifest.ErrDocketBusy.Error())
}

// tabsMoveProblem is since when, and why, the bays' files have not moved
// into docket's items, from the note of the last try; "" when none was
// noted.
func tabsMoveProblem(p config.Paths) string {
	if manifest.TabsMoved(p.ManifestFile) {
		return ""
	}
	data, err := os.ReadFile(filepath.Join(p.DataDir, tabsMoveNote))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

// recordMoveProblem is since when, and why, the record has not moved out of
// manifest.json, from the note of the last try; "" when it has moved or none was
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
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	return bayProgramsOlderThan(self, dataDir)
}

// bayProgramsOlderThan is findOlderBayPrograms for the program file self.
// A process whose program file cannot be found counts as older.
func bayProgramsOlderThan(self, dataDir string) ([]string, error) {
	sys := occupant.RealSystem{}
	procs, err := sys.Processes()
	if err != nil {
		return nil, err
	}
	selfInfo, err := os.Stat(self)
	if err != nil {
		return nil, err
	}
	want := realPath(dataDir)
	var names []string
	for _, p := range procs {
		if p.PID == os.Getpid() || filepath.Base(p.Comm) != "bay" {
			continue
		}
		if dir, err := processDataDir(sys, p.PID); err == nil && realPath(dir) != want {
			continue
		}
		file, why := p.Comm, ""
		exe, err := sys.Executable(p.PID)
		if errors.Is(err, os.ErrProcessDone) {
			continue
		}
		if err != nil {
			why = "its program file is unknown"
		} else {
			file = exe
			info, err := os.Stat(exe)
			switch {
			case err != nil || !os.SameFile(info, selfInfo):
				why = "another program file"
			case info.ModTime().After(p.Start):
				why = "an older build"
			default:
				continue
			}
		}
		names = append(names, fmt.Sprintf("pid %d, %s (%s), started %s", p.PID, file, why, p.Start.Local().Format("Jan 2 15:04")))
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
