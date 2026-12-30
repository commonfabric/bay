package monitor

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/commonfabric/bay/internal/config"
	"github.com/commonfabric/bay/internal/engine"
	"github.com/commonfabric/bay/internal/manifest"
)

// OtherOwnerError is returned by Start and Run when the tmux server has the
// bays of another data folder than the monitor's.
type OtherOwnerError struct {
	Own   string // the monitor's data folder
	Other string // the data folder whose bays the server has
}

func (err *OtherOwnerError) Error() string {
	return fmt.Sprintf("this tmux server has the bays of %s, and this bay uses %s; "+
		"to use this bay on a tmux server of its own, unset TMUX, set TMUX_TMPDIR to a private directory, "+
		"and start the server with the same HOME and XDG_DATA_HOME", err.Other, err.Own)
}

// CheckOwner returns an OtherOwnerError when the tmux server has bays of
// another data folder than the monitor's. That folder is the one bay uses
// in the environment the server was started with, and it has bays there
// when the session of a dock recorded in it runs. Another error means that
// tmux or that folder's record did not answer.
func (m *Monitor) CheckOwner() error {
	if m.pidPath == "" {
		return nil
	}
	if running, err := m.host.Running(); err != nil || !running {
		return err
	}
	env := map[string]string{}
	for _, name := range []string{"HOME", "XDG_DATA_HOME"} {
		value, err := m.host.StartedWith(name)
		if err != nil {
			return err
		}
		env[name] = value
	}
	if env["HOME"] == "" && env["XDG_DATA_HOME"] == "" {
		return nil
	}
	own, other := m.dataFolder(), config.DataDirIn(env["HOME"], env["XDG_DATA_HOME"])
	if sameFolder(own, other) {
		return nil
	}
	path := filepath.Join(other, filepath.Base(config.DefaultPaths().ManifestFile))
	if !manifest.HasRecord(path) {
		if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
			return nil
		}
	}
	mf, err := manifest.Load(path)
	if err != nil {
		return fmt.Errorf("reading the bays of %s: %w", other, err)
	}
	var unanswered error
	for i := range mf.Docks {
		runs, err := engine.DockSessionRuns(m.host, &mf.Docks[i])
		if runs {
			return &OtherOwnerError{Own: own, Other: other}
		}
		unanswered = errors.Join(unanswered, err)
	}
	return unanswered
}

// sameFolder reports whether a and b name the same folder.
func sameFolder(a, b string) bool {
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	infoA, errA := os.Stat(a)
	infoB, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(infoA, infoB)
}

// ofOtherOwner reports whether err is an OtherOwnerError.
func ofOtherOwner(err error) bool {
	var other *OtherOwnerError
	return errors.As(err, &other)
}
