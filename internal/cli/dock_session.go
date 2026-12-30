package cli

import (
	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/panes"
	tmuxpkg "github.com/commonfabric/bay/internal/tmux"
)

// newHost returns the pane layer of this computer.
func newHost() panes.Host {
	return panes.Tmux(tmuxpkg.NewReal())
}

// dockPanes answers CurrentGroup with the dock that owns the current tab.
// A bay's tab can be shown in a group that is not its dock, as the docket
// view does by linking the window into its own tmux session. Commands run
// from such a group act on the tab's dock.
type dockPanes struct {
	panes.Host
	manifestFile string
}

func (d dockPanes) CurrentGroup() (string, error) {
	session, err := d.Host.CurrentGroup()
	if err != nil {
		return session, err
	}
	windowID, err := d.Host.CurrentTab()
	if err != nil || windowID == "" {
		return session, nil
	}
	m, err := manifest.Load(d.manifestFile)
	if err != nil {
		return session, nil
	}
	return dockOfWindow(m, session, windowID), nil
}

// dockOfWindow returns session when it names a dock. Otherwise it returns
// the dock that has a surface in the window, and session when no dock
// does.
func dockOfWindow(m *manifest.Manifest, session, windowID string) string {
	if m.FindDock(session) != nil {
		return session
	}
	for i := range m.Docks {
		for j := range m.Docks[i].Bays {
			for _, s := range m.Docks[i].Bays[j].Surfaces {
				if s.Tmux != nil && s.Tmux.WindowID == windowID {
					return m.Docks[i].Name
				}
			}
		}
	}
	return session
}
