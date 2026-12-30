package engine

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/occupant"
	"github.com/commonfabric/bay/internal/panes"
	"github.com/commonfabric/bay/internal/running"
	"github.com/commonfabric/bay/internal/tmux"
)

// moveRun is a bay whose agent pane runs a Claude stopped at a usage limit,
// to be moved to Codex.
type moveRun struct {
	eng    *Engine
	bay    *manifest.Bay
	old    manifest.Surface
	file   string // the conversation
	status string // Claude's status
	noList bool   // no list of what runs in each pane can be made
	kills  *[]string
	// onWait runs at each read of the processes once the new pane is
	// recorded.
	onWait func() error
	// starts says whether the new program runs in its pane.
	starts bool
	conv   string // the ID of the conversation that the list names
	// program runs in the old pane, and next in the new one, as nextPID.
	program, next string
	nextPID       int
}

func newMoveRun(t *testing.T) *moveRun {
	t.Helper()
	eng, bay, file, second := carryOnBay(t, limitLine)
	hasQuota(eng, second, 20, 0)
	r := &moveRun{eng: eng, bay: bay, old: agentSurface(t, eng, bay.ID), file: file, status: "idle", starts: true, conv: "conv1", program: "claude", next: "codex", nextPID: 900}
	setSurface(t, eng, bay.ID, r.old.Name, func(s *manifest.Surface) { s.State = "building" })
	main := filepath.Dir(filepath.Dir(filepath.Dir(file)))
	eng.RunningFresh = func() *running.List {
		if r.noList {
			return nil
		}
		return &running.List{Made: listMadeAt.UTC().Format(time.RFC3339), Panes: []running.Pane{{
			Dock: "labs", Bay: bay.ID, Surface: "agent", PaneID: r.old.Tmux.PaneID,
			Agent: &running.Agent{Program: r.program, PID: 700, Login: main, Conversation: r.conv, File: file, Status: r.status},
		}}}
	}
	eng.processes = func() ([]occupant.Process, error) {
		procs := []occupant.Process{}
		if exists, _ := eng.Panes.PaneExists(r.old.Tmux.PaneID); exists {
			procs = claudeIn(t, eng, r.old.Tmux.PaneID, 700, claudeStart)
			procs[1].Comm = r.program
		}
		next := r.now(t).FindSurface("agent")
		if next == nil || next.ID == r.old.ID {
			return procs, nil
		}
		if r.onWait != nil {
			if err := r.onWait(); err != nil {
				return nil, err
			}
		}
		if shell, err := eng.Panes.ProcessOf(next.Tmux.PaneID); err == nil {
			procs = append(procs, occupant.Process{PID: shell, PPID: 1, Comm: "zsh"})
			if r.starts {
				procs = append(procs, occupant.Process{PID: r.nextPID, PPID: shell, Comm: r.next, Start: claudeStart})
			}
		}
		return procs, nil
	}
	r.kills = killed(eng)
	return r
}

func (r *moveRun) now(t *testing.T) *manifest.Bay {
	t.Helper()
	m, err := r.eng.LoadManifest()
	if err != nil {
		t.Fatal(err)
	}
	return m.FindDock("labs").FindBayByID(r.bay.ID)
}

func (r *moveRun) move(t *testing.T, force bool) (*SurfaceMoveResult, error) {
	t.Helper()
	return r.eng.SurfaceMove(SurfaceMoveOptions{
		Dock: "labs", Bay: r.bay.ID, Surface: "agent", Agent: r.next,
		Force: force, DataDir: t.TempDir(), Now: carryOnNow,
	})
}

// stops runs a move whose command ends where the test calls
// runtime.Goexit, as when its process is killed.
func (r *moveRun) stops(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	returned := false
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = r.eng.SurfaceMove(SurfaceMoveOptions{
			Dock: "labs", Bay: r.bay.ID, Surface: "agent", Agent: "codex", DataDir: dir, Now: carryOnNow,
		})
		returned = true
	}()
	<-done
	if returned {
		t.Fatal("the move was to stop part way")
	}
}

