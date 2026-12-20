package cli

import (
	"errors"
	"strings"
	"testing"

	"github.com/commonfabric/bay/internal/docket"
)

const (
	tellRule   = "\x1b[38;5;244m" + "────────────────────" + "\n"
	tellFooter = "\x1b[39m  \x1b[38;5;246m-- INSERT --\x1b[39m \x1b[38;5;220m⏵⏵ auto mode on\x1b[39m\n"
)

func tellScreen(box ...string) string {
	s := "\x1b[38;5;114m✔ Update installed\x1b[39m\n" + tellRule
	for _, l := range box {
		s += l + "\n"
	}
	return s + tellRule + tellFooter
}

func TestInputBoxTellsTypedTextFromADimSuggestion(t *testing.T) {
	cases := []struct {
		name       string
		screen     string
		box, typed bool
	}{
		{"empty", tellScreen("\x1b[38;5;246m❯ \x1b[39m"), true, false},
		{"a dim suggestion", tellScreen("\x1b[39m❯ \x1b[2myes, review and merge when green\x1b[0m"), true, false},
		{"typed text", tellScreen("\x1b[39m❯ hold on, one thing"), true, true},
		{"typed on a second line", tellScreen("\x1b[39m❯ \x1b[2m\x1b[0m", "\x1b[39m  and more"), true, true},
		{"a colour code that holds a 2", tellScreen("\x1b[38;5;2m❯ \x1b[38;2;2;2;2mtyped\x1b[0m"), true, true},
		{"dim then reset by 22", tellScreen("\x1b[39m❯ \x1b[2mhint\x1b[22mtyped"), true, true},
		{"a prompt that waits for a choice", " \x1b[38;5;246mDo you want to proceed?\x1b[39m\n" +
			" \x1b[38;5;153m❯\x1b[39m \x1b[38;5;246m1. \x1b[38;5;153mYes\x1b[39m\n" +
			"   \x1b[38;5;246m3. \x1b[39mNo\n\n \x1b[38;5;246mEsc to cancel\x1b[39m\n", false, false},
		{"no Claude at all", "mike@host b14 % \n", false, false},
	}
	for _, c := range cases {
		box, typed := inputBox(claudeProgram, c.screen)
		if box != c.box || typed != c.typed {
			t.Errorf("%s: box %v typed %v, want %v %v", c.name, box, typed, c.box, c.typed)
		}
	}
}

func TestTellSessionTypesOneLineOnlyIntoAnEmptyOrSuggestedBox(t *testing.T) {
	entry := docket.PageEntry{Item: "restart", ID: "q1", Kind: docket.KindQuestion, Bay: "loom/b7"}
	line := tellLine(entry, tellVerb([]string{"answer", "--", "restart", "q1", "yes"}))
	if line != "docket: restart q1 was answered on the status page. Run docket show restart and act on it." {
		t.Errorf("line: %q", line)
	}
	if got := tellVerb([]string{"reverse", "--", "restart", "d3", "no"}); got != "reversed" {
		t.Errorf("verb of reverse: %q", got)
	}
	find := func(ref string) (sessionPane, string) {
		if ref == "loom/b7" {
			return sessionPane{"%9", claudeProgram}, ""
		}
		return sessionPane{}, "no Claude process in the surface's pane"
	}
	run := func(screen string) (string, [][]string) {
		var calls [][]string
		tmux := func(args ...string) (string, error) {
			calls = append(calls, args)
			if args[0] == "capture-pane" {
				return screen, nil
			}
			return "", nil
		}
		return tellSession(entry.Bay, line, find, tmux), calls
	}

	got, calls := run(tellScreen("\x1b[39m❯ \x1b[2mmerge it\x1b[0m"))
	if got != "told the session in loom/b7" || len(calls) != 4 ||
		strings.Join(calls[2], " ") != "send-keys -t %9 -l -- "+line || strings.Join(calls[3], " ") != "send-keys -t %9 Enter" {
		t.Errorf("a suggested box: %q %v", got, calls)
	}
	got, calls = run(tellScreen("\x1b[39m❯ wait"))
	if !strings.Contains(got, "holds typed text") || len(calls) != 1 {
		t.Errorf("a typed box: %q %v", got, calls)
	}
	got, calls = run(" \x1b[38;5;153m❯\x1b[39m 1. Yes\n")
	if !strings.Contains(got, "waits on a prompt") || len(calls) != 1 {
		t.Errorf("a prompt: %q %v", got, calls)
	}
	if got := tellSession("loom/b8", line, find, nil); !strings.Contains(got, "no Claude process") {
		t.Errorf("a bay with no session: %q", got)
	}
	if got := tellSession("", line, find, nil); !strings.Contains(got, "records no bay") {
		t.Errorf("an entry with no bay: %q", got)
	}
	for _, c := range []struct {
		bay  string
		bays []string
		want string
	}{
		{"loom/b7", []string{"loom/b8"}, "loom/b7"},
		{"", []string{"loom/b8"}, "loom/b8"},
		{"", []string{"loom/b8", "loom/b9"}, ""},
		{"", nil, ""},
	} {
		if got := tellBay(docket.PageEntry{Bay: c.bay, ItemBays: c.bays}); got != c.want {
			t.Errorf("tellBay(%q, %v) = %q, want %q", c.bay, c.bays, got, c.want)
		}
	}
	failing := func(args ...string) (string, error) { return "", errors.New("no such pane") }
	if got := tellSession("loom/b7", line, find, failing); !strings.Contains(got, "no such pane") {
		t.Errorf("tmux fails: %q", got)
	}
}

