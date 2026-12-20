package cli

import (
	"errors"
	"strings"
	"testing"

	"github.com/commonfabric/bay/internal/engine"
	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/running"
)

// A move that leaves the earlier pane open says so, and what becomes of it.
func TestMoveOpenNote(t *testing.T) {
	res := engine.SurfaceMoveResult{ToAgent: "codex", Earlier: "agent-moving"}
	if note := moveOpenNote(&res); note != "" {
		t.Errorf("a finished move says %q", note)
	}
	started, left, later, both := res, res, res, res
	both.StartErr, both.LeftOpen = errors.New("no processes"), "bay cannot tell"
	started.StartErr = errors.New("no processes")
	left.LeftOpen = "it works"
	later.CloseErr = errors.New("not read")
	for want, res := range map[string]engine.SurfaceMoveResult{
		"otherwise both panes stay open":                                     started,
		"Bay does not close the earlier pane":                                left,
		"Bay's monitor closes the earlier pane,":                             later,
		"Bay does not close the earlier pane, agent-moving: bay cannot tell": both,
	} {
		if note := moveOpenNote(&res); !strings.Contains(note, want) || !strings.Contains(note, "agent-moving") {
			t.Errorf("note = %q, want %q", note, want)
		}
	}
}

func TestFormatBayShow_MovedPane(t *testing.T) {
	bay := &engine.BayInfo{ID: "b1", Type: "worktree", Path: "~/x", SyncStatus: "ok"}
	for left, want := range map[string]string{"": "monitor closes it", "it works": "it works. Close the pane you do not want"} {
		bay.Surfaces = []engine.SurfaceInfo{{Name: "agent-moving", Type: "agent", Status: "ok", Moved: true, LeftOpen: left}}
		if out := stripANSI(FormatBayShow("api", bay, false)); !strings.Contains(out, "agent-moving is still open, although its work was moved") || !strings.Contains(out, want) {
			t.Errorf("left open %q: bay show has\n%s", left, out)
		}
	}
}

// A pane whose work was moved is not counted, and the pane that has the work
// does not wait for an answer about a carried-on conversation.
func TestAgentPanes_Moved(t *testing.T) {
	old := manifest.Surface{ID: 1, Name: "agent-moving", Type: manifest.SurfaceTypeAgent, CarriedOn: &manifest.CarriedOn{Conversation: "c", Surface: 2, Moved: true}}
	next := manifest.Surface{ID: 2, Name: "agent", Type: manifest.SurfaceTypeAgent, CarriedAt: 1}
	bay := &manifest.Bay{ID: "b1", Surfaces: []manifest.Surface{old, next}}
	panes := agentPanes("labs", bay, &running.List{})
	if len(panes) != 1 || panes[0].name != "agent" || panes[0].asks {
		t.Errorf("panes = %+v, want agent, which asks nothing", panes)
	}
}