// handedOver checks that both panes are open, that the old one is marked as
// moved, and that neither a carry-on nor recovery starts its work again.
func (r *moveRun) handedOver(t *testing.T) {
	t.Helper()
	bay := r.now(t)
	old, next := bay.FindSurfaceByID(r.old.ID), bay.FindSurface("agent")
	if old == nil || next == nil || next.ID == old.ID || old.Name != "agent-moving" || len(*r.kills) != 0 {
		t.Fatalf("surfaces = %+v, killed %v; want both panes", bay.Surfaces, *r.kills)
	}
	if on := old.CarriedOn; on == nil || !on.Moved || on.Surface != next.ID || on.Conversation != "conv1" || on.PID != 700 {
		t.Fatalf("the old pane records %+v", on)
	}
	r.startsNothing(t)

	if panes, err := r.eng.StoppedPanes(carryOnNow); len(panes) != 0 || err != nil {
		t.Errorf("stopped panes = %+v, %v; want none", panes, err)
	}
	did, err := r.eng.CarryOnStopped(carryOnNow, func() error { return nil })
	if err != nil || len(did) != 0 {
		t.Errorf("the automatic carry-on did %+v, %v", did, err)
	}
	if _, err := r.eng.SurfaceCarryOn(CarryOnOptions{Dock: "labs", Bay: r.bay.ID, Surface: old.Name, Force: true, Now: carryOnNow}); err == nil {
		t.Error("the moved pane was carried on")
	}
	if after := r.now(t); len(after.Surfaces) != len(bay.Surfaces) {
		t.Errorf("surfaces = %+v", after.Surfaces)
	}
}

// startsNothing checks that recovery starts nothing in the old pane, and
// does not resume the old conversation in the new one.
func (r *moveRun) startsNothing(t *testing.T) {
	t.Helper()
	m, err := r.eng.LoadManifest()
	if err != nil {
		t.Fatal(err)
	}
	bay := m.FindDock("labs").FindBayByID(r.bay.ID)
	r.eng.RecoverFrom = r.eng.RunningFresh()
	if r.eng.RecoverFrom == nil {
		t.Fatal("no list")
	}
	for i := range bay.Surfaces {
		s := &bay.Surfaces[i]
		start, err := r.eng.startOf("labs", bay, s, s.Tmux.PaneID, bay.Path, m, func(string) {})
		if err != nil {
			t.Fatal(err)
		}
		if start != nil && (s.ID == r.old.ID || start.Program != "codex") {
			t.Errorf("recovery starts %+v in %s", start, s.Name)
		}
	}
}

// ended checks that the old pane is closed and the new one has its place.
func (r *moveRun) ended(t *testing.T) {
	t.Helper()
	bay := r.now(t)
	s := bay.FindSurface("agent")
	if len(bay.Surfaces) != len(r.bay.Surfaces) || s == nil || *s.Agent != "codex" || s.State != "building" || s.Tmux.SplitFrom != r.old.Tmux.SplitFrom {
		t.Fatalf("surfaces = %+v, want only the new pane", bay.Surfaces)
	}
	if want := []string{r.old.Tmux.PaneID}; !slices.Equal(*r.kills, want) {
		t.Errorf("killed %v, want %v", *r.kills, want)
	}
	if len(bay.Left) != 1 || bay.Left[0].ID != "conv1" {
		t.Errorf("the bay keeps %+v, want the conversation", bay.Left)
	}
}

