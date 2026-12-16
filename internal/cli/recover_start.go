package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"syscall"
	"time"

	"github.com/commonfabric/bay/internal/config"
	"github.com/commonfabric/bay/internal/docket"
	"github.com/commonfabric/bay/internal/engine"
	"github.com/commonfabric/bay/internal/running"
)

// gateRetry is the wait before the gate command is run again after it
// held a batch.
const gateRetry = 15 * time.Second

// prepareRecovery reads the list of what ran in each pane that recovery
// resumes conversations from, and sets eng to resume from it and to
// return the agents to start, not start them. It returns the list, or nil
// when none is saved.
func prepareRecovery(eng *engine.Engine, w io.Writer) *running.List {
	started, err := eng.Tmux.ServerStarted()
	if err != nil {
		started = time.Now()
	}
	list, err := running.ForRecovery(bayPaths().DataDir, started)
	if err != nil {
		fmt.Fprintf(w, "warning: reading the list of what ran in each pane: %v\n", err)
	}
	if list != nil {
		fmt.Fprintf(w, "Resuming conversations from the list of what ran in each pane, made %s.\n", localTime(list.Made))
	}
	eng.RecoverFrom = list
	eng.DeferStarts = true
	return list
}

// localTime returns an RFC 3339 time in the local zone, or the text as it
// is when it does not parse.
func localTime(rfc3339 string) string {
	t, err := time.Parse(time.RFC3339, rfc3339)
	if err != nil {
		return rfc3339
	}
	return t.Local().Format(time.DateTime)
}

// batchStarter starts agents in batches. Before each batch it runs the
// gate command until the command lets the batch start.
type batchStarter struct {
	send  func(engine.Start) error
	cfg   config.RecoverConfig
	w     io.Writer
	sleep func(time.Duration)
	gate  func(context.Context, []string) error
}

func newBatchStarter(eng *engine.Engine, w io.Writer) batchStarter {
	return batchStarter{send: eng.SendStart, cfg: eng.Config.Recover, w: w, sleep: time.Sleep, gate: gate}
}

// waitForGate runs the gate command until it exits 0. A gate command that
// cannot be run is reported, and is not run again.
func (b *batchStarter) waitForGate() {
	told := false
	for len(b.cfg.Gate) > 0 {
		err := b.gate(context.Background(), b.cfg.Gate)
		switch {
		case err == nil:
			return
		case errors.Is(err, errHeld):
			if !told {
				fmt.Fprintf(b.w, "Waiting until %s lets the next agents start...\n", b.cfg.Gate[0])
				told = true
			}
			b.sleep(gateRetry)
		default:
			fmt.Fprintf(b.w, "warning: %v; starting the agents without it\n", err)
			b.cfg.Gate = nil
		}
	}
}

// run starts starts in their order, in batches. first is run, after the
// gate command lets it, before the first batch; it starts what is not one
// of starts, such as docket's view and desk. It returns why each start
// that failed did.
func (b *batchStarter) run(first func(), starts []engine.Start) []string {
	var failed []string
	size := b.cfg.EffectiveBatchSize()
	b.waitForGate()
	if first != nil {
		first()
	}
	for i := 0; i < len(starts); i += size {
		if i > 0 {
			b.sleep(b.cfg.EffectivePause())
			b.waitForGate()
		}
		for _, s := range starts[i:min(i+size, len(starts))] {
			if err := b.send(s); err != nil {
				failed = append(failed, fmt.Sprintf("%s: %v", startLabel(s), err))
			}
		}
	}
	return failed
}

// pidAlive reports whether a process with the ID pid runs.
func pidAlive(pid int) bool {
	return pid > 0 && syscall.Kill(pid, 0) == nil
}

// startLabel names the pane of a start, as dock/bay:pane.
func startLabel(s engine.Start) string {
	return s.Dock + "/" + s.Bay + ":" + s.Surface
}

