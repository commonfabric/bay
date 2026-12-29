package cli

import (
	"github.com/commonfabric/bay/internal/engine"
	"github.com/commonfabric/bay/internal/panes"
	"github.com/commonfabric/bay/internal/tmux"
)

// tmuxOf returns the tmux that the engine's pane layer runs over.
func tmuxOf(e *engine.Engine) tmux.Interface {
	t, _ := panes.TmuxOf(e.Panes)
	return t
}

// mockOf returns the tmux mock that the engine's pane layer runs over.
func mockOf(e *engine.Engine) *tmux.Mock {
	return tmuxOf(e).(*tmux.Mock)
}
