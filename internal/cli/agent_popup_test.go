package cli

import (
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/commonfabric/bay/internal/config"
)

func ptr(s string) *string { return &s }

func popupConfig() *config.Config {
	return &config.Config{Agents: map[string]config.AgentConfig{
		"neon": {Extends: "antigravity", Key: ptr("n"), Helpers: map[string][]string{"implement": {"codex"}}},
	}}
}

func TestAgentPopupListsAgentsAndTheirLetters(t *testing.T) {
	p := agentPopupOf(popupConfig(), "opus", map[string]string{"antigravity": "no quota reading"})
	text := strings.Join(p.menu().Lines(66, 18), "\n")
	for _, want := range []string{"o  opus", "claude  ", "  default\n", "  no quota reading\n", "n  neon", "antigravity, the program's ow…  no quota reading", "others (2)", "b  new bay"} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in:\n%s", want, text)
		}
	}
	if p.rows[0].Key != "o" {
		t.Errorf("the default is not first: %v", p.rows)
	}
}

func TestAgentPopupKeys(t *testing.T) {
	for keys, want := range map[string]string{
		"n":       "agent neon --pane --with-item",
		"N":       "agent neon --pane",
		"q o":     "agent opus --pane --with-item",
		"b x":     "new -q --agent=codex",
		"b X":     "",
		"h c":     "agent claude --bay home",
		"h enter": "home",
		"h s":     "shell --bay home",
		"h e":     "edit --bay home",
		"enter":   "",
		"s":       "",
	} {
		p := agentPopupOf(popupConfig(), "opus", nil)
		for _, k := range strings.Fields(keys) {
			p.press(k)
		}
		if got := strings.Join(p.args, " "); got != want || p.done != (want != "") {
			t.Errorf("%s: %q, done %v; want %q", keys, got, p.done, want)
		}
	}
	p := agentPopupOf(popupConfig(), "opus", nil)
	if p.press(""); !p.done || p.args != nil || p.others {
		t.Errorf("Escape: %+v", p)
	}
	p = agentPopupOf(popupConfig(), "opus", nil)
	if p.press("/"); !p.done || !p.others {
		t.Errorf("/: %+v", p)
	}
}

func TestAgentPopupGivesALetterToTheAgentThatHasIt(t *testing.T) {
	cfg := popupConfig()
	cfg.Agents["big"] = config.AgentConfig{Extends: "claude", Key: ptr("b")}
	p := agentPopupOf(cfg, "opus", nil)
	if text := strings.Join(p.menu().Foot, " "); strings.Contains(text, "new bay") {
		t.Errorf("foot = %q", text)
	}
	if p.press("b"); !slices.Equal(p.args, []string{"agent", "big", "--pane", "--with-item"}) {
		t.Errorf("args = %v", p.args)
	}
}

func TestTheViewOpensThePopupInPlaceOfTheChord(t *testing.T) {
	found := false
	for _, k := range viewBayKeys() {
		if k.Table != "" {
			t.Errorf("the view binds the chord key %s %s", k.Table, k.Key)
		}
		if k.Key == "M-o" {
			found = k.Command == agentPopupCommand && k.Verb == agentPopupVerb && !k.Tmux
		}
	}
	if !found {
		t.Error("Option+o does not open the popup")
	}
}

func TestRunChosenTellsWhyAnAgentHasNoItem(t *testing.T) {
	const script = "echo opened; echo 'config warning: a' >&2; echo 'bay: starting the agent under login b' >&2; echo \"$1\" >&2; exit $2"
	for _, c := range []struct{ line, exit, flag, want string }{
		{"no item", "0", "--with-item", "no item"},
		{"", "0", "--with-item", ""},
		{"a note", "0", "--pane", ""},
		{"Error: closed", "1", "--with-item", "opened\nbay: starting the agent under login b\nError: closed"},
	} {
		if got := runChosen(exec.Command("sh", "-c", script, "sh", c.line, c.exit, c.flag)); got != c.want {
			t.Errorf("%+v: got %q", c, got)
		}
	}
	if runChosen(exec.Command("/no/such/program")) == "" {
		t.Error("a program that cannot run is not told")
	}
}

func TestFailureInLeavesTheWarningsOut(t *testing.T) {
	if got := failureIn("config warning: a\nconfig warning: b\nError: no such bay\nTry again.\n"); got != "no such bay\nTry again." {
		t.Errorf("got %q", got)
	}
}
