package docket

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/headless"
)

func roundText(lines []Line) string {
	var b strings.Builder
	for _, l := range lines {
		b.WriteString(l.String() + "\n")
	}
	return b.String()
}

func TestRoundPageShowsWhatTheAgentDidAndThenTheResult(t *testing.T) {
	now := time.Now()
	started := now.Add(-4 * time.Minute)
	src := RoundSource{
		Round: headless.Record{Number: 3, Program: "codex", Model: "gpt-x", Agent: "astra", Role: headless.Implement, Dock: "bay", BayID: "b7",
			State: headless.Running, Started: &started, Continues: "r2"},
		Brief: "one\ntwo\nthree\nfour\nfive\nsix\n",
		Steps: []headless.Step{
			{Kind: headless.StepMessage, Text: "I will test it."},
			{Kind: headless.StepCommand, Text: "go vet", Output: "a\nb\nc\nd\ne\n\x1b[31mred\x1b[0m\tend\r\n", Failed: true},
			{Kind: headless.StepCommand, Text: "go test", Running: true},
		},
		Now: now,
	}
	got := roundText(RoundPage(src, 80))
	for _, want := range []string{"r3 implement astra running 4m", "bay/b7 · codex · gpt-x · continues r2", "  four\n  … 2 more lines; b shows them",
		"  I will test it.\n", "  $ go vet  failed\n      …\n      b\n", "      red    end\n", "  $ go test  running"} {
		if !strings.Contains(got, want) {
			t.Errorf("the running page lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "Result") {
		t.Errorf("a running round has a result:\n%s", got)
	}

	src.Round.State, src.Round.Ended, src.Round.Error = headless.Failed, &now, "exit status 1"
	src.Result, src.Commits, src.Stderr, src.WholeBrief = "partial", "no commits", "it broke\n", true
	got = roundText(RoundPage(src, 80))
	last := -1
	for _, want := range []string{"failed 0s ago", "exit status 1", "Result\n  partial", "Commits\n  no commits", "it broke", "  six\n", "What it did"} {
		at := strings.Index(got, want)
		if at <= last {
			t.Errorf("%q is missing or out of order:\n%s", want, got)
		}
		last = at
	}
	if strings.Contains(got, "go test  running") {
		t.Errorf("a step runs in a round that ended:\n%s", got)
	}
}

func TestRoundViewFollowsARunningRoundAndGoesToTheResult(t *testing.T) {
	lines := func(n int) []Line {
		var out []Line
		for k := range n {
			out = append(out, Line{Spans: []Span{{fmt.Sprintf("line %d", k), ""}}})
		}
		return out
	}
	running := headless.Record{Number: 1, Program: "codex", ConversationID: "c", State: headless.Running}
	v := &RoundView{}
	first := func() string { return v.Render(80, 6)[0].String() }
	v.SetPage(running, lines(20))
	if got := first(); got != "line 15" {
		t.Errorf("the page starts at %q, not at its end", got)
	}
	v.SetPage(running, lines(30))
	if got := first(); got != "line 25" {
		t.Errorf("the page did not follow: %q", got)
	}
	v.Key("k")
	v.SetPage(running, lines(40))
	if got := first(); got != "line 24" {
		t.Errorf("a page scrolled up moved to %q", got)
	}
	if a := v.Key("o"); a != RoundNone || !strings.Contains(v.Render(80, 6)[5].String(), "still running") {
		t.Errorf("o on a running round: action %v", a)
	}
	v.Key("G")
	done := running
	done.State = headless.Done
	v.SetPage(done, lines(40))
	if got := first(); got != "line 0" {
		t.Errorf("a round that ended is shown from %q", got)
	}
	if a := v.Key("o"); a != RoundOpen {
		t.Errorf("o on a finished round: action %v", a)
	}
	done.Program = "claude"
	v.SetPage(done, lines(3))
	if a := v.Key("o"); a != RoundNone || !strings.Contains(v.Render(80, 6)[5].String(), "only Codex keeps") {
		t.Errorf("o on a Claude round: action %v", a)
	}
}
