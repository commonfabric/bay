package cli

import (
	"regexp"
	"strings"

	"github.com/commonfabric/bay/internal/running"
)

// agentProgram describes an agent program to the code that gives a line to
// its session: how to find its process, and how to read its input box. To
// support another program, add its description to agentPrograms.
type agentProgram struct {
	// comm is the base name of the program's executable.
	comm string
	// name is what messages to the user call it.
	name string
	// marker begins the first line of the input box, which the program
	// draws between two rules as wide as the pane.
	marker string
	// namedRule says that the box's upper rule can hold the session's name,
	// which leaves at least a space and one line character at its end.
	namedRule bool
	// longPaste finds what the box shows, without spaces, in place of a
	// long paste. It is nil when the program's form is not known.
	longPaste *regexp.Regexp
}

var (
	claudeProgram = agentProgram{comm: running.Claude, name: "Claude", marker: "❯", namedRule: true,
		longPaste: regexp.MustCompile(`\[Pastedtext#\d+(\+\d+lines)?\]`)}
	// The screens of these two were read on Antigravity 1.6.1 and Codex
	// 0.178.0.
	antigravityProgram = agentProgram{comm: running.Antigravity, name: "Antigravity", marker: ">"}
	codexProgram       = agentProgram{comm: running.Codex, name: "Codex", marker: "›"}
)

// pasted returns what stands for a long paste in text, which is an input
// box's text without spaces, or "".
func (p agentProgram) pasted(text string) string {
	if p.longPaste == nil {
		return ""
	}
	return p.longPaste.FindString(text)
}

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

// agentComms is the set of the executables of agentPrograms.
func agentComms() map[string]bool {
	comms := map[string]bool{}
	for _, p := range agentPrograms {
		comms[p.comm] = true
	}
	return comms
}

// agentProgramNames lists the names of agentPrograms, for a message.
func agentProgramNames() string {
	var names []string
	for _, p := range agentPrograms {
		names = append(names, p.name)
	}
	return strings.Join(names[:len(names)-1], ", ") + " or " + names[len(names)-1]
}
