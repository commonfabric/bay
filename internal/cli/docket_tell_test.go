package cli

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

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
		found, box := findInputBox(claudeProgram, c.screen, 20)
		typed := found.text != ""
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
			return sessionPane{pane: "%9", program: claudeProgram}, ""
		}
		return sessionPane{}, "no Claude process in the surface's pane"
	}
	shortEcho(t)
	run := func(screen string) (string, *fakePane) {
		pane := &fakePane{width: 20, screen: screen, shows: func(text string) string { return tellScreen("\x1b[39m❯ " + text) }}
		return tellSession(entry.Bay, line, find, pane.tmux).Note, pane
	}

	got, pane := run(tellScreen("\x1b[39m❯ \x1b[2mmerge it\x1b[0m"))
	if got != "told the session in loom/b7" || pane.sent != line {
		t.Errorf("a suggested box: %q, sent %q", got, pane.sent)
	}
	got, pane = run(tellScreen("\x1b[39m❯ wait"))
	if !strings.Contains(got, "holds typed text") || pane.wrote() {
		t.Errorf("a typed box: %q %q", got, pane.calls)
	}
	got, pane = run(tellScreen("\x1b[39m❯ " + tellLine(docket.PageEntry{Item: "restart", ID: "d2"}, "reversed")))
	if !strings.Contains(got, "still holds an earlier line from a status page; send it or clear it there") || pane.wrote() {
		t.Errorf("an earlier line in the box: %q %q", got, pane.calls)
	}
	got, pane = run(" \x1b[38;5;153m❯\x1b[39m 1. Yes\n")
	if !strings.Contains(got, "waits on a prompt") || pane.wrote() {
		t.Errorf("a prompt: %q %q", got, pane.calls)
	}
	if got := tellSession("loom/b8", line, find, nil).Note; !strings.Contains(got, "no Claude process") {
		t.Errorf("a bay with no session: %q", got)
	}
	if got := tellSession("", line, find, nil).Note; !strings.Contains(got, "records no bay") {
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
	several := func(string) (sessionPane, string) {
		return sessionPane{pane: "%9", program: claudeProgram, surface: "shell"}, ""
	}
	pane = &fakePane{width: 20, screen: tellScreen("❯ "), shows: func(text string) string { return tellScreen("❯ " + text) }}
	if got := tellSession("loom/b7", line, several, pane.tmux).Note; got != "told the session in loom/b7 (surface shell)" {
		t.Errorf("several agents in the bay: %q", got)
	}
	pane = &fakePane{width: 20, screen: tellScreen("❯ "), shows: func(text string) string { return tellScreen("❯ wait " + text) }}
	if got := tellSession("loom/b7", line, several, pane.tmux).Note; !strings.HasPrefix(got, "the session in loom/b7 (surface shell): "+lineLeft) || pane.sent != "" {
		t.Errorf("a line left in the box: %q, sent %q", got, pane.sent)
	}
	failing := func(args ...string) (string, error) { return "", errors.New("no such pane") }
	if got := tellSession("loom/b7", line, find, failing).Note; !strings.Contains(got, "no such pane") {
		t.Errorf("tmux fails: %q", got)
	}
}

func TestTypeIntoRefusesAnyVimModeButInsert(t *testing.T) {
	shortEcho(t)
	for footer, why := range map[string]string{
		"  -- NORMAL -- ⏵⏵ auto mode on\n":      "normal mode",
		"  -- VISUAL LINE -- ⏵⏵ auto mode on\n": "visual line mode",
		"  -- INSERT -- ⏵⏵ auto mode on\n":      "",
	} {
		pane := &fakePane{width: 20, screen: tellScreen("\x1b[39m❯ ") + footer,
			shows: func(text string) string { return tellScreen("\x1b[39m❯ " + text) }}
		r := typeInto(sessionPane{pane: "%9", program: claudeProgram}, "hello", pane.tmux)
		if r.OK != (why == "") || r.Unsure || !strings.Contains(r.Note, why) || pane.wrote() != r.OK {
			t.Errorf("%q: %+v %q", footer, r, pane.calls)
		}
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
		r := tellEntry(c.entry, []string{"answer", "restart", "q1"}, run, func(ref, line string) tellResult {
			typed = ref + " " + line
			return tellResult{OK: true, Note: "typed"}
		})
		got := r.Note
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

func TestAFollowsThatDidNotFinishIsNotTakenForNoFollow(t *testing.T) {
	bin := t.TempDir()
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	script := func(text string) {
		if err := os.WriteFile(filepath.Join(bin, "docket"), []byte("#!/bin/sh\n"+text+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		name, script string
		typed        bool
	}{
		{"it is ended by a signal", "kill -9 $$", false},
		{"it is too old to know", "exit 2", true},
		{"nobody follows", "echo '[]'", true},
	} {
		script(c.script)
		typed := false
		r := tellEntry(docket.PageEntry{Item: "restart", ID: "q1", Bay: "loom/b7"}, []string{"answer"}, runDocket, func(ref, line string) tellResult {
			typed = true
			return tellResult{OK: true}
		})
		if typed != c.typed || r.OK != c.typed || r.Unsure == c.typed || !c.typed && !strings.Contains(r.Note, "not known whether") {
			t.Errorf("%s: typed %v, %+v", c.name, typed, r)
		}
	}
}

func TestTellCommandsRunInTheirOwnGroupForALimitedTime(t *testing.T) {
	bin := t.TempDir()
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	// With a data folder that is not the account's, tellTmux first asks tmux
	// whose bays its server has. The stand-in answers that no server runs,
	// and runs text for the command that tellTmux was given.
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	const noServer = `[ "$1" = list-sessions ] && { echo "no server running" >&2; exit 1; }`
	write := func(text string) {
		for _, name := range []string{"docket", "tmux"} {
			if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+noServer+"\n"+text+"\n"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
	}
	write("echo $$ $(ps -o pgid= -p $$)")
	for name, run := range map[string]tmuxRunner{"docket": runDocket, "tmux": tellTmux} {
		out, err := run("show")
		if f := strings.Fields(out); err != nil || len(f) != 2 || f[0] != f[1] {
			t.Errorf("%s: process and group %q, %v", name, out, err)
		}
	}
	// A child that holds the output open ends with its group.
	write("sleep 30 & echo $! > " + bin + "/child; wait")
	old := tellTimeout
	tellTimeout = 500 * time.Millisecond
	t.Cleanup(func() { tellTimeout = old })
	began := time.Now()
	if _, err := tellTmux("paste-buffer"); !unfinished(err) || time.Since(began) > 10*time.Second {
		t.Errorf("a tmux that hangs: %v after %s", err, time.Since(began))
	}
	data, _ := os.ReadFile(filepath.Join(bin, "child"))
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(5 * time.Second); processRunning(pid); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("its child still runs")
		}
	}
}
