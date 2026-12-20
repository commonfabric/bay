package cli

import (
	"errors"
	"slices"
	"strings"
	"testing"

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

func TestInputBoxOfOtherPrograms(t *testing.T) {
	const agyFooter = "? for shortcuts\x1b[39m   \x1b[33mauto\x1b[2m\x1b[39m · Gemini Neon · high"
	cases := []struct {
		name       string
		program    agentProgram
		screen     string
		box, typed bool
	}{
		{"Antigravity, empty", antigravityProgram, agyScreen(agyFooter, "\x1b[94m>\x1b[39m"), true, false},
		{"Antigravity, a grey hint", antigravityProgram, agyScreen(agyFooter, "\x1b[94m>\x1b[39m \x1b[90mAuto mode: edits auto-approved\x1b[39m"), true, false},
		{"Antigravity, a grey hint over two lines", antigravityProgram, agyScreen(agyFooter, "\x1b[94m>\x1b[39m \x1b[90mAuto mode: edits", "  auto-approved\x1b[39m"), true, false},
		{"Claude, a dim hint over two lines", claudeProgram, tellScreen("\x1b[39m❯ \x1b[2mreview it and", "  merge it\x1b[0m"), true, false},
		{"Antigravity, typed text", antigravityProgram, agyScreen(agyFooter, "\x1b[94m>\x1b[39m typed words"), true, true},
		{"Antigravity, text after a grey hint", antigravityProgram, agyScreen(agyFooter, "\x1b[94m>\x1b[39m \x1b[90mhint\x1b[39mtyped"), true, true},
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
		{"Claude's box is not Antigravity's", antigravityProgram, tellScreen("\x1b[39m❯ "), false, false},
	}
	for _, c := range cases {
		box, typed := inputBox(c.program, c.screen)
		if box != c.box || typed != c.typed {
			t.Errorf("%s: box %v typed %v, want %v %v", c.name, box, typed, c.box, c.typed)
		}
	}
}

func TestTypeIntoPastesIntoProgramsThatNeedIt(t *testing.T) {
	screens := map[string]string{
		"agy":   agyScreen("? for shortcuts", "\x1b[94m>\x1b[39m"),
		"codex": codexScreen("\x1b[1m›\x1b[0m \x1b[2mAsk Codex to do anything\x1b[0m"),
	}
	for comm, screen := range screens {
		program, ok := agentProgramOf(comm)
		if !ok {
			t.Fatalf("no program %s", comm)
		}
		run := func(screen, mode, fail string) (string, bool, []string) {
			var calls []string
			tmux := func(args ...string) (string, error) {
				calls = append(calls, strings.Join(args, " "))
				switch args[0] {
				case fail:
					return "", errors.New("tmux failed")
				case "capture-pane":
					return screen, nil
				case "display-message":
					return mode + "\n", nil
				}
				return "", nil
			}
			why, ok := typeInto(sessionPane{"%9", program}, "go on;", tmux)
			return why, ok, calls
		}
		why, ok, calls := run(screen, "0", "")
		want := []string{`set-buffer -b bay-tell-9 -- go on\;`, "paste-buffer -p -d -b bay-tell-9 -t %9", "send-keys -t %9 Enter"}
		if !ok || len(calls) != 5 || !slices.Equal(calls[2:], want) {
			t.Errorf("%s: %v %q %q", comm, ok, why, calls)
		}
		if why, ok, calls := run(screen, "1", ""); ok || !strings.Contains(why, "copy mode") || len(calls) != 2 {
			t.Errorf("%s in copy mode: %v %q %q", comm, ok, why, calls)
		}
		if why, ok, calls := run(screen, "0", "paste-buffer"); ok || !strings.Contains(why, "tmux failed") ||
			calls[len(calls)-1] != "delete-buffer -b bay-tell-9" {
			t.Errorf("%s, a failed paste: %v %q %q", comm, ok, why, calls)
		}
		typed := strings.Replace(strings.Replace(screen, "\x1b[94m>\x1b[39m", "\x1b[94m>\x1b[39m wait", 1), "\x1b[2mAsk", "Ask", 1)
		if why, ok, calls := run(typed, "0", ""); ok || !strings.Contains(why, "holds typed text") || len(calls) != 1 {
			t.Errorf("%s with typed text: %v %q %q", comm, ok, why, calls)
		}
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
	}{
		{"Antigravity", child("agent", "agy", 500), "agent", "agy", ""},
		{"Codex by its path, in a shell surface", child("shell", "/opt/bin/codex", 500), "shell", "codex", ""},
		{"the surface named agent wins over Claude elsewhere", append(child("agent", "agy", 500), child("shell", "claude", 600)...), "agent", "agy", ""},
		{"Claude wins over another program when none is in agent", append(child("agent2", "codex", 500), child("shell", "claude", 600)...), "shell", "claude", ""},
		{"two that are not Claude, none in agent", append(child("agent2", "codex", 500), child("shell", "agy", 600)...), "", "", "several surfaces run an agent"},
		{"no agent", nil, "", "", "no surface in the bay runs Claude, Antigravity or Codex"},
	} {
		s, why := sessionPaneIn(eng, &whoFakeSystem{procs: c.procs}, "labs/b1001")
		want := ""
		if c.surface != "" {
			want = bay.FindSurface(c.surface).Tmux.PaneID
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
