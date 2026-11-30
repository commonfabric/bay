package engine

import (
	"testing"

	"github.com/commonfabric/bay/internal/manifest"
)

// A conversation ends with its pane, and stays with a pane that is kept.
func TestRecoveryMerge_SessionFollowsThePane(t *testing.T) {
	dock := func(one, two string) *manifest.Dock {
		surface := func(id int, name, pane string) manifest.Surface {
			return manifest.Surface{ID: id, Name: name, Session: &manifest.AgentSession{ID: name}, Tmux: &manifest.TmuxAttrs{PaneID: pane}}
		}
		return &manifest.Dock{Bays: []manifest.Bay{{ID: "b1001", Path: "/x", Surfaces: []manifest.Surface{surface(1, "one", one), surface(2, "two", two)}}}}
	}
	dst := dock("%1", "%2")
	mergeRecoveredDockRuntimeState(dst, dock("%1", "%9"))
	if s := dst.Bays[0].Surfaces; s[0].Session == nil || s[1].Session != nil {
		t.Errorf("sessions = %+v, %+v, want the first only", s[0].Session, s[1].Session)
	}
}
