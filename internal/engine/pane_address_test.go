package engine

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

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

// paneAt is what a hook in the pane reads.
func paneAt(t *testing.T, mock *tmux.Mock, pane string) tmux.CurrentPane {
	t.Helper()
	mock.SetCurrentPaneID(pane)
	p, err := mock.CurrentPane()
	if err != nil {
		t.Fatal(err)
	}
	return p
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
				if err := eng.RecordSessionByAddress(paneAt(t, mock, pane), manifest.AgentSession{ID: "new " + pane, PID: 2}); err != nil {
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
				if v, err := mock.GetPaneOption(pane, tmux.PaneAddressOption); err != nil || v != "" {
					t.Errorf("the address of %s after the save is %q, %v", pane, v, err)
				}
			}
			if v, _ := mock.GetPaneOption(s[2].Tmux.PaneID, tmux.PaneAddressOption); v != "" {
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
		if err := eng.RecordSessionByAddress(paneAt(t, mock, pane), manifest.AgentSession{ID: "again"}); err != nil {
			t.Error(err)
		}
	})
	if s := addressSurfaces(t, eng, bayID)[1]; starts != 1 || s.Session == nil || s.Session.ID != "again" {
		t.Errorf("%d starts, conversation %+v", starts, s.Session)
	}
}

