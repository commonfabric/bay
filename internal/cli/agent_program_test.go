package cli

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/docket"
	"github.com/commonfabric/bay/internal/occupant"
)

// The screens below have the styles that Antigravity 1.6.1 and Codex 0.178.0
// drew, in a pane 40 columns wide.
var (
	fullRule = strings.Repeat("─", 40)
	// agyTurn is a past message, which Antigravity draws below a shorter
	// rule.
	agyTurn = "\x1b[90m" + strings.Repeat("─", 24) + "\x1b[39m\n\x1b[1m\x1b[34m> Run the tests\x1b[0m\n"
)

func agyScreen(footer string, box ...string) string {
	return agyTurn + "\x1b[90m" + fullRule + "\n" + strings.Join(box, "\n") + "\n\x1b[90m" + fullRule + "\n" + footer + "\n"
}

func codexScreen(box ...string) string {
	return "\x1b[1;2m› \x1b[0mRun the tests\n\x1b[38;2;128;128;128m" + fullRule + "\n" + strings.Join(box, "\n") +
		"\n\x1b[38;2;128;128;128m" + fullRule + "\n\x1b[39m  \x1b[38;2;246;226;183mGPT high\x1b[39m · /work\n"
}

// claudeScreen is Claude Code's input box under the rule upper.
func claudeScreen(upper, box string) string {
	return "\x1b[38;5;244m" + upper + "\n" + box + "\n\x1b[38;5;244m" + fullRule + "\n\n\x1b[39m  ⏵⏵ auto mode on\n"
}

// prompt is a permission prompt for a command whose text holds marker
// between two of rule.
func prompt(rule, marker string) string {
	return "Command\n" + fullRule + "\nRequesting permission for:\n   cat <<E\n" + rule + "\n" + marker + "\n" + rule +
		"\nE\n\nRun this command?\n> 1. Yes, run command\n  2. No, cancel\n\n  ↑/↓ Navigate\nesc to cancel\n"
}

// fakePane stands in for tmux and a pane. It shows screen until a line is
// pasted, and shows(line) after that.
type fakePane struct {
	width  int
	mode   string // of pane_in_mode, "0" when empty
	paste  string // of bracket_paste_flag, "1" when empty
	screen string
	shows  func(line string) string
	fail   string // the tmux command that fails
	calls  []string
	buffer string
	sent   string // the line pasted when Enter was pressed
}

func (p *fakePane) tmux(args ...string) (string, error) {
	p.calls = append(p.calls, strings.Join(args, " "))
	if args[0] == p.fail {
		return "", errors.New("tmux failed")
	}
	switch args[0] {
	case "display-message":
		return fmt.Sprintf("%s %s %d\n", cmp.Or(p.mode, "0"), cmp.Or(p.paste, "1"), p.width), nil
	case "capture-pane":
		return p.screen, nil
	case "set-buffer":
		p.buffer = strings.Replace(args[len(args)-1], `\;`, ";", 1)
	case "paste-buffer":
		p.screen = p.shows(p.buffer)
	case "send-keys":
		p.sent = p.buffer
	}
	return "", nil
}

// wrote reports whether anything was given to the pane.
func (p *fakePane) wrote() bool {
	return slices.ContainsFunc(p.calls, func(c string) bool {
		return strings.HasPrefix(c, "paste-buffer") || strings.HasPrefix(c, "send-keys")
	})
}

// shortEcho makes typeInto give up at once when the line does not show, and
// tellPane look at once whether it left. It keeps their locks in a folder
// of the test.
func shortEcho(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	echo, leave := echoWait, leaveWait
	echoWait, leaveWait = 0, 0
	t.Cleanup(func() { echoWait, leaveWait = echo, leave })
}

