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
	"github.com/commonfabric/bay/internal/panes"
)

// OtherOwnerError is returned by CheckServer, and by Start and Run, when
// the tmux server has the bays of another data folder.
type OtherOwnerError struct {
	Own   string // the data folder asked about
	Other string // the data folder whose bays the server has
}

func (err *OtherOwnerError) Error() string {
	return fmt.Sprintf("this tmux server has the bays of %s, and this bay uses %s; "+
		"to use this bay on a tmux server of its own, unset TMUX, set TMUX_TMPDIR to a private directory, "+
		"and start the server with the same HOME and XDG_DATA_HOME", err.Other, err.Own)
}

// CheckOwner is CheckServer for the monitor's data folder.
func (m *Monitor) CheckOwner() error {
	if m.pidPath == "" {
		return nil
	}
	return CheckServer(m.host, m.dataFolder())
}

// CheckServer returns an OtherOwnerError when the tmux server has bays of
// another data folder than own. Two folders are looked at: the
// one bay uses in the environment the server was started with, and, when
// HOME is not the account's home directory, the account's own. A folder has
// bays on the server when the session of a dock recorded in it runs.
//
// A dock recorded without a session ID is matched by its name, but only in
// the server's folder and when HOME is not the account's. A session ID is
// random, so a session that has a recorded one is that record's on any
// server. A name can be the same by chance: an account that sets
// XDG_DATA_HOME can have an old record in its home directory.
//
// The account's own data folder is never refused: a server
// that a test started can be the one the account's bays run on. Another
// error means that tmux or a folder's record did not answer.
func CheckServer(host panes.Host, own string) error {
	home := accountHome()
	account := ""
	if home != "" {
		account = config.DataDirIn(home, "")
		if sameFolder(own, account) {
			return nil
		}
	}
	if running, err := host.Running(); err != nil || !running {
		return err
	}
	server, err := serverFolder(host)
	if err != nil {
		return err
	}
	otherHome := AccountFolderElsewhere() != ""
	var unanswered error
	check := func(other string, byName bool) error {
		if other == "" || sameFolder(own, other) {
			return nil
		}
		has, err := serverHasBaysOf(host, other, byName)
		if has {
			return &OtherOwnerError{Own: own, Other: other}
		}
		unanswered = errors.Join(unanswered, err)
		return nil
	}
	if err := check(server, otherHome || home == ""); err != nil {
		return err
	}
	if otherHome {
		if err := check(account, false); err != nil {
			return err
		}
	}
	return unanswered
}

// serverFolder is the data folder that bay uses in the environment the tmux
// server was started with, or "" when that has neither variable.
func serverFolder(host panes.Host) (string, error) {
	home, err := host.StartedWith("HOME")
	if err != nil {
		return "", err
	}
	xdg, err := host.StartedWith("XDG_DATA_HOME")
	if err != nil || (home == "" && xdg == "") {
		return "", err
	}
	return config.DataDirIn(home, xdg), nil
}

// serverHasBaysOf reports whether the session of a dock recorded in the
// data folder dir runs. A dock recorded without a session ID counts only
// when byName is set. A folder without a record has none.
func serverHasBaysOf(host panes.Host, dir string, byName bool) (bool, error) {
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
		if mf.Docks[i].SessionID == "" && !byName {
			continue
		}
		runs, err := engine.DockSessionRuns(host, &mf.Docks[i])
		if runs {
			return true, nil
		}
		unanswered = errors.Join(unanswered, err)
	}
	return false, unanswered
}

// AccountFolderElsewhere is the account's own data folder, in the home
// directory that the user database has, when HOME is another directory. It
// is "" when HOME is the account's or is empty, or the account's is not
// known.
func AccountFolderElsewhere() string {
	home, now := accountHome(), os.Getenv("HOME")
	if home == "" || now == "" || sameFolder(now, home) {
		return ""
	}
	return config.DataDirIn(home, "")
}

// accountHome is the home directory that the user database has for the
// account, whatever $HOME is. It is "" when that is not known. A var so
// that tests can set it.
var accountHome = func() string {
	u, err := user.LookupId(strconv.Itoa(os.Getuid()))
	if err != nil {
		return ""
	}
	return u.HomeDir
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
