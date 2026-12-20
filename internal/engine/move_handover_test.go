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
}

func newMoveRun(t *testing.T) *moveRun {
	t.Helper()
	eng, bay, file, second := carryOnBay(t, limitLine)
	hasQuota(eng, second, 20, 0)
	r := &moveRun{eng: eng, bay: bay, old: agentSurface(t, eng, bay.ID), file: file, status: "idle", starts: true}
	setSurface(t, eng, bay.ID, r.old.Name, func(s *manifest.Surface) { s.State = "building" })
	main := filepath.Dir(filepath.Dir(filepath.Dir(file)))
	eng.RunningFresh = func() *running.List {
		if r.noList {
			return nil
		}
		return &running.List{Made: listMadeAt.UTC().Format(time.RFC3339), Panes: []running.Pane{{
			Dock: "labs", Bay: bay.ID, Surface: "agent", PaneID: r.old.Tmux.PaneID,
			Agent: &running.Agent{Program: running.Claude, PID: 700, Login: main, Conversation: "conv1", File: file, Status: r.status},
		}}}
	}
	eng.processes = func() ([]occupant.Process, error) {
		procs := []occupant.Process{}
		if exists, _ := eng.Tmux.PaneExists(r.old.Tmux.PaneID); exists {
			procs = claudeIn(t, eng, r.old.Tmux.PaneID, 700, claudeStart)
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
		if shell, err := eng.Tmux.GetPanePID(next.Tmux.PaneID); err == nil {
			procs = append(procs, occupant.Process{PID: shell, PPID: 1, Comm: "zsh"})
			if r.starts {
				procs = append(procs, occupant.Process{PID: 900, PPID: shell, Comm: "codex", Start: claudeStart})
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
		Dock: "labs", Bay: r.bay.ID, Surface: "agent", Agent: "codex",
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
			r.status = "idle"
			for range 2 {
				bay, err := finish(t, r.eng, r.bay.ID)
				if err != nil {
					t.Fatal(err)
				}
				old, next := bay.FindSurfaceByID(r.old.ID), bay.FindSurface("agent")
				if len(*r.kills) != 0 || old == nil || next == nil || *next.Agent != "codex" || old.CarriedOn.LeftOpen != res.LeftOpen {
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
// ends.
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
	if _, err := finish(t, r.eng, r.bay.ID); err != nil || len(*r.kills) != 0 {
		t.Fatalf("finish during the turn: %v, killed %v", err, *r.kills)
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
// the program runs, and undoes the move when it does not.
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
		if len(*r.kills) != 1 || (*r.kills)[0] == r.old.Tmux.PaneID {
			t.Errorf("killed %v, want only the new pane", *r.kills)
		}
		asBefore(t, r.bay, &r.old, "building", after)
	}
}

// A program that has not started yet is left until the time that a move
// waits is over, and a new pane is not closed when the moved session does
// not run any more.
func TestFinishMove_NotStartedYet(t *testing.T) {
	for name, change := range map[string]func(*manifest.Surface, *manifest.Surface){
		"in time":         func(_, next *manifest.Surface) { next.CarriedAt = time.Now().Add(time.Minute).Unix() },
		"session is gone": func(old, next *manifest.Surface) { old.CarriedOn.PID, next.CarriedAt = 701, 1 },
	} {
		r := newMoveRun(t)
		r.starts = false
		r.onWait = func() error { return errors.New("no processes") }
		if _, err := r.move(t, false); err != nil {
			t.Fatal(err)
		}
		r.onWait = nil
		if err := r.eng.withBay("labs", r.bay.ID, func(b *manifest.Bay) error {
			change(b.FindSurface("agent-moving"), b.FindSurface("agent"))
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		after, err := finish(t, r.eng, r.bay.ID)
		if err != nil || len(*r.kills) != 0 || len(after.Surfaces) != len(r.bay.Surfaces)+1 {
			t.Errorf("%s: %v, killed %v, surfaces %+v", name, err, *r.kills, after.Surfaces)
		}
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
	mock := r.eng.Tmux
	r.eng.Tmux = killEnds{mock, r.old.Tmux.PaneID}
	r.stops(t)
	r.eng.Tmux = mock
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
