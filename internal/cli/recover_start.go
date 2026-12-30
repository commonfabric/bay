package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/commonfabric/bay/internal/config"
	"github.com/commonfabric/bay/internal/docket"
	"github.com/commonfabric/bay/internal/engine"
	"github.com/commonfabric/bay/internal/occupant"
	"github.com/commonfabric/bay/internal/panes"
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
	started, err := eng.Panes.Started()
	if err != nil {
		started = time.Now()
	}
	list, err := running.ForRecovery(bayPaths().DataDir, started)
	if err != nil {
		fmt.Fprintf(w, "warning: reading the list of what ran in each pane: %v\n", err)
	}
	if list != nil {
		fmt.Fprintf(w, "Resuming conversations from the list of what ran in each pane, made %s.\n", localTime(list.Made))
		if made, err := time.Parse(time.RFC3339, list.Made); err == nil && !made.Before(started) {
			fmt.Fprintln(w, "warning: every list was made after the tmux server started, so this one may not name the panes that ran before it.")
		}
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
// of starts, such as docket's view and desk. It returns the starts it
// made, and records in notStarted why each one that failed did.
func (b *batchStarter) run(first func(), starts []engine.Start, notStarted map[string]string) []engine.Start {
	var sent []engine.Start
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
				notStarted[paneKey(s)] = err.Error()
				continue
			}
			sent = append(sent, s)
		}
	}
	return sent
}

// paneKey names the pane of a start in bay, as the list's panes are
// matched with it.
func paneKey(s engine.Start) string {
	return s.Dock + "\x00" + s.Bay + "\x00" + s.Surface
}

// oneEach returns starts with each pane once, and each conversation
// resumed in the first of its panes only, in their order. It records in
// notStarted why each start it drops for its conversation is dropped.
func oneEach(starts []engine.Start, notStarted map[string]string) []engine.Start {
	panes := map[string]bool{}
	resumedIn := map[string]string{}
	var out []engine.Start
	for _, s := range starts {
		if panes[s.Pane] {
			continue
		}
		panes[s.Pane] = true
		if s.Conversation != "" {
			key := s.Program + "\x00" + s.Conversation
			if other, ok := resumedIn[key]; ok {
				notStarted[paneKey(s)] = "its conversation is resumed in " + other
				continue
			}
			resumedIn[key] = startLabel(s)
		}
		out = append(out, s)
	}
	return out
}

// stillRunning returns a test of whether the process of an agent in list
// still runs: a process with its ID runs, and started before the list was
// made, so that it is not another process given the same ID since, as
// after a restart. When the processes cannot be read, a process with the
// ID is taken to be the agent's.
func stillRunning(list *running.List, procs func() ([]occupant.Process, error)) func(pid int) bool {
	made, err := time.Parse(time.RFC3339, list.Made)
	all, perr := procs()
	if err != nil || perr != nil {
		return func(pid int) bool { return pid > 0 && syscall.Kill(pid, 0) == nil }
	}
	started := map[int]time.Time{}
	for _, p := range all {
		started[p.PID] = p.Start
	}
	return func(pid int) bool {
		at, ok := started[pid]
		return ok && pid > 0 && !at.After(made)
	}
}

// startLabel names the pane of a start, as dock/bay:pane.
func startLabel(s engine.Start) string {
	return s.Dock + "/" + s.Bay + ":" + s.Surface
}

// finishRecovery starts the agents that recovery collected, in the order
// of startOrder, and, when withDocket is set, docket's view and desk if
// the list shows that they ran and they do not run now. It then reports
// the conversations that were working and the ones it did not resume.
//
// Each pane that waits for its agent carries panes.PendingStartMarker
// until its command is typed, so a recovery that is stopped before then
// leaves them for the next one to start. A conversation is resumed in one
// pane only; the pane of another start of it stays at its shell.
func finishRecovery(eng *engine.Engine, list *running.List, starts []engine.Start, withDocket bool, w io.Writer) {
	stateDir, _ := docket.StateDir()
	newStartOrder(stateDir).sort(starts)
	notStarted := map[string]string{}
	kept := oneEach(starts, notStarted)
	for _, s := range starts {
		if _, dropped := notStarted[paneKey(s)]; dropped {
			_ = eng.Panes.SetMarker(panes.OnPane(s.Pane), panes.PendingStartMarker, "")
		}
	}
	var first func()
	if withDocket && list != nil {
		first = func() { restartDocket(eng, list, w) }
	}
	b := newBatchStarter(eng, w)
	sent := b.run(first, kept, notStarted)
	reportRecovery(w, list, sent, notStarted, occupant.RealSystem{}.Processes)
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
		if up, _ := eng.Panes.HasGroup(docket.ViewSession); !up {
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
		if up, _ := eng.Panes.HasGroup(deskSession); !up {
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
// that held an agent were not started again, with why. notStarted gives,
// by paneKey, why a start recovery collected was not made.
func reportRecovery(w io.Writer, list *running.List, starts []engine.Start, notStarted map[string]string, procs func() ([]occupant.Process, error)) {
	count := map[string]int{}
	resumed := map[string]bool{}
	for _, s := range starts {
		count[s.From]++
		resumed[paneKey(s)] = true
	}
	if len(starts) > 0 {
		record := ""
		if n := count[engine.FromRecord]; n > 0 {
			record = fmt.Sprintf(" %d resumed from bay's record,", n)
		}
		fmt.Fprintf(w, "Started %d agents: %d resumed from the list,%s %d at their latest conversation.\n",
			len(starts), count[engine.FromList], record, count[engine.FromLatest])
	}
	shown := map[string]bool{}
	defer func() {
		keys := make([]string, 0, len(notStarted))
		for k := range notStarted {
			if !shown[k] {
				keys = append(keys, k)
			}
		}
		sort.Strings(keys)
		for _, k := range keys {
			dock, rest, _ := strings.Cut(k, "\x00")
			bay, surface, _ := strings.Cut(rest, "\x00")
			fmt.Fprintf(w, "warning: %s/%s:%s was not started: %s\n", dock, bay, surface, notStarted[k])
		}
	}()
	if list == nil {
		return
	}
	deskSession, _, _ := strings.Cut(deskTarget, ":")
	alive := stillRunning(list, procs)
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
		key := p.Dock + "\x00" + p.Bay + "\x00" + p.Surface
		if resumed[key] && p.Dock != "" {
			continue
		}
		why, collected := notStarted[key]
		if !collected && (p.Session == deskSession || alive(a.PID)) {
			continue
		}
		shown[key] = collected
		switch {
		case collected:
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
