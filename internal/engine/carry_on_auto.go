package engine

import (
	"fmt"
	"time"

	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/running"
)

// carryOnWithin is how old a usage-limit notice can be for bay to carry its
// conversation on without being asked.
const carryOnWithin = 24 * time.Hour

// StoppedPane is a Claude pane that bay can carry on without being asked.
type StoppedPane struct {
	Dock, Bay, Surface string
	// Limit is the kind of the usage limit it stopped at, such as "weekly".
	Limit string
	// Notice is when Claude wrote that it hit the limit.
	Notice time.Time

	id int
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
// turns that off, or names no second Claude login.
func (e *Engine) StoppedPanes(now time.Time) ([]StoppedPane, error) {
	if e.Running == nil || !e.carriesOnByItself() {
		return nil, nil
	}
	m, err := e.LoadManifest()
	if err != nil {
		return nil, err
	}
	return e.stoppedPanes(m, e.Running(), now), nil
}

func (e *Engine) carriesOnByItself() bool {
	return e.Config.CarryOn.EffectiveAutomatic() && len(LoginCandidates(e.Config, "claude")) > 1
}

// stoppedPanes returns the Claude panes that list shows to be stopped at a
// usage limit. Left out are a pane that was carried on for the same notice,
// one whose notice is older than carryOnWithin, one whose agent said that
// it is done, and those of a bay that is closing.
func (e *Engine) stoppedPanes(m *manifest.Manifest, list *running.List, now time.Time) []StoppedPane {
	var stopped []StoppedPane
	for i := range m.Docks {
		dock := &m.Docks[i]
		for j := range dock.Bays {
			bay := &dock.Bays[j]
			if beingClosed(bay) || bay.PendingCloseAt != 0 {
				continue
			}
			for k := range bay.Surfaces {
				s := &bay.Surfaces[k]
				if s.Type != manifest.SurfaceTypeAgent || s.Agent == nil || e.Config.AgentProgram(*s.Agent) != "claude" ||
					s.State == "done" || bay.CarriedOnIn(s) != nil {
					continue
				}
				limit := limitOf(paneClaude(list, dock.Name, bay, s), s, now)
				if limit == nil || limit.At.IsZero() || now.Sub(limit.At) > carryOnWithin || limit.At.Unix() == s.CarriedLimit {
					continue
				}
				stopped = append(stopped, StoppedPane{
					Dock: dock.Name, Bay: bay.ID, Surface: s.Name, Limit: limit.Kind, Notice: limit.At, id: s.ID,
				})
			}
		}
	}
	return stopped
}

// CarryOnStopped carries on each Claude pane that is stopped at a usage
// limit, one after another, as SurfaceCarryOn does, and moves nobody to the
// new panes. A pane that cannot be carried on now, such as when no login has
// quota to spare, is left for a later call.
func (e *Engine) CarryOnStopped(now time.Time) ([]AutoCarryOn, error) {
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
	began := time.Now()
	var done []AutoCarryOn
	for _, p := range e.stoppedPanes(m, list, now) {
		a := AutoCarryOn{StoppedPane: p}
		a.Result, a.Err = e.SurfaceCarryOn(CarryOnOptions{
			Dock: p.Dock, Bay: p.Bay, Surface: p.Surface, Now: now.Add(time.Since(began)), background: true,
		})
		a.Began = a.Err == nil
		if a.Err != nil {
			if _, _, _, s, err := e.surfaceByID(p.Dock, p.Bay, p.id); err == nil && s != nil {
				a.Began = s.CarriedLimit == p.Notice.Unix()
			}
		}
		done = append(done, a)
	}
	return done, nil
}