// After the save an address that could not be cleared records only on the
// surface that the manifest gives the pane, as a hook without an address does.
func TestPaneAddress_EndsWithTheSave(t *testing.T) {
	eng, mock, bayID := addressFixture(t)
	address := map[string]string{}
	recoverWith(t, eng, mock, func(pane string) {
		address[pane], _ = mock.GetPaneOption(pane, tmux.PaneAddressOption)
	})
	for pane, value := range address {
		if value == "" {
			t.Fatalf("%s had no address when its command started", pane)
		}
		if err := mock.SetPaneOption(pane, tmux.PaneAddressOption, value); err != nil {
			t.Fatal(err)
		}
		if err := eng.RecordSessionByAddress(paneAt(t, mock, pane), manifest.AgentSession{ID: "late " + pane}); err != nil {
			t.Errorf("%s: %v", pane, err)
		}
	}
	for _, s := range addressSurfaces(t, eng, bayID) {
		if s.Type == manifest.SurfaceTypeShell {
			continue
		}
		if s.Session == nil || s.Session.ID != "late "+s.Tmux.PaneID {
			t.Errorf("%s with pane %s has the conversation %+v", s.Name, s.Tmux.PaneID, s.Session)
		}
	}
	// An address whose pane the save gave to no surface does not hold.
	for pane, value := range address {
		other, err := mock.SplitWindow(pane, "v", "/", false)
		if err != nil {
			t.Fatal(err)
		}
		if err := mock.SetPaneOption(other, tmux.PaneAddressOption, value); err != nil {
			t.Fatal(err)
		}
		if err := eng.RecordSessionByAddress(paneAt(t, mock, other), manifest.AgentSession{ID: "wrong"}); !errors.Is(err, ErrNoPaneAddress) {
			t.Errorf("address of %s on %s: err = %v, want ErrNoPaneAddress", pane, other, err)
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
		"made again with the old pane ID": {func(d *manifest.Dock, b *manifest.Bay) {
			b.Surfaces[0].ID = b.NextSurfaceID()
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
					eng.RecordSessionByAddress(paneAt(t, mock, pane), manifest.AgentSession{ID: "x"}),
					eng.EndSessionByAddress(paneAt(t, mock, pane), "x"),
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
		if err := eng.RecordSessionByAddress(paneAt(t, mock, pane), manifest.AgentSession{ID: "x"}); err != nil {
			t.Error(err)
		}
		if err := eng.EndSessionByAddress(paneAt(t, mock, pane), "y"); err != nil || session() == nil {
			t.Errorf("another's end: %v, conversation %+v", err, session())
		}
		if err := eng.EndSessionByAddress(paneAt(t, mock, pane), "x"); err != nil || session() != nil {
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
		if err := mock.SetPaneOption(pane, tmux.PaneAddressOption, value); err != nil {
			t.Fatal(err)
		}
		if err := eng.RecordSessionByAddress(paneAt(t, mock, pane), manifest.AgentSession{ID: "x"}); !errors.Is(err, ErrNoPaneAddress) {
			t.Errorf("%q: %v", value, err)
		}
	}
	// An address that names no recovery does not hold where no recovery is
	// named, whatever the IDs.
	m, err := eng.LoadManifest()
	if err != nil {
		t.Fatal(err)
	}
	if err := mock.SetSessionOption("labs", tmux.RecoveryOption, ""); err != nil {
		t.Fatal(err)
	}
	s := addressSurfaces(t, eng, bayID)[0]
	data, err := json.Marshal(paneAddress{Dock: "labs", Bay: bayID, Surface: s.ID, Session: m.FindDock("labs").SessionID, Pane: pane})
	if err != nil {
		t.Fatal(err)
	}
	if err := eng.RecordSessionByAddress(tmux.CurrentPane{ID: pane, Address: string(data)}, manifest.AgentSession{ID: "x"}); !errors.Is(err, ErrNoPaneAddress) {
		t.Errorf("no recovery named: %v", err)
	}
	if err := eng.RecordSessionByAddress(tmux.CurrentPane{ID: "%none"}, manifest.AgentSession{ID: "x"}); !errors.Is(err, ErrNoPaneAddress) {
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
		run   string
		want  bool
	}{
		"both":                {"b1001", 1, true, "r", true},
		"no bay ID":           {"", 1, true, "r", false},
		"no surface number":   {"b1001", 0, true, "r", false},
		"not read beforehand": {"b1001", 1, false, "r", false},
		"no recovery name":    {"b1001", 1, true, "", false},
	} {
		if err := mock.SetPaneOption(pane, tmux.PaneAddressOption, ""); err != nil {
			t.Fatal(err)
		}
		s := &manifest.Surface{ID: tc.id, Type: manifest.SurfaceTypeAgent}
		read := recordedPanes{sessionID: "s", run: tc.run, ids: map[*manifest.Surface]paneIDs{}}
		if tc.known {
			read.ids[s] = paneIDs{"@1", "%1"}
		}
		eng.setPaneAddress("labs", &manifest.Bay{ID: tc.bay}, s, pane, read)
		if v, _ := mock.GetPaneOption(pane, tmux.PaneAddressOption); (v != "") != tc.want {
			t.Errorf("%s: address = %q, want one: %v", name, v, tc.want)
		}
	}
}

// An interrupted recovery's addresses end when the next recovery starts, and
// what they recorded before that is dropped with the panes.
func TestPaneAddress_EndsWithTheNextRecovery(t *testing.T) {
	for name, reports := range map[string]bool{"the new agent reports": true, "it does not": false} {
		t.Run(name, func(t *testing.T) {
			eng, mock, bayID := addressFixture(t)
			var old []string
			m, err := eng.LoadManifest()
			if err != nil {
				t.Fatal(err)
			}
			// A recovery that does not get to its save.
			d := m.FindDock("labs")
			read := recordedPanesOf(d)
			if _, err := eng.applyRecoveredSessionID(d); err != nil {
				t.Fatal(err)
			}
			eng.beginRecovery(d, &read)
			invalidateRecordedTmuxAttrs(d)
			eng.Tmux = startWatcher{mock, func(pane string) { old = append(old, pane) }}
			eng.recoverDockBays(d, m, read)
			eng.Tmux = mock
			for _, pane := range old {
				if err := eng.RecordSessionByAddress(paneAt(t, mock, pane), manifest.AgentSession{ID: "first"}); err != nil {
					t.Fatal(err)
				}
			}
			late := func() {
				for _, pane := range old {
					if err := eng.RecordSessionByAddress(paneAt(t, mock, pane), manifest.AgentSession{ID: "late"}); !errors.Is(err, ErrNoPaneAddress) {
						t.Errorf("%s: %v, want ErrNoPaneAddress", pane, err)
					}
				}
			}
			starts := 0
			recoverWith(t, eng, mock, func(pane string) {
				starts++
				if reports {
					if err := eng.RecordSessionByAddress(paneAt(t, mock, pane), manifest.AgentSession{ID: "second"}); err != nil {
						t.Error(err)
					}
				}
				late()
			})
			late()
			if len(old) != 2 || starts != 2 {
				t.Fatalf("%d and %d agents started, want 2 each", len(old), starts)
			}
			for _, s := range addressSurfaces(t, eng, bayID)[:2] {
				if got := s.Session; reports != (got != nil) || (got != nil && got.ID != "second") {
					t.Errorf("%s has the conversation %+v", s.Name, got)
				}
			}
		})
	}
}

// What is reported between recovery's read and its start in the dock belongs
// to a pane before it. A surface that has other IDs by then is not touched.
func TestBeginRecovery_ReadsConversationsAgain(t *testing.T) {
	eng, mock, bayID := addressFixture(t)
	m, err := eng.LoadManifest()
	if err != nil {
		t.Fatal(err)
	}
	d := m.FindDock("labs")
	read := recordedPanesOf(d)
	if err := mock.NewSession("labs"); err != nil {
		t.Fatal(err)
	}
	if err := eng.withManifest(func(m *manifest.Manifest) error {
		s := m.FindDock("labs").FindBayByID(bayID).Surfaces
		s[0].Session = &manifest.AgentSession{ID: "since"}
		s[1].Session = &manifest.AgentSession{ID: "elsewhere"}
		s[1].Tmux.PaneID = "%77"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	eng.beginRecovery(d, &read)
	s := d.FindBayByID(bayID).Surfaces
	if read.run == "" || s[0].Session.ID != "since" || s[1].Session.ID != "old-two" {
		t.Errorf("run %q, conversations %+v, %+v", read.run, s[0].Session, s[1].Session)
	}
	if v, _ := mock.GetSessionOption("labs", tmux.RecoveryOption); v != read.run {
		t.Errorf("the session names %q, want %q", v, read.run)
	}
	// Without a session to name it on, there are no addresses.
	none := recordedPanes{}
	eng.beginRecovery(&manifest.Dock{Name: "none"}, &none)
	if none.run != "" {
		t.Errorf("run = %q, want none", none.run)
	}
}

// A save that fails leaves the addresses, which then still hold.
func TestMergeRecoveredDockState_FailedSaveKeepsAddresses(t *testing.T) {
	eng, mock, _ := addressFixture(t)
	m, err := eng.LoadManifest()
	if err != nil {
		t.Fatal(err)
	}
	d := m.FindDock("labs")
	read := recordedPanesOf(d)
	if _, err := eng.applyRecoveredSessionID(d); err != nil {
		t.Fatal(err)
	}
	eng.beginRecovery(d, &read)
	invalidateRecordedTmuxAttrs(d)
	outcome := eng.recoverDockBays(d, m, read)
	if err := eng.withManifest(func(m *manifest.Manifest) error { m.FindDock("labs").Name = "other"; return nil }); err != nil {
		t.Fatal(err)
	}
	if err := eng.mergeRecoveredDockState(d, read, outcome.created); err == nil {
		t.Fatal("the save did not fail")
	}
	n := 0
	for s := range outcome.created {
		if v, _ := mock.GetPaneOption(s.Tmux.PaneID, tmux.PaneAddressOption); v != "" {
			n++
		}
	}
	if n != 2 {
		t.Errorf("%d addresses are left, want 2", n)
	}
}

// interrupted is a dock whose recovery made panes and did not save them. It
// returns the first pane and what a new recovery has read.
func interrupted(t *testing.T) (eng *Engine, mock *tmux.Mock, bayID, pane string, d *manifest.Dock, read recordedPanes) {
	t.Helper()
	eng, mock, bayID = addressFixture(t)
	start := func() (*manifest.Manifest, *manifest.Dock, recordedPanes) {
		m, err := eng.LoadManifest()
		if err != nil {
			t.Fatal(err)
		}
		d := m.FindDock("labs")
		read := recordedPanesOf(d)
		if _, err := eng.applyRecoveredSessionID(d); err != nil {
			t.Fatal(err)
		}
		return m, d, read
	}
	m, first, firstRead := start()
	eng.beginRecovery(first, &firstRead)
	invalidateRecordedTmuxAttrs(first)
	var panes []string
	eng.Tmux = startWatcher{mock, func(pane string) { panes = append(panes, pane) }}
	eng.recoverDockBays(first, m, firstRead)
	eng.Tmux = mock
	if len(panes) == 0 {
		t.Fatal("no agent was started")
	}
	_, d, read = start()
	return eng, mock, bayID, panes[0], d, read
}

// hookedTmux runs before and after its calls.
type hookedTmux struct {
	*tmux.Mock
	beforeName, afterName, afterRecovery func()
}

func (h hookedTmux) SetSessionOption(session, option, value string) error {
	if option == tmux.RecoveryOption && h.beforeName != nil {
		h.beforeName()
	}
	err := h.Mock.SetSessionOption(session, option, value)
	if option == tmux.RecoveryOption && h.afterName != nil {
		h.afterName()
	}
	return err
}

func (h hookedTmux) PaneRecovery(paneID string, limit time.Duration) (string, error) {
	recovery, err := h.Mock.PaneRecovery(paneID, limit)
	if h.afterRecovery != nil {
		h.afterRecovery()
	}
	return recovery, err
}

// A hook that read its pane before the next recovery started does not record.
func TestRecordSessionByAddress_NextRecoveryStarted(t *testing.T) {
	eng, mock, bayID, pane, d, read := interrupted(t)
	p := paneAt(t, mock, pane)
	eng.beginRecovery(d, &read)
	if err := eng.RecordSessionByAddress(p, manifest.AgentSession{ID: "late"}); !errors.Is(err, ErrNoPaneAddress) {
		t.Errorf("err = %v, want ErrNoPaneAddress", err)
	}
	if got := addressSurfaces(t, eng, bayID)[0].Session; got != nil && got.ID == "late" {
		t.Errorf("recorded %+v", got)
	}
}

// What is recorded before the next recovery names itself is in what it reads.
func TestBeginRecovery_NamesThenReads(t *testing.T) {
	eng, mock, bayID, pane, d, read := interrupted(t)
	p := paneAt(t, mock, pane)
	eng.Tmux = hookedTmux{Mock: mock, beforeName: func() {
		if err := eng.RecordSessionByAddress(p, manifest.AgentSession{ID: "before"}); err != nil {
			t.Error(err)
		}
	}}
	eng.beginRecovery(d, &read)
	if got := d.FindBayByID(bayID).Surfaces[0].Session; got == nil || got.ID != "before" {
		t.Errorf("recovery read %+v", got)
	}
}

// A hook that saw the earlier name under the lock writes before the next
// recovery reads.
func TestBeginRecovery_ReadsAfterTheHookWrites(t *testing.T) {
	eng, mock, bayID, pane, d, read := interrupted(t)
	p := paneAt(t, mock, pane)
	named, done := make(chan struct{}), make(chan struct{})
	starter := *eng
	starter.Tmux = hookedTmux{Mock: mock, afterName: func() { close(named) }}
	eng.Tmux = hookedTmux{Mock: mock, afterRecovery: func() {
		go func() {
			defer close(done)
			starter.beginRecovery(d, &read)
		}()
		<-named
		select {
		case <-done:
		case <-time.After(100 * time.Millisecond):
		}
	}}
	if err := eng.RecordSessionByAddress(p, manifest.AgentSession{ID: "during"}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("no tmux call under the lock, or the recovery did not finish")
	}
	if got := d.FindBayByID(bayID).Surfaces[0].Session; got == nil || got.ID != "during" {
		t.Errorf("recovery read %+v", got)
	}
}

// A tmux that does not answer is an error, and nothing is recorded.
func TestRecordSessionByAddress_TmuxSilent(t *testing.T) {
	eng, mock, bayID, pane, _, _ := interrupted(t)
	p := paneAt(t, mock, pane)
	eng.Tmux = silentTmux{mock}
	if err := eng.RecordSessionByAddress(p, manifest.AgentSession{ID: "x"}); err == nil || errors.Is(err, ErrNoPaneAddress) {
		t.Errorf("err = %v, want an error that is not ErrNoPaneAddress", err)
	}
	if got := addressSurfaces(t, eng, bayID)[0].Session; got != nil && got.ID == "x" {
		t.Errorf("recorded %+v", got)
	}
}

type silentTmux struct{ *tmux.Mock }

func (t silentTmux) PaneRecovery(pane string, limit time.Duration) (string, error) {
	recovery, _ := t.Mock.PaneRecovery(pane, limit)
	if limit != paneRecoveryWait {
		return recovery, nil
	}
	return recovery, errors.New("no answer")
}

// noNameTmux cannot set the recovery's name.
type noNameTmux struct{ *tmux.Mock }

func (h noNameTmux) SetSessionOption(session, option, value string) error {
	if option == tmux.RecoveryOption {
		return errors.New("tmux failed")
	}
	return h.Mock.SetSessionOption(session, option, value)
}

// A recovery that cannot name itself makes no pane and saves nothing, since
// an earlier recovery's addresses would still hold beside its panes.
func TestRecover_StopsWithoutItsName(t *testing.T) {
	for name, run := range map[string]func(*Engine) error{
		"all docks": func(e *Engine) error { _, err := e.Recover(); return err },
		"one dock":  func(e *Engine) error { _, err := e.DockRecover("labs"); return err },
	} {
		t.Run(name, func(t *testing.T) {
			eng, mock, bayID, pane, _, _ := interrupted(t)
			before := addressSurfaces(t, eng, bayID)
			calls := len(mock.Calls)
			eng.Tmux = noNameTmux{mock}
			if err := run(eng); err == nil || !strings.Contains(err.Error(), "naming the recovery") {
				t.Errorf("err = %v, want one about naming the recovery", err)
			}
			eng.Tmux = mock
			for _, c := range mock.Calls[calls:] {
				switch c.Method {
				case "NewWindow", "NewWindowInBackground", "SplitWindow", "RespawnPane", "SendKeys":
					t.Errorf("recovery went on: %s %v", c.Method, c.Args)
				}
			}
			after := addressSurfaces(t, eng, bayID)
			for i := range after {
				if *after[i].Tmux != *before[i].Tmux {
					t.Errorf("%s saved: %+v, was %+v", after[i].Name, after[i].Tmux, before[i].Tmux)
				}
			}
			// The killed recovery's address still holds, as it did before.
			if err := eng.RecordSessionByAddress(paneAt(t, mock, pane), manifest.AgentSession{ID: "a"}); err != nil {
				t.Error(err)
			}
		})
	}
}

// slowRecoveryTmux answers the read of a recovery's name after a delay.
type slowRecoveryTmux struct {
	*tmux.Mock
	delay time.Duration
}

func (h slowRecoveryTmux) PaneRecovery(pane string, limit time.Duration) (string, error) {
	time.Sleep(h.delay)
	return h.Mock.PaneRecovery(pane, limit)
}

// Hooks that arrive together wait for the lock in turn, while each holds it
// for its tmux call, and none is lost.
func TestRecordSessionByAddress_HooksAtOnce(t *testing.T) {
	eng, mock, _, pane, _, _ := interrupted(t)
	p := paneAt(t, mock, pane)
	eng.Tmux = slowRecoveryTmux{mock, 80 * time.Millisecond}
	const n = 20
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = eng.RecordSessionByAddress(p, manifest.AgentSession{ID: "x", PID: i + 1})
		}()
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Errorf("hook %d: %v", i, err)
		}
	}
}

// The save does not give a closed surface's pane to a later surface with its
// name, also when the later one has the IDs the closed one had.
func TestMergeRecoveredDockState_ClosedSurfaceNotFoundByName(t *testing.T) {
	dock := func(id int, window, pane string) *manifest.Dock {
		return &manifest.Dock{Name: "d", SessionID: "S0", Bays: []manifest.Bay{{ID: "b1", Path: "/p", Surfaces: []manifest.Surface{
			{ID: id, Name: "agent", Type: manifest.SurfaceTypeAgent, Tmux: &manifest.TmuxAttrs{WindowID: window, PaneID: pane}},
		}}}}
	}
	dst := dock(3678000000000999, "@3", "%6")
	src := dock(3678000000000005, "@8", "%20")
	closed := &src.Bays[0].Surfaces[0]
	read := recordedPanes{sessionID: "S0", run: "B", ids: map[*manifest.Surface]paneIDs{closed: {"@3", "%6"}}}
	mergeRecoveredDockRuntimeState(dst, src, read, map[*manifest.Surface]bool{closed: true})
	if got := dst.Bays[0].Surfaces[0].Tmux; got.WindowID != "@3" || got.PaneID != "%6" {
		t.Errorf("the later surface has window %s pane %s, want @3 %%6", got.WindowID, got.PaneID)
	}
}