// A session that begins to work, that goes on and is idle again, or that is
// another process, after its work was handed over is not closed, then or
// later, and the record says why.
func TestSurfaceMove_LeavesSessionThatWentOn(t *testing.T) {
	for name, c := range map[string]struct {
		change func(*testing.T, *moveRun)
		want   string
	}{
		"busy": {func(_ *testing.T, r *moveRun) { r.status = "busy" }, "began to work"},
		"answered": {func(t *testing.T, r *moveRun) { appendTo(t, r.file, answerLine) },
			"conversation changed"},
		"waits for an answer": {func(t *testing.T, r *moveRun) {
			r.status = "waiting"
			// The limit notice is not the last line any more.
			if err := os.WriteFile(r.file, []byte(answerLine+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}, "waits for an answer"},
		"cleared": {func(_ *testing.T, r *moveRun) { r.conv = "conv2" }, "conversation that was moved"},
		"no digest": {func(t *testing.T, r *moveRun) {
			setSurface(t, r.eng, r.bay.ID, "agent-moving", func(s *manifest.Surface) { s.CarriedOn.SHA256 = "" })
		}, "could not be read"},
		"another process": {func(t *testing.T, r *moveRun) {
			setSurface(t, r.eng, r.bay.ID, "agent-moving", func(s *manifest.Surface) { s.CarriedOn.PID = 701 })
		}, "not the session that was moved"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newMoveRun(t)
			changed := false
			r.onWait = func() error {
				if !changed {
					changed = true
					c.change(t, r)
				}
				return nil
			}
			res, err := r.move(t, false)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(res.LeftOpen, c.want) || res.CloseErr != nil || res.Earlier != "agent-moving" {
				t.Errorf("result = %+v, want left open: %s", res, c.want)
			}
			r.status, r.conv = "idle", "conv1"
			for range 2 {
				bay, err := finish(t, r.eng, r.bay.ID)
				if err != nil {
					t.Fatal(err)
				}
				old, next := bay.FindSurfaceByID(r.old.ID), bay.FindSurface("agent")
				if len(*r.kills) != 0 || old == nil || next == nil || next.ID == old.ID || old.CarriedOn.LeftOpen != res.LeftOpen {
					t.Fatalf("killed %v, surfaces %+v; want both panes", *r.kills, bay.Surfaces)
				}
			}
		})
	}
}

// When what runs in the panes cannot be read before the old pane is closed,
// the pane stays open, and the monitor closes it once it can be read.
func TestSurfaceMove_UnreadSessionClosesLater(t *testing.T) {
	r := newMoveRun(t)
	r.onWait = func() error { r.noList = true; return nil }
	res, err := r.move(t, false)
	if err != nil {
		t.Fatal(err)
	}
	if res.CloseErr == nil || res.LeftOpen != "" {
		t.Errorf("result = %+v, want an old pane to close later", res)
	}
	if _, err := finish(t, r.eng, r.bay.ID); err == nil {
		t.Error("the monitor does not say that it cannot read the session")
	}
	r.onWait, r.noList = nil, false
	r.handedOver(t)
	if _, err := finish(t, r.eng, r.bay.ID); err != nil {
		t.Fatal(err)
	}
	r.ended(t)
}

// A session moved with force in the middle of a turn is closed when the turn
// ends, and not while Claude waits for an answer.
func TestSurfaceMove_ForceWaitsForTurn(t *testing.T) {
	r := newMoveRun(t)
	r.status = "busy"
	res, err := r.move(t, true)
	if err != nil {
		t.Fatal(err)
	}
	if !errors.Is(res.CloseErr, errStillWorks) {
		t.Errorf("result = %+v, want a session that still works", res)
	}
	r.handedOver(t)
	for _, status := range []string{"busy", "shell", "waiting"} {
		r.status = status
		if r.status == "waiting" {
			// The limit notice is not the last line any more.
			if err := os.WriteFile(r.file, []byte(answerLine+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := finish(t, r.eng, r.bay.ID); err != nil || len(*r.kills) != 0 {
			t.Fatalf("finish while the status is %s: %v, killed %v", status, err, *r.kills)
		}
	}
	appendTo(t, r.file, answerLine)
	r.status = "idle"
	if _, err := finish(t, r.eng, r.bay.ID); err != nil {
		t.Fatal(err)
	}
	r.ended(t)
}

// Where the start of the new program cannot be confirmed, the monitor ends
// the move when the processes can be read again: it closes the old pane when
// the program runs. When it does not, it can have run and ended, so both
// panes stay, and the record says why.
func TestSurfaceMove_UnknownStartIsFinished(t *testing.T) {
	for _, starts := range []bool{true, false} {
		r := newMoveRun(t)
		r.starts = starts
		unread := errors.New("no processes")
		r.onWait = func() error { return unread }
		res, err := r.move(t, false)
		if err != nil || !errors.Is(res.StartErr, unread) {
			t.Fatalf("move = %+v, %v; want an unknown start", res, err)
		}
		r.onWait = nil
		r.handedOver(t)
		// The time that a move waits is over.
		setSurface(t, r.eng, r.bay.ID, "agent", func(s *manifest.Surface) { s.CarriedAt = 1 })
		after, err := finish(t, r.eng, r.bay.ID)
		if err != nil {
			t.Fatal(err)
		}
		if starts {
			r.ended(t)
			continue
		}
		old := after.FindSurfaceByID(r.old.ID)
		if len(*r.kills) != 0 || old == nil || after.FindSurface("agent") == nil || !strings.Contains(old.CarriedOn.LeftOpen, "no codex runs in the pane") {
			t.Errorf("killed %v, surfaces %+v; want both panes and the reason", *r.kills, after.Surfaces)
		}
	}
}

// A program that has not started yet is left until the time that a move
// waits is over, and the move ends when it starts.
func TestFinishMove_NotStartedYet(t *testing.T) {
	r := newMoveRun(t)
	r.starts = false
	r.onWait = func() error { return errors.New("no processes") }
	if _, err := r.move(t, false); err != nil {
		t.Fatal(err)
	}
	r.onWait = nil
	setSurface(t, r.eng, r.bay.ID, "agent", func(s *manifest.Surface) { s.CarriedAt = time.Now().Add(time.Minute).Unix() })
	after, err := finish(t, r.eng, r.bay.ID)
	if old := after.FindSurfaceByID(r.old.ID); err != nil || len(*r.kills) != 0 || old == nil || old.CarriedOn.LeftOpen != "" {
		t.Fatalf("%v, killed %v, surfaces %+v; want a move under way", err, *r.kills, after.Surfaces)
	}
	r.starts = true
	if _, err := finish(t, r.eng, r.bay.ID); err != nil {
		t.Fatal(err)
	}
	r.ended(t)
}

// A new agent that ran and then quit keeps its pane, although the old one
// waits for its turn to end.
func TestFinishMove_AgentQuitLater(t *testing.T) {
	r := newMoveRun(t)
	r.status = "busy"
	if _, err := r.move(t, true); err != nil {
		t.Fatal(err)
	}
	r.starts = false
	setSurface(t, r.eng, r.bay.ID, "agent", func(s *manifest.Surface) { s.CarriedAt = 1 })
	for range 2 {
		if after, err := finish(t, r.eng, r.bay.ID); err != nil || len(*r.kills) != 0 || after.FindSurface("agent") == nil || after.FindSurface("agent-moving") == nil {
			t.Fatalf("%v, killed %v, surfaces %+v; want both panes", err, *r.kills, after.Surfaces)
		}
	}
}

// An agent that starts again as another process while the command waits
// keeps its pane.
func TestSurfaceMove_AgentStartsAgain(t *testing.T) {
	r := newMoveRun(t)
	r.eng.carryWait.settle = 50 * time.Millisecond
	reads := 0
	r.onWait = func() error {
		if reads++; reads == 3 {
			r.nextPID++
		}
		return nil
	}
	res, err := r.move(t, false)
	if err != nil || res.StartErr == nil {
		t.Fatalf("move = %+v, %v; want a start that is not confirmed", res, err)
	}
	r.handedOver(t)
	if _, err := finish(t, r.eng, r.bay.ID); err != nil {
		t.Fatal(err)
	}
	r.ended(t)
}

// Bay cannot tell whether Codex or Antigravity is idle, so their pane stays
// open after a move, whatever its mark, its window's bell and its
// conversation's file say.
func TestSurfaceMove_OtherPrograms(t *testing.T) {
	for name, c := range map[string]struct {
		program, agent string
		force          bool
		marked         bool             // the pane has the mark of an ended turn
		onWait         func(r *moveRun) // what happens before the new program runs
	}{
		"codex that looks idle":            {"codex", "codex", false, true, nil},
		"codex with a mark of an old turn": {"codex", "codex", true, true, nil},
		"codex in a new conversation":      {"codex", "codex", true, true, func(r *moveRun) { r.conv = "conv2" }},
		"codex in a turn beside a bell": {"codex", "codex", true, false, func(r *moveRun) {
			_ = r.eng.Panes.SetMarker(panes.OnTab(r.old.Tmux.WindowID), "@bay-bell", "1")
		}},
		"agy that looks idle": {"agy", "antigravity", true, true, nil},
	} {
		t.Run(name, func(t *testing.T) {
			r := newMoveRun(t)
			hasQuota(r.eng, filepath.Dir(filepath.Dir(filepath.Dir(r.file))), 95, 0)
			r.program, r.next, r.status = c.program, "claude", ""
			setSurface(t, r.eng, r.bay.ID, "agent", func(s *manifest.Surface) { s.Agent, s.Account = &c.agent, "" })
			if c.marked {
				if err := r.eng.Panes.SetMarker(panes.OnPane(r.old.Tmux.PaneID), "@bay-waiting", "1"); err != nil {
					t.Fatal(err)
				}
			}
			r.onWait = func() error {
				if c.onWait != nil {
					c.onWait(r)
				}
				return nil
			}
			res, err := r.move(t, c.force)
			if err != nil {
				t.Fatal(err)
			}
			want := "bay cannot tell whether " + c.agent + " is idle"
			after, err := finish(t, r.eng, r.bay.ID)
			if err != nil {
				t.Fatal(err)
			}
			old := after.FindSurfaceByID(r.old.ID)
			if len(*r.kills) != 0 || old == nil || !strings.Contains(res.LeftOpen, want) || old.CarriedOn.LeftOpen != res.LeftOpen {
				t.Fatalf("result = %+v, killed %v, surfaces %+v; want the old pane open", res, *r.kills, after.Surfaces)
			}
			// The error for the new pane names what a person can do.
			_, err = r.move(t, true)
			if err == nil || !strings.Contains(err.Error(), `close "agent-moving" first`) || strings.Contains(err.Error(), "wait for") {
				t.Errorf("move of the new pane: %v", err)
			}
		})
	}
}

// An old pane that closed by itself is removed from the record, whatever
// program ran in it.
func TestSurfaceMove_OldPaneGone(t *testing.T) {
	for _, program := range []string{"claude", "codex"} {
		r := newMoveRun(t)
		if program == "codex" {
			r.program, r.next, r.status = program, "claude", ""
			setSurface(t, r.eng, r.bay.ID, "agent", func(s *manifest.Surface) { s.Agent, s.Account = &program, "" })
		}
		r.onWait = func() error {
			_ = r.eng.Panes.ClosePane(r.old.Tmux.PaneID)
			return nil
		}
		res, err := r.move(t, true)
		if err != nil || res.LeftOpen != "" || res.CloseErr != nil {
			t.Fatalf("%s: move = %+v, %v", program, res, err)
		}
		if bay := r.now(t); len(bay.Surfaces) != len(r.bay.Surfaces) || bay.FindSurfaceByID(r.old.ID) != nil {
			t.Errorf("%s: surfaces = %+v, want only the new pane", program, bay.Surfaces)
		}
	}
}

// The shell that recovery leaves in an old pane does not keep the new pane
// from being moved again, and an agent there does. The old pane then waits
// for the pane that has the work now.
func TestSurfaceMove_PastEmptyPane(t *testing.T) {
	for _, empty := range []bool{true, false} {
		r := newMoveRun(t)
		r.status = "busy"
		if _, err := r.move(t, true); err != nil {
			t.Fatal(err)
		}
		second := r.now(t).FindSurface("agent")
		r.next = "claude"
		read := r.eng.processes
		r.eng.processes = func() ([]occupant.Process, error) {
			procs, err := read()
			procs = slices.DeleteFunc(procs, func(p occupant.Process) bool { return empty && p.PID == 700 })
			if third := r.now(t).FindSurface("agent"); err == nil && third.ID != second.ID {
				procs = append(procs, claudeIn(t, r.eng, second.Tmux.PaneID, 901, claudeStart)...)
			}
			return procs, err
		}
		_, err := r.move(t, true)
		bay := r.now(t)
		old := bay.FindSurfaceByID(r.old.ID)
		if !empty {
			if err == nil || !strings.Contains(err.Error(), "part of a move") || len(bay.Surfaces) != len(r.bay.Surfaces)+1 {
				t.Errorf("a move beside a session that runs: %v", err)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		third := bay.FindSurface("agent")
		if third.ID == second.ID || old == nil || old.CarriedOn.Surface != third.ID {
			t.Errorf("surfaces = %+v, want the first pane to wait for the third", bay.Surfaces)
		}
	}
}

// When the pane that has the work last is closed, the name goes back to the
// pane that had the work before it, and not to the first one.
func TestFinishMove_ChainGivesNameToLast(t *testing.T) {
	r := newMoveRun(t)
	r.status = "busy"
	if _, err := r.move(t, true); err != nil {
		t.Fatal(err)
	}
	var second int
	if err := r.eng.withBay("labs", r.bay.ID, func(b *manifest.Bay) error {
		s := b.FindSurface("agent")
		second = s.ID
		third := *s
		s.Name = "agent-stopped"
		id, err := b.AddSurface(third)
		s = b.FindSurfaceByID(second)
		repoint(b, second, id)
		s.CarriedOn = &manifest.CarriedOn{Conversation: "c", Surface: id, Name: "agent"}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	// The third pane's program does not run, and then the pane is gone.
	r.starts = false
	if _, err := finish(t, r.eng, r.bay.ID); err != nil {
		t.Fatal(err)
	}
	if bay := r.now(t); bay.FindSurface("agent") == nil || bay.FindSurfaceByID(second).Name != "agent-stopped" || len(*r.kills) != 0 {
		t.Fatalf("surfaces = %+v, killed %v", bay.Surfaces, *r.kills)
	}
	closeSurface(t, r.eng, r.bay.ID, "agent")
	bay, err := finish(t, r.eng, r.bay.ID)
	if err != nil {
		t.Fatal(err)
	}
	if s := bay.FindSurface("agent"); s == nil || s.ID != second {
		t.Errorf("surfaces = %+v, want the name at the second pane", bay.Surfaces)
	}
}

// Bay can end while it waits for the new program. The record then already
// has the hand-over, and the monitor ends the move.
func TestSurfaceMove_CommandDiesInWait(t *testing.T) {
	r := newMoveRun(t)
	r.onWait = func() error { runtime.Goexit(); return nil }
	r.stops(t)
	r.onWait = nil
	r.handedOver(t)
	if _, err := finish(t, r.eng, r.bay.ID); err != nil {
		t.Fatal(err)
	}
	r.ended(t)
}

// killEnds ends the command that closes the pane, as when the command runs
// in it.
type killEnds struct {
	tmux.Interface
	pane string
}

func (k killEnds) KillPaneOf(o tmux.Owner, windowID, paneID string) (bool, error) {
	ok, err := k.Interface.KillPaneOf(o, windowID, paneID)
	if paneID == k.pane {
		runtime.Goexit()
	}
	return ok, err
}

// A command that runs in the pane it moves ends with that pane, before it
// removes the pane's record.
func TestSurfaceMove_InItsOwnPane(t *testing.T) {
	r := newMoveRun(t)
	mock := r.eng.Panes
	r.eng.Panes = panes.Tmux(killEnds{tmuxOf(r.eng), r.old.Tmux.PaneID})
	r.stops(t)
	r.eng.Panes = mock
	if old := r.now(t).FindSurfaceByID(r.old.ID); old == nil || old.CarriedOn == nil {
		t.Fatalf("the old pane records %+v, want the hand-over", old)
	}
	r.startsNothing(t)
	if _, err := finish(t, r.eng, r.bay.ID); err != nil {
		t.Fatal(err)
	}
	r.ended(t)
}

// The monitor leaves a move alone while its command runs.
func TestFinishMove_LeavesRunningMove(t *testing.T) {
	r := newMoveRun(t)
	checked := false
	r.onWait = func() error {
		if !checked {
			checked = true
			if err := r.eng.FinishCarryOns(); err != nil {
				t.Error(err)
			}
			if len(*r.kills) != 0 {
				t.Errorf("the monitor closed %v during the move", *r.kills)
			}
		}
		return nil
	}
	if res, err := r.move(t, false); err != nil || res.CloseErr != nil || res.LeftOpen != "" || !checked {
		t.Fatalf("move = %+v, %v", res, err)
	}
	r.ended(t)
}

// Moves that are under way do not count as carried-on sessions that wait for
// an answer.
func TestWaitingCarryOns_LeavesOutMoves(t *testing.T) {
	r := newMoveRun(t)
	r.onWait = func() error { return errors.New("no processes") }
	if _, err := r.move(t, false); err != nil {
		t.Fatal(err)
	}
	m, err := r.eng.LoadManifest()
	if err != nil {
		t.Fatal(err)
	}
	if waiting := waitingCarryOns(m); len(waiting) != 0 {
		t.Errorf("waiting = %v, want none", waiting)
	}
	if _, err := os.Stat(r.file); err != nil {
		t.Error(err)
	}
}

// A session that goes on while the move is prepared, so that the handoff
// lacks its last turn, is not moved.
func TestSurfaceMove_RefusesSessionThatWentOnBefore(t *testing.T) {
	r := newMoveRun(t)
	if err := os.WriteFile(r.file, []byte(answerLine+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	main := filepath.Dir(filepath.Dir(filepath.Dir(r.file)))
	hasQuota(r.eng, main, 95, 0)
	r.eng.Logins = &hookLogins{inner: r.eng.Logins.(*readingLogins), fn: func() { appendTo(t, r.file, answerLine) }}
	if _, err := r.move(t, false); err == nil || !strings.Contains(err.Error(), "went on while the move was prepared") {
		t.Errorf("move = %v, want a refusal", err)
	}
	if bay := r.now(t); len(bay.Surfaces) != len(r.bay.Surfaces) || len(*r.kills) != 0 {
		t.Errorf("surfaces = %+v, killed %v", bay.Surfaces, *r.kills)
	}
}