func TestInputBoxOfOtherPrograms(t *testing.T) {
	const agyFooter = "? for shortcuts\x1b[39m   \x1b[33mauto\x1b[2m\x1b[39m · Gemini Neon · high"
	cases := []struct {
		name       string
		program    agentProgram
		screen     string
		box, typed bool
	}{
		{"Antigravity, empty", antigravityProgram, agyScreen(agyFooter, "\x1b[94m>\x1b[39m"), true, false},
		{"Antigravity, its grey hint counts as typed", antigravityProgram, agyScreen(agyFooter, "\x1b[94m>\x1b[39m \x1b[90mAuto mode: edits auto-approved\x1b[39m"), true, true},
		{"Codex, a dim hint over two lines", codexProgram, codexScreen("\x1b[1m\x1b[39m›\x1b[0m \x1b[2mAsk Codex to", "  do anything\x1b[0m"), true, false},
		{"Antigravity, typed text", antigravityProgram, agyScreen(agyFooter, "\x1b[94m>\x1b[39m typed words"), true, true},
		{"Antigravity, an empty first line", antigravityProgram, agyScreen(agyFooter, "\x1b[94m>\x1b[39m", "  second"), true, true},
		{"Antigravity, shell mode", antigravityProgram, agyScreen(" activated bash mode", "\x1b[33m!\x1b[39m"), false, false},
		{"Antigravity, a permission prompt", antigravityProgram, agyTurn + "\x1b[1m\x1b[33mCommand\x1b[0m\n\x1b[90m" + fullRule +
			"\x1b[39m\n\x1b[1m\x1b[37mRequesting permission for:\x1b[0m\n   make\n\n\x1b[1mRun this command?\x1b[0m\n" +
			"\x1b[94m> 1. Yes, run command\x1b[39m\n  4. No, cancel\n", false, false},
		{"Antigravity, the question about a new folder", antigravityProgram,
			"Do you trust the contents of this project?\n\x1b[94m> Yes, I trust this folder\x1b[39m\n  No, exit\n", false, false},
		{"Codex, its dim hint", codexProgram, codexScreen("\x1b[1m\x1b[39m›\x1b[0m \x1b[2mAsk Codex to do anything\x1b[0m"), true, false},
		{"Codex, typed text", codexProgram, codexScreen("\x1b[1m\x1b[39m›\x1b[0m typed words"), true, true},
		{"Codex, grey text is typed text", codexProgram, codexScreen("\x1b[1m\x1b[39m›\x1b[0m \x1b[90mtyped words"), true, true},
		{"Codex, shell mode", codexProgram, codexScreen("\x1b[1m!\x1b[0m"), false, false},
		{"Codex, the menu at its start", codexProgram, "\x1b[1mUpdate available\x1b[0;2m · 0.178.0 → 0.179.0\x1b[0m\n" +
			"\x1b[1;7m› 1. Update now\n\x1b[0m  2. Skip\n", false, false},
		{"Claude's box is not Antigravity's", antigravityProgram, claudeScreen(fullRule, "\x1b[39m❯ "), false, false},

		{"Claude, a session's name in the upper rule", claudeProgram, claudeScreen(" Take over the docket item naming-of-… ─", "\x1b[39m❯ "), true, false},
		{"Claude, a wide name in the upper rule", claudeProgram, claudeScreen(" 名前を決める作業を引き継いで        … ─", "\x1b[39m❯ "), true, false},
		{"Claude, text that ends in a short rule", claudeProgram, claudeScreen(" not a rule ─", "\x1b[39m❯ "), false, false},

		{"a command that holds short rules and a bare marker", antigravityProgram, prompt("────────────", ">"), false, false},
		{"the same, indented and as wide as the pane allows", antigravityProgram, prompt("   "+strings.Repeat("─", 37), "   >"), false, false},
		{"the same, with full rules", antigravityProgram, prompt(fullRule, ">"), false, false},
		{"the same, under Claude", claudeProgram, prompt("────────────", "❯"), false, false},
		{"the same, under Claude with full rules", claudeProgram, prompt(fullRule, "❯"), false, false},
		{"the same, under Codex", codexProgram, prompt("────────────", "›"), false, false},
		{"short rules above a short footer", antigravityProgram, "────────────\n>\n────────────\nesc to cancel\n", false, false},
		{"a marker that is not in the first column", antigravityProgram, fullRule + "\n  >\n" + fullRule + "\nesc to cancel\n", false, false},
		{"more below the box than a footer", antigravityProgram, agyScreen("E\n\nRun this command?\n  Yes\n  No", "\x1b[94m>\x1b[39m"), false, false},
		{"a menu under an empty box", antigravityProgram, agyScreen("> /add-dir  Add a directory", "\x1b[94m>\x1b[39m"), false, false},
		{"a numbered choice under an empty box", claudeProgram, claudeScreen(fullRule, "❯ ") + "  2. No\n", false, false},
	}
	for _, c := range cases {
		found, box := findInputBox(c.program, c.screen, 40)
		typed := found.text != ""
		if box != c.box || typed != c.typed {
			t.Errorf("%s: box %v typed %v, want %v %v", c.name, box, typed, c.box, c.typed)
		}
	}
}

