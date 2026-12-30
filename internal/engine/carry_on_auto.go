package engine

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/running"
	"github.com/commonfabric/bay/internal/transcript"
)

// carryOnWithin is how old a usage-limit notice can be for bay to carry its
// conversation on without being asked.
const carryOnWithin = 24 * time.Hour

// maxWaitingCarryOns is how many hand-overs can wait for a person's answer
// before bay begins no more by itself. Each one holds a Claude process and
// a copy of a conversation.
const maxWaitingCarryOns = 4

// errCarryOnsWait means that maxWaitingCarryOns hand-overs wait for an
// answer.
var errCarryOnsWait = fmt.Errorf("%d carried-on sessions wait for an answer already", maxWaitingCarryOns)

// ItemWork is what the docket item of a bay means for carrying the bay's
// sessions on without being asked.
type ItemWork struct {
	// Front puts the item's sessions before others.
	Front bool
	// Rests says why the item's sessions are left alone, such as "its item
	// is paused". Empty when they are not.
	Rests string
	// Problem is why the item cannot be read. Its sessions are then left
	// alone.
	Problem error
}

// StoppedPane is a Claude pane that bay can carry on without being asked.
type StoppedPane struct {
	Dock, Bay, Surface string
	// Limit is the kind of the usage limit it stopped at, such as "weekly".
	Limit string
	// Notice is when Claude wrote that it hit the limit.
	Notice time.Time

	id    int
	login string
	front bool
}

// AutoCarryOn is what CarryOnStopped did with one pane.
type AutoCarryOn struct {
	StoppedPane
	Result *CarryOnResult
	Err    error
	// Began is true when a new pane was opened, whether or not Claude
	// started in it. Bay does not carry the pane on by itself again for the
	// same notice.
	Began bool
}

// StoppedPanes returns the panes that CarryOnStopped would carry on, by the
// newest saved list of what runs in each pane. It is empty when the config
// turns that off or names no second Claude login. The error says why panes
// that are stopped are missing from the result: maxWaitingCarryOns
// hand-overs wait for an answer, or a docket item cannot be read.
func (e *Engine) StoppedPanes(now time.Time) ([]StoppedPane, error) {
	if e.Running == nil || !e.carriesOnByItself() {
		return nil, nil
	}
	m, err := e.LoadManifest()
	if err != nil {
		return nil, err
	}
	panes, err := e.stoppedPanes(m, e.Running(), now)
	if waiting := waitingCarryOns(m); len(panes) > 0 && len(waiting) >= maxWaitingCarryOns {
		return nil, errors.Join(err, fmt.Errorf("%w, so no more are carried on: %s", errCarryOnsWait, strings.Join(waiting, ", ")))
	}
	return panes, err
}

func (e *Engine) carriesOnByItself() bool {
	return e.Config.CarryOn.EffectiveAutomatic() && len(LoginCandidates(e.Config, "claude")) > 1
}

// itemWork is ItemWork, or a function that holds nothing back.
func (e *Engine) itemWork() (func(string) ItemWork, error) {
	if e.ItemWork == nil {
		return func(string) ItemWork { return ItemWork{} }, nil
	}
	return e.ItemWork()
}

// waitingCarryOns names the panes, as dock/bay:pane, in which Claude asks
// whether to go on with a conversation from another login.
func waitingCarryOns(m *manifest.Manifest) []string {
	var waiting []string
	for i := range m.Docks {
		for j := range m.Docks[i].Bays {
			bay := &m.Docks[i].Bays[j]
			for k := range bay.Surfaces {
				s := &bay.Surfaces[k]
				if next := bay.CarriedOnIn(s); next != nil && !s.CarriedOn.Moved && s.CarriedOn.LeftOpen == "" {
					waiting = append(waiting, m.Docks[i].Name+"/"+bay.ID+":"+next.Name)
				}
			}
		}
	}
	slices.Sort(waiting)
	return slices.Compact(waiting)
}

// leftAlone says why bay does not carry on, without being asked, the
// conversation of the Claude a in the pane s of bay, which is stopped at
// limit. It is empty when bay does.
func leftAlone(bay *manifest.Bay, s *manifest.Surface, a *running.Agent, limit *transcript.Limit, items func(string) ItemWork, now time.Time) string {
	state, _ := bay.WorkState()
	switch {
	case beingClosed(bay) || bay.PendingCloseAt != 0:
		return "its bay is closing"
	case state == "done" || s.State == "done":
		return "its work is done"
	case bay.CarriedOnIn(s) != nil:
		return "it goes on in another pane"
	case limit == nil || limit.At.IsZero():
		return "it is not stopped at a usage limit"
	case now.Sub(limit.At) > carryOnWithin:
		return "it stopped too long ago"
	case limit.At.Unix() == s.CarriedLimit:
		return "it was carried on for this limit before"
	case a.Status == "busy" || a.Status == "shell":
		return "it has work in the background"
	case bay.Item != "":
		return items(bay.Item).Rests
	}
	return ""
}

