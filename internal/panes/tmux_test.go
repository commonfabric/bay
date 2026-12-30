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

// TestTmuxTabNamesArePlainText checks that a tab's name is written so that
// tmux draws it as it is, and is read back as it was given.
func TestTmuxTabNamesArePlainText(t *testing.T) {
	const name = "x#[fg=red]y #S ##z"
	m := tmux.NewMock()
	h := Tmux(m)
	if err := m.NewSession("labs"); err != nil {
		t.Fatal(err)
	}
	if err := m.SetSessionOption("labs", tmux.SessionIDOption, "id-1"); err != nil {
		t.Fatal(err)
	}
	opened, err := h.OpenTab("labs", name, "")
	if err != nil {
		t.Fatal(err)
	}
	behind, err := h.OpenTabInBackground("labs", name, "")
	if err != nil {
		t.Fatal(err)
	}
	renamed, err := h.OpenTab("labs", "old", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := h.RenameTab(renamed, name); err != nil {
		t.Fatal(err)
	}
	owned, err := h.OpenTab("labs", "old", "")
	if err != nil {
		t.Fatal(err)
	}
	if did, err := h.RenameTabOf(Owner{Group: "labs", ID: "id-1"}, owned, name); !did || err != nil {
		t.Fatalf("RenameTabOf = %v, %v", did, err)
	}
	given := 0
	for _, c := range m.Calls {
		for _, a := range c.Args {
			if a == name {
				t.Errorf("%s was given the name as it is", c.Method)
			}
			if a == tmux.FormatText(name) {
				given++
			}
		}
	}
	if given < 4 {
		t.Errorf("%d calls were given the escaped name, want 4 or more", given)
	}
	tabs, err := h.ListTabs("labs")
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]string{}
	for _, tab := range tabs {
		names[tab.ID] = tab.Name
	}
	rows, err := h.PaneRows()
	if err != nil {
		t.Fatal(err)
	}
	rowNames := map[string]string{}
	for _, row := range rows {
		rowNames[row.TabID] = row.TabName
	}
	for _, id := range []string{opened, behind, renamed, owned} {
		if names[id] != name || rowNames[id] != name {
			t.Errorf("tab %s reads as %q and %q, want %q", id, names[id], rowNames[id], name)
		}
	}
}
