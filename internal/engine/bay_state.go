package engine

import (
	"fmt"
	"time"

	"github.com/commonfabric/bay/internal/manifest"
)

// parseStateArg returns the stored word for a state given as its word or
// its mark, and "" for an empty state.
func parseStateArg(state string) (string, error) {
	if state == "" {
		return "", nil
	}
	word, ok := manifest.ParseState(state)
	if !ok {
		return "", fmt.Errorf("unknown state %q; see `bay state --help` for the states", state)
	}
	return word, nil
}

// BaySetState sets the lifecycle state on a bay, given as its word or its
// mark (see manifest.StateMarks). It refuses while a surface of the bay has
// a state, since the surfaces' states decide the bay's. An empty state
// removes the bay's state and every surface's.
func (e *Engine) BaySetState(dockName, bayID, state string) error {
	word, err := parseStateArg(state)
	if err != nil {
		return err
	}
	return e.withBay(dockName, bayID, func(bay *manifest.Bay) error {
		if word == "" {
			for i := range bay.Surfaces {
				bay.Surfaces[i].State = ""
			}
		} else if _, surface := bay.WorkState(); surface != "" {
			return fmt.Errorf("bay %s:%s keeps its state in its panes (%s has one); set it in the pane", dockName, bayID, surface)
		}
		bay.State = word
		return nil
	})
}

// SurfaceSetState sets the lifecycle state of the agent in a surface. The
// state set on the bay itself is removed, as the surfaces' states now
// decide the bay's. An empty state removes the surface's.
func (e *Engine) SurfaceSetState(dockName, bayID, surface, state string) error {
	word, err := parseStateArg(state)
	if err != nil {
		return err
	}
	return e.withBay(dockName, bayID, func(bay *manifest.Bay) error {
		s := bay.FindSurface(surface)
		if s == nil {
			return fmt.Errorf("surface %q not found in bay %s:%s", surface, dockName, bayID)
		}
		s.State = word
		if word != "" {
			bay.State = ""
		}
		return nil
	})
}

// withBay runs fn on a bay under the manifest's lock, and marks the bay
// active.
func (e *Engine) withBay(dockName, bayID string, fn func(*manifest.Bay) error) error {
	return e.withManifest(func(m *manifest.Manifest) error {
		dock := m.FindDock(dockName)
		if dock == nil {
			return fmt.Errorf("unknown dock %q", dockName)
		}
		bay := dock.FindBayByID(bayID)
		if bay == nil {
			return fmt.Errorf("bay %q not found in dock %q", bayID, dockName)
		}
		if err := fn(bay); err != nil {
			return err
		}
		bay.LastActive = time.Now().Unix()
		return nil
	})
}
