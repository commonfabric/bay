package panes

import (
	"testing"

	"github.com/commonfabric/bay/internal/tmux"
)

// TestTmuxEscapesPlainText checks that the tmux host writes plain text so
// that tmux draws it as it is, in a popup's title and in a message.
func TestTmuxEscapesPlainText(t *testing.T) {
	m := tmux.NewMock()
	h := Tmux(m)
	if err := h.Popup("labs.#[fg=red]x #42", "true"); err != nil {
		t.Fatal(err)
	}
	if err := h.Message("bay #{session_name}", 0); err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{
		"Popup":          {tmux.FormatText("labs.#[fg=red]x #42"), "true"},
		"DisplayMessage": {tmux.MessageText("bay #{session_name}"), "0"},
	}
	for _, c := range m.Calls {
		w, ok := want[c.Method]
		if !ok {
			continue
		}
		delete(want, c.Method)
		if len(c.Args) < len(w) {
			t.Errorf("%s: args %q, want %q", c.Method, c.Args, w)
			continue
		}
		for i := range w {
			if c.Args[i] != w[i] {
				t.Errorf("%s: arg %d is %q, want %q", c.Method, i, c.Args[i], w[i])
			}
		}
	}
	for method := range want {
		t.Errorf("%s was not called", method)
	}
	if tmux.FormatText("#42") == "#42" {
		t.Fatal("FormatText leaves # as it is; the test checks nothing")
	}
}
