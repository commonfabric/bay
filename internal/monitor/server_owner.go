package monitor

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"strconv"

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
// another data folder than the monitor's. Two folders are looked at: the
// one bay uses in the environment the server was started with, and, when
// the server is the account's default one, the account's own. A folder has
// bays on the server when the session of a dock recorded in it runs.
//
// The monitor of the account's own data folder is never refused: a server
// that a test started can be the one the account's bays run on. Another
// error means that tmux or a folder's record did not answer.
func (m *Monitor) CheckOwner() error {
	if m.pidPath == "" {
		return nil
	}
	own, account := m.dataFolder(), accountDataFolder()
	if account != "" && sameFolder(own, account) {
		return nil
	}
	if running, err := m.host.Running(); err != nil || !running {
		return err
	}
	others, err := m.serverFolders(account)
	if err != nil {
		return err
	}
	var unanswered error
	for _, other := range others {
		if sameFolder(own, other) {
			continue
		}
		has, err := m.serverHasBaysOf(other)
		if has {
			return &OtherOwnerError{Own: own, Other: other}
		}
		unanswered = errors.Join(unanswered, err)
	}
	return unanswered
}

// serverFolders lists the data folders whose bays the tmux server may have.
// account is the account's own data folder, or "".
func (m *Monitor) serverFolders(account string) ([]string, error) {
	var folders []string
	socket, err := m.host.Address()
	if err != nil {
		return nil, err
	}
	if account != "" && sameFolder(socket, defaultSocket()) {
		folders = append(folders, account)
	}
	home, err := m.host.StartedWith("HOME")
	if err != nil {
		return nil, err
	}
	xdg, err := m.host.StartedWith("XDG_DATA_HOME")
	if err != nil {
		return nil, err
	}
	if home != "" || xdg != "" {
		folders = append(folders, config.DataDirIn(home, xdg))
	}
	return folders, nil
}

// serverHasBaysOf reports whether the session of a dock recorded in the
// data folder dir runs. A folder without a record has none.
func (m *Monitor) serverHasBaysOf(dir string) (bool, error) {
	path := filepath.Join(dir, filepath.Base(config.DefaultPaths().ManifestFile))
	if !manifest.HasRecord(path) {
		if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
	}
	mf, err := manifest.Load(path)
	if err != nil {
		return false, fmt.Errorf("reading the bays of %s: %w", dir, err)
	}
	var unanswered error
	for i := range mf.Docks {
		runs, err := engine.DockSessionRuns(m.host, &mf.Docks[i])
		if runs {
			return true, nil
		}
		unanswered = errors.Join(unanswered, err)
	}
	return false, unanswered
}

// accountDataFolder is the data folder in the home directory that the user
// database has for the account, whatever $HOME is. It is "" when that is
// not known. A var so that tests can set it.
var accountDataFolder = func() string {
	u, err := user.LookupId(strconv.Itoa(os.Getuid()))
	if err != nil || u.HomeDir == "" {
		return ""
	}
	return config.DataDirIn(u.HomeDir, "")
}

// defaultSocket is the socket of the tmux server that tmux uses with
// neither TMUX nor TMUX_TMPDIR set. A var so that tests can set it.
var defaultSocket = func() string {
	return fmt.Sprintf("/tmp/tmux-%d/default", os.Getuid())
}

// sameFolder reports whether a and b name the same folder or file.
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
