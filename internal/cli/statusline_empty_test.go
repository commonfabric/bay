package cli

import (
	"testing"

	"github.com/commonfabric/bay/internal/manifest"
)

// A surface with no window is not found by an empty window ID.
func TestResolveWindowID_Empty(t *testing.T) {
	m := &manifest.Manifest{Docks: []manifest.Dock{{Name: "labs", Bays: []manifest.Bay{{ID: "b1001", Surfaces: []manifest.Surface{{ID: 1, Name: "shell", Tmux: &manifest.TmuxAttrs{}}}}}}}}
	if dock, bay := resolveWindowID(m, ""); bay != nil {
		t.Errorf("found %s %s", dock, bay.ID)
	}
}
