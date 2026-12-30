package engine

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/running"
)

func TestStopAgent(t *testing.T) {
	eng, _ := accountEngine(t)
	if _, err := eng.BayNew(BayNewOptions{Dock: "labs", Agent: "claude"}); err != nil {
		t.Fatal(err)
	}
	m, err := eng.LoadManifest()
	if err != nil {
		t.Fatal(err)
	}
	bayID := m.FindDock("labs").Bays[0].ID
	if m.FindDock("labs").Bays[0].Type == "home" {
		bayID = m.FindDock("labs").Bays[1].ID
	}
	s := agentSurface(t, eng, bayID)
	surface := func() manifest.Surface {
		t.Helper()
		_, _, _, got, err := eng.surfaceByID("labs", bayID, s.ID)
		if err != nil || got == nil {
			t.Fatalf("surface: %v, %v", got, err)
		}
		return *got
	}

	lead := func() *manifest.StoppedLead {
		t.Helper()
		m, err := eng.LoadManifest()
		if err != nil {
			t.Fatal(err)
		}
		return m.FindDock("labs").FindBayByID(bayID).StoppedLead
	}

	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	stop := func(pane string, check func() error) error {
		return eng.StopAgent(StopAgentOptions{Dock: "labs", Bay: bayID, Surface: s.ID, Pane: pane, Note: "the lead's note",
			Conversation: &manifest.Conversation{Program: "claude", ID: "c1"}, TurnEnd: now.Add(-time.Hour), Now: now, Check: check})
	}
	isAgent := func(what string) {
		t.Helper()
		if got := surface(); got.Type != manifest.SurfaceTypeAgent || got.Agent == nil || *got.Agent != "claude" || lead() != nil || got.Tmux.PaneID != s.Tmux.PaneID || got.Name != s.Name || got.Account != s.Account {
			t.Errorf("%s: the surface is %+v", what, got)
		}
	}

	if err := stop("%999", nil); err == nil {
		t.Error("another pane was accepted")
	}
	isAgent("another pane")

	mock := mockOf(eng)
	changed := errors.New("changed")
	from := len(mock.Calls)
	if err := stop(s.Tmux.PaneID, func() error { return changed }); !errors.Is(err, changed) {
		t.Errorf("a check that failed: %v", err)
	}
	isAgent("a check that failed")
	for _, c := range mock.Calls[from:] {
		if c.Method == "RespawnPane" {
			t.Error("the agent was ended although the check failed")
		}
	}

	mock.RespawnPaneErr = errors.New("no")
	if err := stop(s.Tmux.PaneID, nil); err == nil {
		t.Error("a restart that failed was not reported")
	}
	isAgent("a failed restart")

	mock.RespawnPaneErr = nil
	respawned := func(from int) string {
		t.Helper()
		command := ""
		for _, c := range mock.Calls[from:] {
			switch c.Method {
			case "RespawnPane":
				if c.Args[0] == s.Tmux.PaneID {
					command = c.Args[2]
				}
			case "SplitWindow", "NewWindow", "KillPane", "KillPaneOf", "KillWindow", "KillWindowOf":
				t.Errorf("%s was called", c.Method)
			}
		}
		return command
	}
	from = len(mock.Calls)
	if err := stop(s.Tmux.PaneID, nil); err != nil {
		t.Fatal(err)
	}
	if got := respawned(from); !strings.Contains(got, "exec ") || strings.Contains(got, "claude") {
		t.Errorf("the pane was restarted with %q", got)
	}
	st := surface()
	if st.Type != manifest.SurfaceTypeShell || st.Agent != nil || lead() == nil || lead().Agent != "claude" || lead().Conversation.ID != "c1" || lead().At != now.Unix() || lead().Surface != s.ID {
		t.Fatalf("the surface is %+v, the stopped lead %+v", st, lead())
	}
	if err := stop(s.Tmux.PaneID, nil); err == nil {
		t.Error("a shell was stopped as an agent")
	}

	// A list from before the stop names the agent that was ended.
	list := func(made time.Time) *running.List {
		return &running.List{Made: made.Format(time.RFC3339), Panes: []running.Pane{{Dock: "labs", Bay: bayID, Surface: s.Name,
			Agent: &running.Agent{Program: "claude", Conversation: "c1"}}}}
	}
	eng.RecoverFrom = nil
	stopped := &manifest.Bay{ID: bayID, Surfaces: []manifest.Surface{st}, StoppedLead: lead()}
	stopped.Surfaces[0].Conversation = &manifest.Conversation{Program: "claude", ID: "c1"}
	if got := eng.targetOf("labs", stopped, &stopped.Surfaces[0], func(string) {}); got != nil {
		t.Errorf("with no list: resumes %+v", got)
	}
	for made, want := range map[time.Time]bool{now.Add(-time.Minute): false, now: false, now.Add(time.Minute): true} {
		eng.RecoverFrom = list(made)
		bay := &manifest.Bay{ID: bayID, Surfaces: []manifest.Surface{st}, StoppedLead: lead()}
		got := eng.targetOf("labs", bay, &bay.Surfaces[0], func(string) {})
		if (got != nil) != want {
			t.Errorf("a list made %s after the stop: resumes %+v", made.Sub(now), got)
		}
	}

	mock.RespawnPaneErr = errors.New("no")
	if err := eng.StartStopped("labs", bayID, "go on", true); err == nil || surface().Type != manifest.SurfaceTypeShell || lead() == nil || lead().Tries != 1 {
		t.Errorf("a start that failed: %v, %+v, %+v", err, surface(), lead())
	}
	mock.RespawnPaneErr = nil
	from = len(mock.Calls)
	if err := eng.StartStopped("labs", bayID, "go on", true); err != nil {
		t.Fatal(err)
	}
	if got := respawned(from); !strings.Contains(got, "--resume") || !strings.Contains(got, "c1") || !strings.Contains(got, "go on") {
		t.Errorf("started with %q", got)
	}
	if got := lead(); got == nil || got.Tries != 2 || surface().Type != manifest.SurfaceTypeAgent {
		t.Errorf("before the agent was seen to run: %+v, %+v", got, surface())
	}
	if err := eng.LeadRuns("labs", bayID, false); err != nil {
		t.Fatal(err)
	}
	isAgent("started again")
	if err := eng.StartStopped("labs", bayID, "go on", true); err == nil {
		t.Error("an agent that runs was started again")
	}

	if err := stop(s.Tmux.PaneID, nil); err != nil {
		t.Fatal(err)
	}
	from = len(mock.Calls)
	if err := eng.StartStopped("labs", bayID, "go on", false); err != nil || strings.Contains(respawned(from), "--resume") {
		t.Errorf("a new conversation: %v, %q", err, respawned(from))
	}
	if err := eng.LeadRuns("labs", bayID, false); err != nil {
		t.Fatal(err)
	}

	if err := stop(s.Tmux.PaneID, nil); err != nil {
		t.Fatal(err)
	}
	if err := eng.LeadRuns("labs", bayID, true); err != nil {
		t.Fatal(err)
	}
	isAgent("an agent that was not ended")
	if err := stop(s.Tmux.PaneID, nil); err != nil {
		t.Fatal(err)
	}
	if err := eng.LeavePane("labs", bayID); err != nil {
		t.Fatal(err)
	}
	if got := surface(); got.Name != "shell" || got.Type != manifest.SurfaceTypeShell || lead() == nil || lead().Surface != 0 {
		t.Errorf("a shell that a person uses: %+v", got)
	}

	// The bay outlives its panes until its lead runs or it leads nothing.
	if err := eng.LeadStartsIn("labs", bayID, s.ID); err != nil || lead().Surface != s.ID {
		t.Errorf("started in another pane: %v, %+v", err, lead())
	}
	theBay := func(change func(*manifest.Dock, *manifest.Bay)) (closeAt int64) {
		t.Helper()
		if err := eng.withDock("labs", func(m *manifest.Manifest) error {
			b := m.FindDock("labs").FindBayByID(bayID)
			change(m.FindDock("labs"), b)
			closeAt = b.PendingCloseAt
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		return closeAt
	}
	if at := theBay(func(d *manifest.Dock, b *manifest.Bay) {
		removeGoneSurfaces(d, b, map[string]bool{s.Tmux.PaneID: true}, true)
		if len(b.Surfaces) != 0 {
			t.Errorf("the bay has %+v", b.Surfaces)
		}
	}); at != 0 {
		t.Error("a bay with a stopped lead is to be closed")
	}
	if err := eng.LeadRuns("labs", bayID, false); err != nil {
		t.Fatal(err)
	}
	if at := theBay(func(*manifest.Dock, *manifest.Bay) {}); at == 0 {
		t.Error("an empty bay without a stopped lead is not to be closed")
	}
}
