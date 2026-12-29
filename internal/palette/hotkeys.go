package palette

import "github.com/commonfabric/bay/internal/panes"

// Hotkeys maps bay-command signatures (e.g., "bay shell --window") to the
// key that currently invokes them. Live data, read from the pane layer at
// palette startup (under tmux, from `tmux list-keys -T root`). Using the live bindings —
// rather than the canonical table in internal/cli/setup.go — means the
// palette teaches whatever the user actually has configured, including
// their own rebindings.
type Hotkeys struct {
	byCmd map[string]string
}

// LoadHotkeys reads the keys bound to bay commands from the pane layer.
// When they cannot be read, the palette renders without annotations.
func LoadHotkeys(h panes.Host) *Hotkeys {
	return NewHotkeys(h.Keys())
}

// NewHotkeys is the Hotkeys of a map from bay-command signature to key.
func NewHotkeys(byCmd map[string]string) *Hotkeys {
	if byCmd == nil {
		byCmd = map[string]string{}
	}
	return &Hotkeys{byCmd: byCmd}
}

// Lookup returns the key bound to sig, or "" if nothing matches. Exact
// match only — arg-bearing rebindings (`bay agent codex`) won't match an
// arg-less signature (`bay agent`).
func (h *Hotkeys) Lookup(sig string) string {
	if sig == "" {
		return ""
	}
	return h.byCmd[sig]
}