func TestTypeIntoPressesEnterOnlyOnItsOwnLine(t *testing.T) {
	shortEcho(t)
	screens := map[string]func(text string) string{
		"agy":    func(text string) string { return agyScreen("? for shortcuts", "\x1b[94m>\x1b[39m "+text) },
		"codex":  func(text string) string { return codexScreen("\x1b[1m›\x1b[0m " + text) },
		"claude": func(text string) string { return claudeScreen(fullRule, "\x1b[39m❯ "+text) },
	}
	const line = "item number 1 was answered;"
	for comm, shows := range screens {
		program, ok := agentProgramOf(comm)
		if !ok {
			t.Fatalf("no program %s", comm)
		}
		for _, c := range []struct {
			name  string
			pane  fakePane
			why   string // "" when the line is sent
			wrote bool
			lead  string // how the note of an unsure result begins, or ""
		}{
			{"waiting", fakePane{shows: shows}, "", true, ""},
			{"the line wraps", fakePane{shows: func(string) string { return shows("item number 1 was\n  answered;") }}, "", true, ""},
			{"copy mode", fakePane{mode: "1", shows: shows}, "copy mode", false, ""},
			{"no bracketed paste", fakePane{paste: "0", shows: shows}, "does not take pasted text", false, ""},
			{"a failed paste", fakePane{fail: "paste-buffer", shows: shows}, "tmux failed", true, ""},
			{"a prompt opens", fakePane{shows: func(string) string { return prompt(fullRule, program.marker) }}, "it waits on a prompt, so Enter was not pressed", true, lineUnknown},
			{"someone types too", fakePane{shows: func(l string) string { return shows("wait " + l) }}, "does not show the line alone, so Enter was not pressed", true, lineLeft},
			{"the paste is lost", fakePane{shows: func(string) string { return shows("") }}, "does not show the line alone", true, lineUnknown},
			{"a low box shows only the end", fakePane{shows: func(string) string { return shows("1 was answered;") }}, "does not show the line alone", true, lineUnknown},
			{"Enter fails", fakePane{fail: "send-keys", shows: shows}, "Pressing Enter failed: tmux failed", true, lineLeft},
		} {
			pane := c.pane
			pane.width, pane.screen = 40, shows("")
			r := typeInto(sessionPane{pane: "%9", program: program}, line, pane.tmux)
			want := line
			if c.why != "" {
				want = ""
			}
			if r.OK != (c.why == "") || r.Unsure != (c.lead != "") || !strings.HasPrefix(r.Note, c.lead) || !strings.Contains(r.Note, c.why) || pane.sent != want || pane.wrote() != c.wrote {
				t.Errorf("%s, %s: %+v, sent %q, %q", comm, c.name, r, pane.sent, pane.calls)
			}
			if c.pane.fail == "paste-buffer" && pane.calls[len(pane.calls)-1] != "delete-buffer -b bay-tell-9" {
				t.Errorf("%s, %s: the buffer is left: %q", comm, c.name, pane.calls)
			}
		}
	}
}