// finishRecovery starts the agents that recovery collected, in the order
// of startOrder, and, when withDocket is set, docket's view and desk if
// the list shows that they ran and they do not run now. It then reports
// the conversations that were working and the ones it did not resume.
func finishRecovery(eng *engine.Engine, list *running.List, starts []engine.Start, withDocket bool, w io.Writer) {
	stateDir, _ := docket.StateDir()
	newStartOrder(stateDir).sort(starts)
	var first func()
	if withDocket && list != nil {
		first = func() { restartDocket(eng, list, w) }
	}
	b := newBatchStarter(eng, w)
	failed := b.run(first, starts)
	reportRecovery(w, list, starts, failed)
}

// restartDocket starts docket's view and desk when the list shows that
// they ran, and they do not run now. The desk resumes its conversation.
func restartDocket(eng *engine.Engine, list *running.List, w io.Writer) {
	deskSession, _, _ := strings.Cut(deskTarget, ":")
	var viewRan bool
	var desk *running.Agent
	for _, p := range list.Panes {
		switch p.Session {
		case docket.ViewSession:
			viewRan = true
		case deskSession:
			if p.Agent != nil && desk == nil {
				desk = p.Agent
			}
		}
	}
	if viewRan {
		if up, _ := eng.Tmux.HasSession(docket.ViewSession); !up {
			view, err := newDocketView()
			if err == nil {
				err = view.Setup()
			}
			if err != nil {
				fmt.Fprintf(w, "warning: starting the docket view: %v\n", err)
			} else {
				fmt.Fprintln(w, "Started the docket view.")
			}
		}
	}
	if desk != nil {
		if up, _ := eng.Tmux.HasSession(deskSession); !up {
			command, err := eng.ResumeCommand(desk)
			if err == nil {
				err = runDocketDesk(command)
			}
			if err != nil {
				fmt.Fprintf(w, "warning: starting the desk: %v\n", err)
			} else {
				fmt.Fprintf(w, "Started the desk, resuming %s.\n", desk.Conversation)
			}
		}
	}
}

// reportRecovery says how many conversations were resumed and from where,
// which were working when the list was made, and which panes of the list
// that held an agent were not started again, with why.
func reportRecovery(w io.Writer, list *running.List, starts []engine.Start, failed []string) {
	count := map[string]int{}
	resumed := map[string]bool{}
	for _, s := range starts {
		count[s.From]++
		resumed[s.Dock+"\x00"+s.Bay+"\x00"+s.Surface] = true
	}
	if len(starts) > 0 {
		fmt.Fprintf(w, "Started %d agents: %d resumed from the list, %d from bay's record, %d at their latest conversation.\n",
			len(starts), count[engine.FromList], count[engine.FromRecord], count[engine.FromLatest])
	}
	for _, f := range failed {
		fmt.Fprintf(w, "warning: %s\n", f)
	}
	if list == nil {
		return
	}
	deskSession, _, _ := strings.Cut(deskTarget, ":")
	var working, missed []string
	for _, p := range list.Panes {
		a := p.Agent
		if a == nil {
			continue
		}
		label := p.Session + ":" + p.WindowName
		if p.Dock != "" {
			label = p.Dock + "/" + p.Bay + ":" + p.Surface
		}
		if a.Working {
			working = append(working, fmt.Sprintf("%s  %s %s", label, a.Program, orDash(a.Conversation)))
		}
		if resumed[p.Dock+"\x00"+p.Bay+"\x00"+p.Surface] && p.Dock != "" {
			continue
		}
		if p.Session == deskSession || pidAlive(a.PID) {
			continue
		}
		var why string
		switch {
		case p.Dock == "":
			why = "not a pane of a bay"
		case a.Conversation == "":
			why = "its conversation is not known"
		default:
			why = "its pane was not made again"
		}
		missed = append(missed, fmt.Sprintf("%s  %s %s: %s", label, a.Program, orDash(a.Conversation), why))
	}
	if len(working) > 0 {
		fmt.Fprintln(w, "\nThese conversations were working when the list was made. A turn that was running is not resumed; tell each session:")
		for _, line := range working {
			fmt.Fprintln(w, "  "+line)
		}
	}
	if len(missed) > 0 {
		fmt.Fprintln(w, "\nThese agents were not started again:")
		for _, line := range missed {
			fmt.Fprintln(w, "  "+line)
		}
	}
}