// stoppedPanes returns the Claude panes that list shows to be stopped at a
// usage limit, without those that leftAlone names a reason for. The panes
// of front items come first, and of two that are alike the one that stopped
// first. An error that comes with panes says which items cannot be read.
func (e *Engine) stoppedPanes(m *manifest.Manifest, list *running.List, now time.Time) ([]StoppedPane, error) {
	var stopped []StoppedPane
	problems := map[string]error{} // by item
	items := func(string) ItemWork { return ItemWork{} }
	read := false
	for i := range m.Docks {
		dock := &m.Docks[i]
		for j := range dock.Bays {
			bay := &dock.Bays[j]
			for k := range bay.Surfaces {
				s := &bay.Surfaces[k]
				if s.Type != manifest.SurfaceTypeAgent || s.Agent == nil || e.Config.AgentProgram(*s.Agent) != "claude" {
					continue
				}
				a := paneClaude(list, dock.Name, bay, s)
				limit := limitOf(a, s, now)
				if limit == nil {
					continue
				}
				if !read {
					var err error
					if items, err = e.itemWork(); err != nil {
						return nil, err
					}
					read = true
				}
				if leftAlone(bay, s, a, limit, items, now) != "" {
					if bay.Item != "" {
						if err := items(bay.Item).Problem; err != nil {
							problems[bay.Item] = fmt.Errorf("the sessions of %s are not carried on: %w", bay.Item, err)
						}
					}
					continue
				}
				stopped = append(stopped, StoppedPane{
					Dock: dock.Name, Bay: bay.ID, Surface: s.Name, Limit: limit.Kind, Notice: limit.At,
					id: s.ID, login: a.Login, front: bay.Item != "" && items(bay.Item).Front,
				})
			}
		}
	}
	slices.SortStableFunc(stopped, func(a, b StoppedPane) int {
		if a.front != b.front {
			if a.front {
				return -1
			}
			return 1
		}
		return a.Notice.Compare(b.Notice)
	})
	var errs []error
	for _, item := range slices.Sorted(maps.Keys(problems)) {
		errs = append(errs, problems[item])
	}
	return stopped, errors.Join(errs...)
}

// CarryOnStopped carries on each Claude pane that is stopped at a usage
// limit, one after another, as SurfaceCarryOn does, and moves nobody to the
// new panes. It calls gate before each one, and stops at the error of gate,
// and when maxWaitingCarryOns hand-overs wait for an answer. A pane that
// cannot be carried on now, such as when no login has quota to spare, is
// left for a later call. It also stops when bay's record cannot be saved.
func (e *Engine) CarryOnStopped(now time.Time, gate func() error) ([]AutoCarryOn, error) {
	if !e.carriesOnByItself() {
		return nil, nil
	}
	m, err := e.LoadManifest()
	if err != nil {
		return nil, err
	}
	list := e.freshRunning()
	if list == nil {
		return nil, fmt.Errorf("bay cannot make a list of what runs in each pane now")
	}
	panes, problem := e.stoppedPanes(m, list, now)
	began := time.Now()
	var done []AutoCarryOn
	noLogin := map[string]bool{} // the logins whose conversations no other login can take now
	for _, p := range panes {
		if noLogin[p.login] {
			continue
		}
		if m, err := e.LoadManifest(); err != nil {
			return done, errors.Join(problem, err)
		} else if len(waitingCarryOns(m)) >= maxWaitingCarryOns {
			break
		}
		if err := gate(); err != nil {
			return done, errors.Join(problem, err)
		}
		a := AutoCarryOn{StoppedPane: p}
		a.Result, a.Err = e.SurfaceCarryOn(CarryOnOptions{
			Dock: p.Dock, Bay: p.Bay, Surface: p.Surface, Now: now.Add(time.Since(began)), automatic: true,
		})
		if errors.Is(a.Err, errCarryOnsWait) {
			break
		}
		noLogin[p.login] = errors.Is(a.Err, errNoLogin)
		a.Began = a.Err == nil
		if a.Err != nil {
			if _, _, _, s, err := e.surfaceByID(p.Dock, p.Bay, p.id); err == nil && s != nil {
				a.Began = s.CarriedLimit == p.Notice.Unix()
			}
		}
		done = append(done, a)
		if errors.Is(a.Err, errNotSaved) {
			break
		}
	}
	return done, problem
}
