package engine

import (
	"fmt"
	"time"

	"github.com/commonfabric/bay/internal/manifest"
)

// sessionLockWait limits how long an agent's hook waits for the manifest.
// The agent waits for the hook. Hooks that arrive together take the lock in
// turn, and one in a pane that recovery has not saved holds it for a tmux
// call.
const sessionLockWait = 3 * time.Second

// paneRecoveryWait limits the tmux call that a hook makes while it holds the
// manifest's lock.
const paneRecoveryWait = 250 * time.Millisecond

// startSlack is the seconds by which two readings of one process's start
// time can differ. Some versions of ps work it out from the time the machine
// has been up.
const startSlack = 1

// markEnded marks the conversations whose process is not running. A failure
// to read the processes marks none.
func (e *Engine) markEnded(bays ...*BayInfo) {
	found := false
	each := func(fn func(*SurfaceInfo)) {
		for _, b := range bays {
			for i := range b.Surfaces {
				if b.Surfaces[i].Session != nil {
					fn(&b.Surfaces[i])
				}
			}
		}
	}
	each(func(*SurfaceInfo) { found = true })
	if !found {
		return
	}
	procs, err := e.processes()
	if err != nil {
		return
	}
	started := map[int]int64{}
	for _, p := range procs {
		started[p.PID] = p.Start.Unix()
	}
	each(func(s *SurfaceInfo) {
		if at, ok := started[s.Session.PID]; !ok || at < s.Session.Start-startSlack || at > s.Session.Start+startSlack {
			s.Session = endedSession(s.Session)
		}
	})
}

// endedSession is a copy of the record, marked as ended.
func endedSession(s *manifest.AgentSession) *manifest.AgentSession {
	ended := *s
	ended.Ended = true
	return &ended
}

// RecordSession stores the conversation that an agent reports in a pane,
// replacing the one before it.
func (e *Engine) RecordSession(dockName, bayID, surface string, session manifest.AgentSession) error {
	return e.updateSession(dockName, bayID, surface, func(s *manifest.Surface) bool {
		s.Session = &session
		return true
	})
}

// EndSession removes a pane's conversation. It leaves one with another ID,
// which a later start reported.
func (e *Engine) EndSession(dockName, bayID, surface, id string) error {
	return e.updateSession(dockName, bayID, surface, func(s *manifest.Surface) bool {
		if s.Session == nil || s.Session.ID != id {
			return false
		}
		s.Session = nil
		return true
	})
}

func (e *Engine) updateSession(dockName, bayID, surface string, fn func(*manifest.Surface) bool) error {
	return manifest.LockedUpdateMaybeWithin(e.manifestPath, sessionLockWait, func(m *manifest.Manifest) (bool, error) {
		dock := m.FindDock(dockName)
		if dock == nil {
			return false, fmt.Errorf("unknown dock %q", dockName)
		}
		bay := dock.FindBayByID(bayID)
		if bay == nil {
			return false, fmt.Errorf("bay %q not found in dock %q", bayID, dockName)
		}
		s := bay.FindSurface(surface)
		if s == nil {
			return false, fmt.Errorf("surface %q not found in bay %s:%s", surface, dockName, bayID)
		}
		return fn(s), nil
	})
}
