package tmux

import (
	"os/exec"
	"strings"
)

// BayKeys runs `tmux list-keys -T root` and returns the key bound to each
// bay command, by the command as the binding runs it. Any failure (tmux
// not on PATH, non-zero exit, unreadable output) gives an empty map.
func BayKeys() map[string]string {
	out, err := exec.Command("tmux", "list-keys", "-T", "root").Output()
	if err != nil {
		return map[string]string{}
	}
	return parseBayKeys(string(out))
}

// parseBayKeys extracts `bay ...` command signatures and their key bindings.
// A bind-key line looks like one of:
//
//	bind-key -T root M-p display-popup -w 80% -h 80% -E 'bay palette --split pane || true'
//	bind-key -n M-p run-shell 'bay shell --window || true'
//	bind-key -T root M-c if-shell -F "#{@bay-session-id}" { run-shell "bay new -q || true" } { send-keys M-c }
//
// The key is the token immediately after `-T <table>` or `-n`. The command
// is the quoted string at (or near) the end of the line; any trailing
// ` || true` is stripped. Bay scopes most of its bindings to the sessions
// it manages, so the third form is the common one: the palette annotates
// the key with what it does in a bay, which is the arm the conditional
// takes there.
func parseBayKeys(output string) map[string]string {
	byCmd := map[string]string{}
	for line := range strings.SplitSeq(output, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "bind-key ") {
			continue
		}
		key := extractKey(line)
		if key == "" {
			continue
		}
		cmd := extractQuotedCommand(scopedCommand(line))
		if cmd == "" {
			continue
		}
		cmd = strings.TrimSpace(strings.TrimSuffix(cmd, "|| true"))
		if !strings.HasPrefix(cmd, "bay ") && cmd != "bay" {
			continue
		}
		// First binding wins if duplicates exist.
		if _, already := byCmd[cmd]; !already {
			byCmd[cmd] = key
		}
	}
	return byCmd
}

// extractKey returns the keystroke token. Supports both current syntax
// (`bind-key -T <table> <key> ...`) and legacy (`bind-key -n <key> ...`).
func extractKey(line string) string {
	fields := strings.Fields(line)
	for i := 1; i < len(fields); i++ {
		switch fields[i] {
		case "-T":
			if i+2 < len(fields) {
				return fields[i+2]
			}
		case "-n":
			if i+1 < len(fields) {
				return fields[i+1]
			}
		}
	}
	return ""
}

// scopedCommand unwraps bay's session-scope conditional, returning the
// command the binding runs in a bay-managed session. Lines that aren't
// scoped come back unchanged.
func scopedCommand(line string) string {
	if then, ok := UnwrapScope(line); ok {
		return then
	}
	return line
}

// extractQuotedCommand finds the quoted substring on a bind-key line. Uses
// the first quote character (' or ") encountered as the opener and its last
// occurrence as the closer, so commands containing apostrophes inside a
// double-quoted wrapper (and vice versa) survive intact.
func extractQuotedCommand(line string) string {
	openIdx := strings.IndexAny(line, "'\"")
	if openIdx < 0 {
		return ""
	}
	quote := line[openIdx]
	closeRel := strings.LastIndexByte(line[openIdx+1:], quote)
	if closeRel < 0 {
		return ""
	}
	return line[openIdx+1 : openIdx+1+closeRel]
}