func TestTypeIntoTakesAShortenedPasteOnlyForALongLine(t *testing.T) {
	shortEcho(t)
	long := strings.Repeat("é", longLine)
	answer := tellLine(docket.PageEntry{Item: "restart", ID: "q1"}, "answered")
	for _, c := range []struct {
		name, line, shown string
		program           agentProgram
		sent              bool
	}{
		{"a long line", long, "[Pasted text #1]", claudeProgram, true},
		{"a long line, with a count of lines", long, "[Pasted text #12 +4 lines]", claudeProgram, true},
		{"a line one character shorter", strings.Repeat("é", longLine-1), "[Pasted text #1]", claudeProgram, false},
		{"a line of the status page", answer, "[Pasted text #1]", claudeProgram, false},
		{"other text after it", long, "[Pasted text #1] wait", claudeProgram, false},
		{"other text before it", long, "wait [Pasted text #1]", claudeProgram, false},
		{"another program", long, "[Pasted text #1]", codexProgram, false},
	} {
		box := func(text string) string {
			if c.program.comm == codexProgram.comm {
				return codexScreen("› " + text)
			}
			return claudeScreen(fullRule, "❯ "+text)
		}
		pane := &fakePane{width: 40, screen: box(""), shows: func(string) string { return box(c.shown) }}
		r := typeInto(sessionPane{pane: "%9", program: c.program}, c.line, pane.tmux)
		if r.OK != c.sent || (pane.sent != "") != c.sent || !c.sent && !strings.HasPrefix(r.Note, lineUnknown) {
			t.Errorf("%s: %+v, sent %.20q", c.name, r, pane.sent)
		}
	}
	// The form in the box before the paste is someone's own.
	pane := &fakePane{width: 40, screen: claudeScreen(fullRule, "❯ [Pasted text #1]")}
	if r := typeInto(sessionPane{pane: "%9", program: claudeProgram}, long, pane.tmux); r.OK || r.Unsure || pane.wrote() {
		t.Errorf("a paste in the box already: %+v, %q", r, pane.calls)
	}
}

func TestInputBoxShowsOnlyAWholeLine(t *testing.T) {
	const line = "docket: restart q1 was answered on the status page. Run docket show restart and act on it."
	for _, c := range []struct {
		text, line string
		want       bool
	}{
		{line, line, true},
		{"wait " + line + " please", line, true},
		{"and act on it.", line, false},
		{"Run docket show restart and act on it.", line, false},
		{"[Pasted text #1]", line, false},
		{"hi", "hi", true},
		{"this is mine", "hi", false},
		{"", line, false},
	} {
		if got := (inputBox{text: unspaced(c.text)}).shows(c.line); got != c.want {
			t.Errorf("%q shows %q: %v", c.text, c.line, got)
		}
	}
}

func TestTypeIntoIsUnsureWhenACommandDidNotFinish(t *testing.T) {
	shortEcho(t)
	_, stopped := groupCommand(time.Millisecond, "sleep", "30").Output()
	const line = "item 1 was answered"
	box := func(text string) string { return claudeScreen(fullRule, "❯ "+text) }
	for _, c := range []struct {
		command string // the tmux command that does not finish
		does    bool   // it did its work all the same
		unsure  bool
		lead    string
	}{
		{"display-message", false, false, ""},
		{"set-buffer", true, false, ""},
		{"paste-buffer", true, true, lineLeft},
		{"paste-buffer", false, true, lineUnknown},
		{"send-keys", false, true, lineLeft},
		{"send-keys", true, true, lineUnknown},
	} {
		pane := &fakePane{width: 40, screen: box(""), shows: box}
		r := typeInto(sessionPane{pane: "%9", program: claudeProgram}, line, func(args ...string) (string, error) {
			if args[0] != c.command {
				return pane.tmux(args...)
			}
			if c.does {
				_, _ = pane.tmux(args...)
				if args[0] == "send-keys" {
					pane.screen = box("")
				}
			}
			return "", fmt.Errorf("tmux %s did not finish: %w", args[0], stopped)
		})
		if r.OK || r.Unsure != c.unsure || !strings.HasPrefix(r.Note, c.lead) || !strings.Contains(r.Note, "did not finish") {
			t.Errorf("%s, done %v: %+v", c.command, c.does, r)
		}
	}
}

func TestTypeIntoDoesNotPasteALineThatIsInTheBoxAlready(t *testing.T) {
	shortEcho(t)
	const line = "item number 1 was answered"
	for typed, unsure := range map[string]bool{line: true, line + " wait": true, "item number 2 was answered": false, "[Pasted text #1]": false, "d": false} {
		pane := &fakePane{width: 40, screen: claudeScreen(fullRule, "❯ "+typed)}
		r := typeInto(sessionPane{pane: "%9", program: claudeProgram}, line, pane.tmux)
		if r.OK || r.Unsure != unsure || strings.HasPrefix(r.Note, lineLeft) != unsure || pane.wrote() {
			t.Errorf("%q: %+v, %q", typed, r, pane.calls)
		}
	}
}

