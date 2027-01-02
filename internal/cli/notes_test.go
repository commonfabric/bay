package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/commonfabric/bay/internal/manifest"
)

func TestNotes(t *testing.T) {
	for name, c := range map[string]struct {
		own       bool // the item has a bay of its own
		withAgent bool
		given     string // the instruction given
		role      string
		prompt    string
	}{
		"a shell in an item with no bay":  {},
		"a shell beside the item's bay":   {own: true, role: notesRole},
		"an agent in an item with no bay": {withAgent: true, prompt: startPrompt("search")},
		"an agent with an instruction":    {withAgent: true, given: "Write the plan.", prompt: "Write the plan."},
		"an agent beside the item's bay":  {own: true, withAgent: true, role: notesRole, prompt: helperPrompt("search")},
	} {
		t.Run(name, func(t *testing.T) {
			f := newSpinoffFixture(t)
			if c.own {
				if err := f.start("search", "labs", "claude", ""); err != nil {
					t.Fatal(err)
				}
			}
			if err := f.notes("search", "labs", "", c.given, c.withAgent); err != nil {
				t.Fatal(err)
			}
			dir := filepath.Join(f.stateDir, "items", "search", "notes")
			if info, err := os.Stat(dir); err != nil || !info.IsDir() {
				t.Fatalf("the notes folder: %v", err)
			}
			m, err := f.eng.LoadManifest()
			if err != nil {
				t.Fatal(err)
			}
			bays := m.FindDock("labs").Bays
			b := &bays[len(bays)-1]
			want := manifest.SurfaceTypeShell
			if c.withAgent {
				want = manifest.SurfaceTypeAgent
			}
			if b.Type != manifest.BayTypeExternal || b.Path != dir || b.Item != "search" || b.Role != c.role || len(b.Surfaces) != 1 || b.Surfaces[0].Type != want {
				t.Errorf("the notes bay is %+v", b)
			}
			if got := tabName(b); got != "notes" {
				t.Errorf("its tab is named %q", got)
			}
			if c.prompt != "" {
				sent := ""
				for _, call := range f.tmux.Calls {
					sent += strings.Join(call.Args, " ") + "\n"
				}
				if !strings.Contains(sent, strings.ReplaceAll(c.prompt, "'", `'\''`)) {
					t.Errorf("no agent was started with %q; tmux was given:\n%s", c.prompt, sent)
				}
			}

			f.out.Reset()
			if err := f.notes("search", "labs", "", "", false); err != nil || !strings.Contains(f.out.String(), "are open in labs/"+b.ID) {
				t.Errorf("opening it again: %v, %q", err, f.out)
			}
			if m, err = f.eng.LoadManifest(); err != nil || len(m.FindDock("labs").Bays) != len(bays) {
				t.Errorf("opening it again made a bay: %v", err)
			}

			if err := os.WriteFile(filepath.Join(dir, "plan.md"), []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := f.eng.BayClose("labs", b.ID, true); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(dir, "plan.md")); err != nil {
				t.Errorf("closing the bay removed a note: %v", err)
			}
		})
	}
	f := newSpinoffFixture(t)
	if err := f.notes("over", "labs", "", "", false); err == nil || !strings.Contains(err.Error(), "docket reopen over") {
		t.Errorf("a closed item: %v", err)
	}
}
