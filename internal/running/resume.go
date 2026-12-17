package running

import (
	"errors"
	"path/filepath"
	"time"
)

// ResumeArgs returns the arguments that make program resume the
// conversation id, or nil for a program the list does not know.
func ResumeArgs(program, id string) []string {
	switch program {
	case Claude:
		return []string{"--resume", id}
	case Codex:
		return []string{"resume", id}
	case Antigravity:
		return []string{"--conversation", id}
	}
	return nil
}

// LoginVar returns the environment variable that names program's login
// folder, and the folder the program uses when the variable is not set.
// Both are empty for a program with no such variable.
func LoginVar(program, home string) (name, standard string) {
	switch program {
	case Claude:
		return "CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude")
	case Codex:
		return "CODEX_HOME", filepath.Join(home, ".codex")
	}
	return "", ""
}

// Find returns the pane of the list that is the pane surface of the bay
// in dock, or nil.
func (l *List) Find(dock, bay, surface string) *Pane {
	if l == nil {
		return nil
	}
	for i := range l.Panes {
		p := &l.Panes[i]
		if p.Dock == dock && p.Bay == bay && p.Surface == surface {
			return p
		}
	}
	return nil
}

// ForRecovery reads the list that recovery resumes conversations from:
// the newest list made before the tmux server started, or, when every
// list is newer than the server, the newest list. A list that cannot be
// read is passed over for the next older one, and the error says which
// were passed over. A server that is not running started at now. It
// returns nil and no error when none is saved.
func ForRecovery(dataDir string, serverStarted time.Time) (*List, error) {
	saved, err := SavedLists(dataDir)
	if err != nil || len(saved) == 0 {
		return nil, err
	}
	from := len(saved) - 1
	for i := len(saved) - 1; i >= 0; i-- {
		if saved[i].Made.Before(serverStarted) {
			from = i
			break
		}
	}
	var errs []error
	for i := from; i >= 0; i-- {
		l, err := Load(saved[i].Path)
		if err == nil {
			return l, errors.Join(errs...)
		}
		errs = append(errs, err)
	}
	return nil, errors.Join(errs...)
}