func TestTypeIntoGivesAPaneOneLineAtATime(t *testing.T) {
	shortEcho(t)
	release, err := holdLock(tellFile("%9", ".lock"), 0)
	if err != nil {
		t.Fatal(err)
	}
	pane := &fakePane{width: 40, screen: claudeScreen(fullRule, "❯ "),
		shows: func(l string) string { return claudeScreen(fullRule, "❯ "+l) }}
	var held atomic.Bool
	held.Store(true)
	tmux := func(args ...string) (string, error) {
		if held.Load() {
			t.Error("the pane was used while another line was being given to it")
		}
		return pane.tmux(args...)
	}
	done := make(chan tellResult)
	go func() { done <- typeInto(sessionPane{pane: "%9", program: claudeProgram}, "hello", tmux) }()
	time.Sleep(50 * time.Millisecond)
	held.Store(false)
	release()
	if r := <-done; !r.OK {
		t.Errorf("after the other line: %+v", r)
	}
}

func TestSessionPaneFindsTheBaysAgent(t *testing.T) {
	eng, pids := whoFixture(t, "agent", "agent2")
	bay, err := eng.BayShow("labs", "b1001")
	if err != nil {
		t.Fatal(err)
	}
	// child is an agent program started from the shell of a surface's pane.
	child := func(surface, comm string, pid int) []occupant.Process {
		return []occupant.Process{{PID: pids[surface], PPID: 1, Comm: "-zsh"}, {PID: pid, PPID: pids[surface], Comm: comm}}
	}
	for _, c := range []struct {
		name    string
		procs   []occupant.Process
		surface string
		comm    string
		why     string
		several bool // the notice has to name the surface
	}{
		{"Antigravity", child("agent", "agy", 500), "agent", "agy", "", false},
		{"Codex by its path, in a shell surface", child("shell", "/opt/bin/codex", 500), "shell", "codex", "", false},
		{"the surface named agent wins over Claude elsewhere", append(child("agent", "agy", 500), child("shell", "claude", 600)...), "agent", "agy", "", true},
		{"Claude wins over another program when none is in agent", append(child("agent2", "codex", 500), child("shell", "claude", 600)...), "shell", "claude", "", true},
		{"two that are not Claude, none in agent", append(child("agent2", "codex", 500), child("shell", "agy", 600)...), "", "", "several surfaces run an agent", false},
		{"claude -p beneath another agent is not the session", append(child("shell", "agy", 500), occupant.Process{PID: 700, PPID: 500, Comm: "claude"}), "shell", "agy", "", false},
		{"no agent", nil, "", "", "no surface in the bay runs Claude, Antigravity or Codex", false},
	} {
		s, why := sessionPaneIn(eng, &whoFakeSystem{procs: c.procs}, "labs/b1001")
		want, named := "", ""
		if c.surface != "" {
			want = bay.FindSurface(c.surface).Tmux.PaneID
		}
		if c.several {
			named = c.surface
		}
		if s.surface != named {
			t.Errorf("%s: names the surface %q, want %q", c.name, s.surface, named)
		}
		if s.pane != want || s.program.comm != c.comm || !strings.Contains(why, c.why) || (why == "") != (c.why == "") {
			t.Errorf("%s: pane %q (%s), why %q; want %q (%s), %q", c.name, s.pane, s.program.comm, why, want, c.comm, c.why)
		}
	}
	if s, why := sessionPaneIn(eng, &whoFakeSystem{}, "b1001"); s.pane != "" || why != "b1001 is not a bay" {
		t.Errorf("a ref with no dock: %q %q", s.pane, why)
	}
}

func TestRunWho_NamesAnAgentThatIsNotClaude(t *testing.T) {
	eng, pids := whoFixture(t, "agent")
	procs := []occupant.Process{{PID: pids["agent"], PPID: 1, Comm: "agy"}}
	res, err := runWho(eng, &whoFakeSystem{procs: procs}, "b1001")
	if err != nil {
		t.Fatal(err)
	}
	if res.Occupied || res.Agent != "agy" || res.PID != pids["agent"] || res.Address != "" || res.Transport != "" ||
		!strings.Contains(res.Reason, "Antigravity runs in the surface's pane") {
		t.Errorf("unexpected result %+v", res)
	}
}
