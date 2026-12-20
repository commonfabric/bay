package cli

import (
	"strings"

	"github.com/commonfabric/bay/internal/running"
)

// agentProgram describes an agent program to the code that gives a line to
// its session: how to find its process, and how to read and fill its input
// box. To support another program, add its description to agentPrograms.
type agentProgram struct {
	// comm is the base name of the program's executable.
	comm string
	// name is what messages to the user call it.
	name string
	// marker begins the first line of the input box, which the program
	// draws between two rules.
	marker string
	// fullRules says that the rules of the input box fill the pane's line.
	// The program draws shorter rules elsewhere.
	fullRules bool
	// greyHint says that the hint in an empty input box is drawn in bright
	// black. Every program's dim text is a hint.
	greyHint bool
	// paste says that a line is given as a bracketed paste. The program
	// takes an Enter that follows typed keys at once as a new line, or
	// reads typed keys as commands in a vim mode that its screen does not
	// show.
	paste bool
}

var (
	claudeProgram = agentProgram{comm: running.Claude, name: "Claude", marker: "❯"}
	// The screens of these two were read on Antigravity 1.6.1 and Codex
	// 0.178.0.
	antigravityProgram = agentProgram{comm: running.Antigravity, name: "Antigravity", marker: ">", fullRules: true, greyHint: true, paste: true}
	codexProgram       = agentProgram{comm: running.Codex, name: "Codex", marker: "›", fullRules: true, paste: true}
)

// agentPrograms are the programs whose sessions can be given a line.
var agentPrograms = []agentProgram{claudeProgram, antigravityProgram, codexProgram}

// agentProgramOf returns the description of the program whose executable
// is comm.
func agentProgramOf(comm string) (agentProgram, bool) {
	for _, p := range agentPrograms {
		if p.comm == comm {
			return p, true
		}
	}
	return agentProgram{}, false
}

// agentProgramNames lists the names of agentPrograms, for a message.
func agentProgramNames() string {
	var names []string
	for _, p := range agentPrograms {
		names = append(names, p.name)
	}
	return strings.Join(names[:len(names)-1], ", ") + " or " + names[len(names)-1]
}
