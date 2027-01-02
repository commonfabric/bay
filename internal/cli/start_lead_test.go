package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/commonfabric/bay/internal/docket"
	"github.com/commonfabric/bay/internal/manifest"
)

func TestRunningLead(t *testing.T) {
	surface := func(id int, name, pane string) manifest.Surface {
		return manifest.Surface{ID: id, Name: name, Type: manifest.SurfaceTypeAgent, Tmux: &manifest.TmuxAttrs{PaneID: pane}}
	}
	lead, helper, shell := surface(3, "agent", "%3"), surface(1, "agent-2", "%1"), surface(2, "shell", "%2")
	of := func(s *manifest.Surface, runs bool) bayPane {
		return bayPane{id: s.Tmux.PaneID, surface: s, agent: runs}
	}
	stopped := func(id int) *manifest.StoppedLead { return &manifest.StoppedLead{Surface: id, Agent: "claude"} }
	for name, c := range map[string]struct {
		stop  *manifest.StoppedLead
		panes []bayPane
		want  string
	}{
		"no pane":                           {},
		"only a shell":                      {panes: []bayPane{of(&shell, false)}},
		"the pane named agent":              {panes: []bayPane{of(&helper, true), of(&lead, true)}, want: "%3"},
		"the first made":                    {panes: []bayPane{of(&shell, true), of(&helper, true)}, want: "%1"},
		"a pane bay has no record of":       {panes: []bayPane{{id: "%9", agent: true}}, want: "%9"},
		"recorded before not recorded":      {panes: []bayPane{{id: "%9", agent: true}, of(&shell, true)}, want: "%2"},
		"an ended agent":                    {panes: []bayPane{of(&lead, false), of(&helper, true)}, want: "%1"},
		"stopped, beside a helper":          {stop: stopped(2), panes: []bayPane{of(&shell, false), of(&helper, true)}},
		"stopped, and started in its pane":  {stop: stopped(2), panes: []bayPane{of(&shell, true), of(&helper, true)}, want: "%2"},
		"stopped, and started in a new one": {stop: stopped(0), panes: []bayPane{of(&lead, true), of(&helper, true)}, want: "%3"},
	} {
		bay := &manifest.Bay{Surfaces: []manifest.Surface{lead, helper, shell}, StoppedLead: c.stop}
		got := ""
		if p := runningLead(bay, c.panes); p != nil {
			got = p.id
		}
		if got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

func TestStartBringsAPausedItemToTheFront(t *testing.T) {
	f := newSpinoffFixture(t)
	f.addItem(t, "later", `{"name":"later","kind":"goal","status":"open","level":"paused"}`)
	if err := f.start("later", "labs", "", ""); err != nil {
		t.Fatal(err)
	}
	if len(f.calls) == 0 || f.calls[0] != "set later --level front" || !strings.Contains(f.out.String(), "later was paused and is now front.") {
		t.Errorf("calls = %v, output = %q", f.calls, f.out)
	}
	// No agent is started on an item that docket leaves paused.
	f = newSpinoffFixture(t)
	f.addItem(t, "later", `{"name":"later","kind":"goal","status":"open","level":"paused"}`)
	f.fail = "set later"
	if err := f.start("later", "labs", "", ""); err == nil || f.count("NewWindowInBackground") != 0 {
		t.Errorf("err = %v", err)
	}
	// A start that fails leaves the item as it was.
	f = newSpinoffFixture(t)
	f.addItem(t, "later", `{"name":"later","kind":"goal","status":"open","level":"paused"}`)
	if err := f.start("later", "nowhere", "", ""); err == nil || strings.Join(f.calls, ",") != "set later --level front,set later --level paused" {
		t.Errorf("err = %v, calls = %v", err, f.calls)
	}
	// An area keeps its level, and an item at the front is not set.
	f = newSpinoffFixture(t)
	f.addItem(t, "parts", `{"name":"parts","kind":"area","status":"open","level":"paused"}`)
	for _, name := range []string{"parts", "search"} {
		if err := f.start(name, "labs", "", ""); err != nil || f.called("set ") {
			t.Errorf("%s: %v, %v", name, err, f.calls)
		}
	}
}

func TestLeadRefuses(t *testing.T) {
	f := newSpinoffFixture(t)
	if err := f.start("search", "labs", "", ""); err != nil {
		t.Fatal(err)
	}
	item, ref, err := f.ownBay("search")
	if err != nil || ref != "labs/b1001" {
		t.Fatalf("%q, %v", ref, err)
	}
	if _, ref, err := f.ownBay("alone"); err != nil || ref != "" {
		t.Errorf("an item without a bay: %q, %v", ref, err)
	}
	// bay records a pane that tmux does not have.
	if err := manifest.LockedUpdate(filepath.Join(filepath.Dir(f.stateDir), "manifest.json"), func(m *manifest.Manifest) error {
		m.FindDock("labs").FindBayByID("b1001").Surfaces[0].Tmux.PaneID = "%999"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.lead(item, ref, ""); err == nil || !strings.Contains(err.Error(), "bay recover") {
		t.Errorf("an agent's pane that is gone: %v", err)
	}
	item.Status = "closed"
	if err := f.lead(item, ref, ""); err == nil || !strings.Contains(err.Error(), "docket reopen search") {
		t.Errorf("a closed item: %v", err)
	}
}

// A stand-in for bay records its arguments and prints what is given to it.
func TestStartSessionSaysWhereTheLeadIs(t *testing.T) {
	was := startProgram
	t.Cleanup(func() { startProgram = was })
	for _, c := range []struct {
		req             docket.StartRequest
		prints          string
		args, bay, pane string
	}{
		{docket.StartRequest{Item: "a", Dock: "labs", Branch: "left"}, "Started an agent on a in labs/b7.", "start a --dock labs --branch=left", "labs/b7", ""},
		{docket.StartRequest{Item: "a"}, "a was paused and is now front.\nStarted an agent on a in labs/b7.", "start a", "labs/b7", ""},
		{docket.StartRequest{Item: "a"}, "The lead of a runs in labs/b7, pane %12.", "start a", "labs/b7", "%12"},
	} {
		dir := t.TempDir()
		stub := filepath.Join(dir, "stub")
		script := "#!/bin/sh\necho \"$@\" > '" + dir + "/args'\ncat <<'EOF'\n" + c.prints + "\nEOF\n"
		if err := os.WriteFile(stub, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		startProgram = func() (string, error) { return stub, nil }
		r := startSession(c.req)
		args, _ := os.ReadFile(filepath.Join(dir, "args"))
		if strings.TrimSpace(string(args)) != c.args {
			t.Errorf("arguments = %q, want %q", args, c.args)
		}
		if !r.ok || r.item != "a" || r.bay != c.bay || r.pane != c.pane || r.note != c.prints {
			t.Errorf("result = %+v", r)
		}
	}
}

func TestStartedBay(t *testing.T) {
	for text, want := range map[string]string{
		"Started an agent on a in labs/b7.": "labs/b7",
		"Item a already has a bay with the role review: labs/b6.\nStarted an agent on a in labs/b7 with the role review.": "labs/b7",
		"Warning: no": "",
	} {
		if got := startedBay(text); got != want {
			t.Errorf("%q: %q", text, got)
		}
	}
}
