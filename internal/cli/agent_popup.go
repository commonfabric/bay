package cli

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/commonfabric/bay/internal/config"
	"github.com/commonfabric/bay/internal/engine"
	"github.com/commonfabric/bay/internal/keymenu"
	"github.com/commonfabric/bay/internal/palette"
	"github.com/spf13/cobra"
)

// agentPopupVerb opens the popup that Option+o shows in the docket view.
// tmux opens it before its program starts, so a letter typed at once goes
// to the popup and not to the pane beneath.
const agentPopupVerb = "display-popup -w 66 -h 18 -E"

// agentPopupCommand is the program in that popup.
const agentPopupCommand = "bay agent-popup"

func newAgentPopupCmd() *cobra.Command {
	return &cobra.Command{
		Use:    "agent-popup",
		Short:  "Choose an agent by its letter (used by Option+o in the docket view)",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			screen := keymenu.Open(os.Stdin, os.Stdout)
			defer screen.Close()
			eng, err := newEngine()
			if err != nil {
				screen.Tell(err.Error())
				return nil
			}
			p := newAgentPopup(eng)
			for !p.done {
				screen.Show(p.menu().Lines(screen.Size()))
				p.press(screen.Key())
			}
			recents := palette.LoadRecents(bayPaths().PaletteRecents)
			if p.others {
				agent, ok := paletteAgentPick(&paletteEnv{Engine: eng, Recents: recents, In: os.Stdin, Out: os.Stdout, Keys: screen.Lend()})
				if !ok {
					return nil
				}
				p.choose(agent, false)
			}
			if p.args == nil {
				return nil
			}
			if p.agent != "" {
				recents.RecordAgentType(p.agent)
				_ = recents.Save()
				screen.Show([]string{"", "  Starting " + p.agent + "…"})
			}
			self, err := selfProgram()
			if err != nil {
				screen.Tell(err.Error())
				return nil
			}
			if out, err := exec.Command(self, append(configArgs(), p.args...)...).CombinedOutput(); err != nil {
				screen.Tell(failureIn(string(out)))
			}
			return nil
		},
	}
}

// failureIn is what a failed bay command said, without its warnings about
// the config.
func failureIn(output string) string {
	var lines []string
	for line := range strings.Lines(output) {
		if !strings.HasPrefix(line, "config warning: ") {
			lines = append(lines, line)
		}
	}
	return strings.TrimPrefix(strings.TrimSpace(strings.Join(lines, "")), "Error: ")
}

// popupPlace is where the popup opens what is chosen.
type popupPlace int

const (
	inThisBay popupPlace = iota
	inNewBay
	inCheckout
	inNewItem // the bay of an item that is being typed
)

func (w popupPlace) title() string {
	return [...]string{"Agent in this bay", "New bay with an agent", "In the main checkout", "Agent for the new item"}[w]
}

// args are bay's arguments that open the agent. window asks for a window of
// its own in place of a pane.
func (w popupPlace) args(agent string, window bool) []string {
	switch {
	case w == inNewBay:
		return []string{"new", "-q", "--agent=" + agent}
	case w == inCheckout:
		return []string{"agent", agent, "--bay", "home"}
	case window:
		return []string{"agent", agent, "--window"}
	}
	return []string{"agent", agent, "--pane"}
}

// agentPopup is the state of the popup between two keys.
type agentPopup struct {
	rows     []keymenu.Row
	agents   map[string]string // the agent of each letter
	problems []string
	unkeyed  int // agents with no letter
	where    popupPlace
	bay      string // the bay the popup acts on, for its title

	done   bool
	others bool     // the person asked for the list of every agent
	args   []string // bay's arguments that do what was chosen, or nil
	agent  string   // the agent chosen, or ""
}

// choose chooses the agent, in the popup's place. window asks for a window
// of its own.
func (p *agentPopup) choose(agent string, window bool) {
	p.agent, p.args, p.done = agent, p.where.args(agent, window), true
}

func newAgentPopup(eng *engine.Engine) *agentPopup {
	dock, _ := resolveCurrentDock(eng)
	p := agentPopupOf(eng.Config, eng.DefaultAgent(dock), programQuotaNotes(eng.Config, time.Now()))
	if ctx, err := eng.CurrentContext(); err == nil && ctx.BayID != "" {
		p.bay = ctx.Dock + "/" + ctx.BayLabel()
	}
	return p
}