func TestTypeIntoRefusesWhatIsNotWaitingForALine(t *testing.T) {
	run := func(screen, mode, line string) (string, bool, [][]string) {
		var calls [][]string
		tmux := func(args ...string) (string, error) {
			calls = append(calls, args)
			switch args[0] {
			case "capture-pane":
				return screen, nil
			case "display-message":
				return mode + "\n", nil
			}
			return "", nil
		}
		why, ok := typeInto(sessionPane{"%9", claudeProgram}, line, tmux)
		return why, ok, calls
	}
	empty := tellScreen("\x1b[39m❯ ")
	if why, ok, _ := run(empty, "1", "hello"); ok || !strings.Contains(why, "copy mode") {
		t.Errorf("copy mode: %v %q", ok, why)
	}
	normal := empty + "  -- NORMAL -- ⏵⏵ auto mode on\n"
	if why, ok, _ := run(normal, "0", "hello"); ok || !strings.Contains(why, "normal mode") {
		t.Errorf("vim normal mode: %v %q", ok, why)
	}
	if why, ok, _ := run(empty+"  -- VISUAL LINE -- ⏵⏵ auto mode on\n", "0", "hello"); ok || !strings.Contains(why, "visual line mode") {
		t.Errorf("vim visual line mode: %v %q", ok, why)
	}
	if _, ok, _ := run(empty+"  -- INSERT -- ⏵⏵ auto mode on\n", "0", "hello"); !ok {
		t.Error("insert mode was refused")
	}
	_, ok, calls := run(empty, "0", "-R dash first")
	if !ok || strings.Join(calls[2], " ") != "send-keys -t %9 -l -- -R dash first" {
		t.Errorf("a leading dash: %v %q", ok, calls)
	}
	_, ok, calls = run(empty, "0", "ends with a semicolon;")
	if !ok || calls[2][len(calls[2])-1] != `ends with a semicolon\;` {
		t.Errorf("a trailing semicolon: %v %q", ok, calls)
	}
}

func TestASessionThatFollowsTheItemIsNotTypedInto(t *testing.T) {
	entry := docket.PageEntry{Item: "restart", ID: "q1", Bay: "loom/b7"}
	for _, c := range []struct {
		name  string
		entry docket.PageEntry
		out   string
		err   error
		typed bool
	}{
		{"a follow in the bay", entry, `[{"bay": "bay/b2"}, {"bay": "loom/b7"}]`, nil, false},
		{"a follow in another bay", entry, `[{"bay": "bay/b2"}]`, nil, true},
		{"no follow", entry, `[]`, nil, true},
		{"a docket without follows", entry, "invalid choice: 'follows'", errors.New("exit status 2"), true},
		{"words that are not JSON", entry, "docket: odd", nil, true},
		{"a follow outside a bay, for an entry with no bay", docket.PageEntry{Item: "restart", ID: "q1"}, `[{"bay": ""}]`, nil, true},
	} {
		run := func(args ...string) (string, error) {
			if got := strings.Join(args, " "); got != "follows restart --json" {
				t.Errorf("%s: ran docket %s", c.name, got)
			}
			return c.out, c.err
		}
		typed := ""
		got := tellEntry(c.entry, []string{"answer", "restart", "q1"}, run, func(ref, line string) string {
			typed = ref + " " + line
			return "typed"
		})
		if c.typed != (typed != "") {
			t.Errorf("%s: typed %q", c.name, typed)
		}
		if c.typed && (got != "typed" || typed != c.entry.Bay+" "+tellLine(c.entry, "answered")) {
			t.Errorf("%s: %q, typed %q", c.name, got, typed)
		}
		if !c.typed && !strings.Contains(got, "loom/b7 follows restart") {
			t.Errorf("%s: %q", c.name, got)
		}
	}
}
