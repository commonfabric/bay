package cli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/commonfabric/bay/internal/manifest"
)

func TestRunState_SetReadClear(t *testing.T) {
	eng := itemFixture(t)
	var out bytes.Buffer
	if err := runState(eng, &out, []string{"b1001", "pr"}, "labs", false); err != nil {
		t.Fatal(err)
	}
	if err := runState(eng, &out, []string{"b1001"}, "labs", false); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); got != "🦚 pr\n" {
		t.Fatalf("read = %q", got)
	}
	// A mark sets the state its word names.
	if err := runState(eng, &out, []string{"b1001", "🫖"}, "labs", false); err != nil {
		t.Fatal(err)
	}
	bay, err := eng.BayShow("labs", "b1001")
	if err != nil || bay.State != "done" {
		t.Fatalf("state = %q, %v", bay.State, err)
	}
	if err := runState(eng, &out, []string{"b1001", "napping"}, "labs", false); err == nil {
		t.Error("an unknown state should be refused")
	}
	if err := runState(eng, &out, []string{"napping"}, "", false); err == nil || !strings.Contains(err.Error(), `"napping" is not a state`) {
		t.Errorf("one word that is neither a state nor a bay: %v", err)
	}
	if err := runState(eng, &out, []string{"b1001", "pr"}, "labs", true); err == nil {
		t.Error("--clear with a state should be refused")
	}
	if err := runState(eng, &out, []string{"b1001"}, "labs", true); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := runState(eng, &out, []string{"b1001"}, "labs", false); err != nil {
		t.Fatal(err)
	}
	if out.Len() != 0 {
		t.Errorf("cleared state reads %q", out.String())
	}
}

// In an agent's pane, bay state sets and clears that pane's state, and
// the bay's state is worked out from its panes.
func TestRunState_InAPane(t *testing.T) {
	eng, mockTmux, _ := whoFixtureTmux(t, "agent")
	bay, _ := eng.BayShow("labs", "b1001")
	t.Chdir(bay.Path)
	mockTmux.SetCurrentWindowID(bay.FindSurface("agent").Tmux.WindowID)
	mockTmux.SetCurrentPaneID(bay.FindSurface("agent").Tmux.PaneID)

	if err := eng.BaySetState("labs", "b1001", "done"); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := runState(eng, &out, []string{"building"}, "", false); err != nil {
		t.Fatal(err)
	}
	m, _ := eng.LoadManifest()
	b := m.FindDock("labs").FindBayByID("b1001")
	if b.State != "" || b.FindSurface("agent").State != "building" || b.FindSurface("shell").State != "" {
		t.Fatalf("bay %q, agent %q, shell %q; want the state on the agent's pane alone",
			b.State, b.FindSurface("agent").State, b.FindSurface("shell").State)
	}

	if err := eng.SurfaceSetState("labs", "b1001", b.FindSurface("shell").ID, "", "judging"); err != nil {
		t.Fatal(err)
	}
	if err := runState(eng, &out, nil, "", false); err != nil {
		t.Fatal(err)
	}
	if got, want := out.String(), "🐤 judging\n  shell: 🐤 judging\n  agent: 🧱 building\n"; got != want {
		t.Errorf("read = %q, want %q", got, want)
	}
	if err := runState(eng, &out, []string{"b1001", "pr"}, "labs", false); err == nil || !strings.Contains(err.Error(), "keeps its state in its panes") {
		t.Errorf("setting the bay while its panes have states: %v", err)
	}

	if err := runState(eng, &out, nil, "", true); err != nil {
		t.Fatal(err)
	}
	m, _ = eng.LoadManifest()
	b = m.FindDock("labs").FindBayByID("b1001")
	if b.FindSurface("agent").State != "" || b.FindSurface("shell").State != "judging" {
		t.Errorf("--clear in the agent's pane: agent %q, shell %q", b.FindSurface("agent").State, b.FindSurface("shell").State)
	}
	// --clear on the bay removes every pane's state.
	if err := runState(eng, &out, []string{"b1001"}, "labs", true); err != nil {
		t.Fatal(err)
	}
	m, _ = eng.LoadManifest()
	if word, _ := m.FindDock("labs").FindBayByID("b1001").WorkState(); word != "" {
		t.Errorf("after --clear on the bay: %q", word)
	}
}

// An item address with a pane names that pane's state.
func TestRunState_ItemAddressOfAPane(t *testing.T) {
	eng, path := itemAddressFixture(t)
	var out bytes.Buffer
	if err := runState(eng, &out, []string{"naming:review/agent", "ci"}, "", false); err != nil {
		t.Fatal(err)
	}
	if err := runState(eng, &out, []string{"naming:review/agent"}, "", false); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); got != "👀 ci\n" {
		t.Errorf("read = %q", got)
	}
	m, err := manifest.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if s := m.FindDock("labs2").FindBayByID("b1001").FindSurface("agent"); s.State != "ci" {
		t.Errorf("pane state = %q", s.State)
	}
}

// Clearing a pane's state also removes a state set on the bay itself, so
// that the bay's older state does not come back as the worked-out one.
func TestRunState_ClearInAPaneRemovesTheBaysState(t *testing.T) {
	eng, mockTmux, _ := whoFixtureTmux(t, "agent")
	bay, _ := eng.BayShow("labs", "b1001")
	t.Chdir(bay.Path)
	mockTmux.SetCurrentWindowID(bay.FindSurface("agent").Tmux.WindowID)
	mockTmux.SetCurrentPaneID(bay.FindSurface("agent").Tmux.PaneID)
	if err := eng.BaySetState("labs", "b1001", "judging"); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := runState(eng, &out, nil, "", true); err != nil {
		t.Fatal(err)
	}
	m, _ := eng.LoadManifest()
	if word, _ := m.FindDock("labs").FindBayByID("b1001").WorkState(); word != "" {
		t.Errorf("after --clear in a pane, the bay's state is %q; want none", word)
	}
}

// A pane's state is set only while the surface still holds the pane that
// was resolved.
func TestSurfaceSetState_RefusesAnotherPane(t *testing.T) {
	eng, _, _ := whoFixtureTmux(t, "agent")
	bay, _ := eng.BayShow("labs", "b1001")
	agent := bay.FindSurface("agent")
	err := eng.SurfaceSetState("labs", "b1001", agent.ID, "%999", "building")
	if err == nil || !strings.Contains(err.Error(), "is no longer surface") {
		t.Errorf("a surface that no longer holds the pane: %v", err)
	}
	if err := eng.SurfaceSetState("labs", "b1001", agent.ID, agent.Tmux.PaneID, "building"); err != nil {
		t.Errorf("the surface that holds the pane: %v", err)
	}
	if err := eng.SurfaceSetState("labs", "b1001", 9999, "", "building"); err == nil {
		t.Error("a surface ID that is gone should be refused")
	}
}