// agentPopupOf builds the popup. notes says, for an agent program, what its
// quota readings show when that is worth a word.
func agentPopupOf(cfg *config.Config, usual string, notes map[string]string) *agentPopup {
	keys, problems := cfg.AgentKeys()
	p := &agentPopup{agents: map[string]string{}, problems: problems}
	for _, name := range cfg.AgentNames() {
		key, ok := keys[name]
		if !ok {
			p.unkeyed++
			continue
		}
		p.agents[key] = name
		var last []string
		if name == usual {
			last = append(last, "default")
		}
		if note := notes[cfg.AgentProgram(name)]; note != "" {
			last = append(last, note)
		}
		p.rows = append(p.rows, keymenu.Row{Key: key, Cells: []string{name, cfg.AgentAbout(name), strings.Join(last, ", ")}})
	}
	slices.SortStableFunc(p.rows, func(a, b keymenu.Row) int {
		first := func(r keymenu.Row) int {
			if r.Cells[0] == usual {
				return 0
			}
			return 1
		}
		return first(a) - first(b)
	})
	return p
}

// free reports whether no agent has the letter, so that the popup can use
// it for a place.
func (p *agentPopup) free(letter string) bool { return p.agents[letter] == "" }

func (p *agentPopup) menu() keymenu.Menu {
	m := keymenu.Menu{Title: p.where.title(), Rows: p.rows, Problems: p.problems}
	if p.where == inThisBay && p.bay != "" {
		m.Title += ": " + p.bay
	}
	switch p.where {
	case inNewItem:
		m.Foot = append(m.Foot, "/  others ("+fmt.Sprint(p.unkeyed)+")   Esc: back")
	case inThisBay:
		m.Foot = append(m.Foot, "/  others ("+fmt.Sprint(p.unkeyed)+")   Shift: its own window   Esc: cancel")
		var places []string
		if p.free("b") {
			places = append(places, "b  new bay")
		}
		if p.free("h") {
			places = append(places, "h  main checkout")
		}
		if places != nil {
			m.Foot = append(m.Foot, strings.Join(places, "   "))
		}
	case inNewBay:
		m.Foot = append(m.Foot, "/  others ("+fmt.Sprint(p.unkeyed)+")   Esc: cancel")
	case inCheckout:
		m.Foot = append(m.Foot, "/  others ("+fmt.Sprint(p.unkeyed)+")   Esc: cancel", "Enter  go there")
		var programs []string
		if p.free("s") {
			programs = append(programs, "s  shell")
		}
		if p.free("e") {
			programs = append(programs, "e  editor")
		}
		m.Foot = append(m.Foot, strings.Join(programs, "   "))
	}
	return m
}

// press applies a key, as keymenu.Screen gives it. A key with no meaning
// changes nothing.
func (p *agentPopup) press(key string) {
	run := func(args ...string) { p.args, p.done = args, true }
	small := strings.ToLower(key)
	agent := p.agents[small]
	switch {
	case key == "":
		p.done = true
	case key == "/":
		p.done, p.others = true, true
	case key == "enter":
		if p.where == inCheckout {
			run("home")
		}
	case agent != "" && (key == small || p.where == inThisBay):
		p.choose(agent, key != small)
	case p.where == inThisBay && key == "b":
		p.where = inNewBay
	case p.where == inThisBay && key == "h":
		p.where = inCheckout
	case p.where == inCheckout && key == "s":
		run("shell", "--bay", "home")
	case p.where == inCheckout && key == "e":
		run("edit", "--bay", "home")
	}
}

// programQuotaNotes says, for each agent program that bay reads quotas of,
// whether its logins are nearly full or have no reading. It uses the stored
// readings and asks no login.
func programQuotaNotes(cfg *config.Config, now time.Time) map[string]string {
	notes := map[string]string{}
	ch := loginChooser()
	ch.Request = nil
	for _, program := range config.KnownQuotaPrograms {
		cands := engine.LoginCandidates(cfg, program)
		if len(cands) == 0 {
			continue
		}
		choice, ok := ch.Choose(context.Background(), cands)
		switch {
		case !ok || !choice.Reading.Known(now):
			notes[program] = "no quota reading"
		case !choice.Reading.HasRoom(now):
			notes[program] = "quota nearly out"
		}
	}
	return notes
}
