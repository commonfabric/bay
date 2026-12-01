package engine

import (
	"errors"
	"os"
	"testing"

	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/tmux"
)

// addressFixture is a dock whose session ended, with one bay of an agent, a
// second agent in the same window and a shell.
func addressFixture(t *testing.T) (*Engine, *tmux.Mock, string) {
	t.Helper()
	eng, _ := testEngine(t)
	mock := eng.Tmux.(*tmux.Mock)
	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Agent: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(bay.Path, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, s := range []SurfaceAddOptions{
		{Type: manifest.SurfaceTypeAgent, Agent: "claude", Name: "two", SplitDir: "v"},
		{Type: manifest.SurfaceTypeShell, Name: "sh", SplitDir: "v"},
	} {
		s.DockName, s.BayName = "labs", bay.ID
		if err := eng.SurfaceAdd(s); err != nil {
			t.Fatal(err)
		}
	}
	for _, s := range addressSurfaces(t, eng, bay.ID) {
		if err := eng.RecordSession("labs", bay.ID, s.Name, manifest.AgentSession{ID: "old-" + s.Name, PID: 1}); err != nil {
			t.Fatal(err)
		}
	}
	if err := mock.KillSession("labs"); err != nil {
		t.Fatal(err)
	}
	return eng, mock, bay.ID
}

func addressSurfaces(t *testing.T, eng *Engine, bayID string) []manifest.Surface {
	t.Helper()
	m, err := eng.LoadManifest()
	if err != nil {
		t.Fatal(err)
	}
	return m.FindDock("labs").FindBayByID(bayID).Surfaces
}

// recoverWith recovers the dock and runs started before each agent's command.
func recoverWith(t *testing.T, eng *Engine, mock *tmux.Mock, started func(pane string)) {
	t.Helper()
	eng.Tmux = startWatcher{mock, started}
	if _, err := eng.Recover(); err != nil {
		t.Fatal(err)
	}
	eng.Tmux = mock
}

// An agent that recovery starts is recorded before its pane is saved, on its
// own surface, and the save keeps the record and ends the address.
func TestRecover_RecordsByAddress(t *testing.T) {
	for name, all := range map[string]bool{"all docks": true, "one dock": false} {
		t.Run(name, func(t *testing.T) {
			eng, mock, bayID := addressFixture(t)
			var panes []string
			eng.Tmux = startWatcher{mock, func(pane string) {
				panes = append(panes, pane)
				if err := eng.RecordSessionByAddress(pane, manifest.AgentSession{ID: "new " + pane, PID: 2}); err != nil {
					t.Errorf("%s: %v", pane, err)
				}
			}}
			var err error
			if all {
				_, err = eng.Recover()
			} else {
				_, err = eng.DockRecover("labs")
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(panes) != 2 {
				t.Fatalf("%d agents started, want 2", len(panes))
			}
			s := addressSurfaces(t, eng, bayID)
			for i := range 2 {
				if s[i].Session == nil || s[i].Session.ID != "new "+s[i].Tmux.PaneID {
					t.Errorf("%s in %s has the conversation %+v", s[i].Name, s[i].Tmux.PaneID, s[i].Session)
				}
			}
			if s[2].Session != nil {
				t.Errorf("the shell kept the conversation of its old pane: %+v", s[2].Session)
			}
			for _, pane := range panes {
				if v, err := mock.GetPaneOption(pane, PaneAddressOption); err != nil || v != "" {
					t.Errorf("the address of %s after the save is %q, %v", pane, v, err)
				}
			}
			if v, _ := mock.GetPaneOption(s[2].Tmux.PaneID, PaneAddressOption); v != "" {
				t.Errorf("the shell's pane has the address %q", v)
			}
		})
	}
}

// Only one pane of a window that is still there is made again.
func TestRecover_RecordsByAddressInAKeptWindow(t *testing.T) {
	eng, mock, bayID := addressFixture(t)
	recoverWith(t, eng, mock, func(string) {})
	second := addressSurfaces(t, eng, bayID)[1].Tmux.PaneID
	if err := mock.KillPane(second); err != nil {
		t.Fatal(err)
	}
	starts := 0
	recoverWith(t, eng, mock, func(pane string) {
		starts++
		if err := eng.RecordSessionByAddress(pane, manifest.AgentSession{ID: "again"}); err != nil {
			t.Error(err)
		}
	})
	if s := addressSurfaces(t, eng, bayID)[1]; starts != 1 || s.Session == nil || s.Session.ID != "again" {
		t.Errorf("%d starts, conversation %+v", starts, s.Session)
	}
}

// An address holds only while the surface has the session and the pane that
// recovery read, also when it could not be cleared.
func TestPaneAddress_EndsWithTheSave(t *testing.T) {
	eng, mock, bayID := addressFixture(t)
	address := map[string]string{}
	recoverWith(t, eng, mock, func(pane string) {
		address[pane], _ = mock.GetPaneOption(pane, PaneAddressOption)
	})
	for pane, value := range address {
		if value == "" {
			t.Fatalf("%s had no address when its command started", pane)
		}
		if err := mock.SetPaneOption(pane, PaneAddressOption, value); err != nil {
			t.Fatal(err)
		}
		if err := eng.RecordSessionByAddress(pane, manifest.AgentSession{ID: "late"}); !errors.Is(err, ErrNoPaneAddress) {
			t.Errorf("%s: err = %v, want ErrNoPaneAddress", pane, err)
		}
	}
	for _, s := range addressSurfaces(t, eng, bayID) {
		if s.Session != nil {
			t.Errorf("%s has the conversation %+v", s.Name, s.Session)
		}
	}
}

func TestPaneAddress_Holds(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(*manifest.Dock, *manifest.Bay)
		holds  bool
	}{
		"unchanged":       {func(d *manifest.Dock, b *manifest.Bay) {}, true},
		"renamed":         {func(d *manifest.Dock, b *manifest.Bay) { b.Surfaces[0].Name = "other" }, true},
		"another session": {func(d *manifest.Dock, b *manifest.Bay) { d.SessionID = "another" }, false},
		"another pane":    {func(d *manifest.Dock, b *manifest.Bay) { b.Surfaces[0].Tmux.PaneID = "%77" }, false},
		"no pane":         {func(d *manifest.Dock, b *manifest.Bay) { b.Surfaces[0].Tmux = nil }, false},
		"surface closed":  {func(d *manifest.Dock, b *manifest.Bay) { b.Surfaces = b.Surfaces[1:] }, false},
		"number used again": {func(d *manifest.Dock, b *manifest.Bay) {
			b.Surfaces[0] = manifest.Surface{ID: b.Surfaces[0].ID, Name: "new", Tmux: &manifest.TmuxAttrs{PaneID: "%88"}}
		}, false},
		"bay closed":   {func(d *manifest.Dock, b *manifest.Bay) { b.ID = "b1999" }, false},
		"dock renamed": {func(d *manifest.Dock, b *manifest.Bay) { d.Name = "other" }, false},
	} {
		t.Run(name, func(t *testing.T) {
			eng, mock, bayID := addressFixture(t)
			first := true
			recoverWith(t, eng, mock, func(pane string) {
				if !first {
					return
				}
				first = false
				before, err := eng.LoadManifest()
				if err != nil {
					t.Fatal(err)
				}
				if err := eng.withManifest(func(m *manifest.Manifest) error {
					d := m.FindDock("labs")
					tc.change(d, d.FindBayByID(bayID))
					return nil
				}); err != nil {
					t.Fatal(err)
				}
				for _, err := range []error{
					eng.RecordSessionByAddress(pane, manifest.AgentSession{ID: "x"}),
					eng.EndSessionByAddress(pane, "x"),
				} {
					if tc.holds != (err == nil) || (err != nil && !errors.Is(err, ErrNoPaneAddress)) {
						t.Errorf("err = %v, holds = %v", err, tc.holds)
					}
				}
				// What recovery saves is not the point here.
				if err := eng.withManifest(func(m *manifest.Manifest) error { *m = *before; return nil }); err != nil {
					t.Fatal(err)
				}
			})
			if first {
				t.Fatal("no agent was started")
			}
		})
	}
}

// An end removes only its own conversation.
func TestEndSessionByAddress(t *testing.T) {
	eng, mock, bayID := addressFixture(t)
	first := true
	recoverWith(t, eng, mock, func(pane string) {
		if !first {
			return
		}
		first = false
		session := func() *manifest.AgentSession { return addressSurfaces(t, eng, bayID)[0].Session }
		if err := eng.RecordSessionByAddress(pane, manifest.AgentSession{ID: "x"}); err != nil {
			t.Error(err)
		}
		if err := eng.EndSessionByAddress(pane, "y"); err != nil || session() == nil {
			t.Errorf("another's end: %v, conversation %+v", err, session())
		}
		if err := eng.EndSessionByAddress(pane, "x"); err != nil || session() != nil {
			t.Errorf("its own end: %v, conversation %+v", err, session())
		}
	})
}

// A pane with no address, or one that cannot be read, has none that holds.
func TestPaneAddress_None(t *testing.T) {
	eng, mock, bayID := addressFixture(t)
	recoverWith(t, eng, mock, func(string) {})
	pane := addressSurfaces(t, eng, bayID)[0].Tmux.PaneID
	for _, value := range []string{"", "x", "{", `{"surface":"one"}`, "{}"} {
		if err := mock.SetPaneOption(pane, PaneAddressOption, value); err != nil {
			t.Fatal(err)
		}
		if err := eng.RecordSessionByAddress(pane, manifest.AgentSession{ID: "x"}); !errors.Is(err, ErrNoPaneAddress) {
			t.Errorf("%q: %v", value, err)
		}
	}
	if err := eng.RecordSessionByAddress("%none", manifest.AgentSession{ID: "x"}); !errors.Is(err, ErrNoPaneAddress) {
		t.Errorf("a pane that is not there: %v", err)
	}
}

// A surface without a number, or of a bay without an ID, gets no address.
func TestSetPaneAddress_NeedsNumbers(t *testing.T) {
	eng, _ := testEngine(t)
	mock := eng.Tmux.(*tmux.Mock)
	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Agent: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	pane := bay.Surfaces[0].Tmux.PaneID
	for name, tc := range map[string]struct {
		bay   string
		id    int
		known bool
		want  bool
	}{
		"both":                {"b1001", 1, true, true},
		"no bay ID":           {"", 1, true, false},
		"no surface number":   {"b1001", 0, true, false},
		"not read beforehand": {"b1001", 1, false, false},
	} {
		if err := mock.SetPaneOption(pane, PaneAddressOption, ""); err != nil {
			t.Fatal(err)
		}
		s := &manifest.Surface{ID: tc.id, Type: manifest.SurfaceTypeAgent}
		read := recordedPanes{"s", map[*manifest.Surface]paneIDs{}}
		if tc.known {
			read.ids[s] = paneIDs{"@1", "%1"}
		}
		eng.setPaneAddress("labs", &manifest.Bay{ID: tc.bay}, s, pane, read)
		if v, _ := mock.GetPaneOption(pane, PaneAddressOption); (v != "") != tc.want {
			t.Errorf("%s: address = %q, want one: %v", name, v, tc.want)
		}
	}
}
