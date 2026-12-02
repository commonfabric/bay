package docketcheck

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/docket"
	"github.com/commonfabric/bay/internal/transcript"
)

var base = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

func ts(d time.Duration) string { return base.Add(d).Format(time.RFC3339) }

func closedAt(d time.Duration) *string { s := ts(d); return &s }

func items() map[string]docket.Item {
	return map[string]docket.Item{
		"restart": {Name: "restart", Status: "open",
			Sites: []docket.Site{{Kind: "bay", Ref: "loom/b7"}},
			Questions: []docket.Question{
				{ID: "q1", Text: "Restart now?", Bay: "loom/b7", Added: ts(-48 * time.Hour)},
				{ID: "q2", Text: "Which account?", Added: ts(-24 * time.Hour)},
				{ID: "q3", Text: "Old question", Bay: "loom/b7", Added: ts(-40 * 24 * time.Hour),
					Answered: closedAt(-30 * 24 * time.Hour), Answer: "yes"},
				{ID: "q4", Text: "Recent question", Bay: "loom/b7", Added: ts(-5 * 24 * time.Hour),
					Answered: closedAt(-2 * 24 * time.Hour), Answer: "no"},
				{ID: "d1", Kind: docket.KindDecision, Text: "A decision", Bay: "loom/b7", Added: ts(-time.Hour)},
				{ID: "t1", Kind: docket.KindTrial, Text: "Try it", Bay: "loom/b7", Added: ts(-12 * time.Hour)},
				{ID: "q5", Text: "From elsewhere", Bay: "loom/b9", Added: ts(-time.Hour)},
			}},
		"other": {Name: "other", Status: "open",
			Questions: []docket.Question{{ID: "q1", Text: "No bay, no site", Added: ts(-time.Hour)}}},
		"done": {Name: "done", Status: "closed",
			Sites:     []docket.Site{{Kind: "bay", Ref: "loom/b7"}},
			Questions: []docket.Question{{ID: "q1", Text: "On a closed item", Added: ts(-time.Hour)}}},
	}
}

func keys(entries []Entry) []string {
	var out []string
	for _, e := range entries {
		out = append(out, e.Key())
	}
	return out
}

func TestEntriesForKeepsTheBaysQuestionsAndTrials(t *testing.T) {
	got := strings.Join(keys(EntriesFor(items(), "loom/b7", nil, base)), ",")
	// Oldest first. q3 closed over two weeks ago, d1 is a decision, q5 came from another
	// bay, and the items "other" and "done" have no open site here.
	if want := "restart q4,restart q1,restart q2,restart t1"; got != want {
		t.Errorf("entries %q, want %q", got, want)
	}
	got = strings.Join(keys(EntriesFor(items(), "loom/b8", []string{"other"}, base)), ",")
	if want := "other q1"; got != want {
		t.Errorf("a linked item: %q, want %q", got, want)
	}
}

func TestInputListsEntriesPromptsAndTheLatestReply(t *testing.T) {
	entries := EntriesFor(items(), "loom/b7", nil, base)
	conv := transcript.Conversation{
		Prompts: []transcript.Prompt{
			{Timestamp: base.Add(-10 * 24 * time.Hour), Text: "an old message"},
			{Timestamp: base.Add(-time.Hour), Text: "yes,\nrestart it"},
		},
		LastReply: transcript.Prompt{Timestamp: base, Text: "Shall I merge?"},
	}
	in := Input(conv, entries)
	for _, want := range []string{
		"[restart q1] question (OPEN, ",
		"[restart q4] question (closed, answer: no, ",
		"- (2026-12-01 11:00) yes, restart it",
		"Shall I merge?",
	} {
		if !strings.Contains(in, want) {
			t.Errorf("input lacks %q:\n%s", want, in)
		}
	}
	if strings.Contains(in, "an old message") {
		t.Errorf("a message from before the oldest open entry is included:\n%s", in)
	}
	if got := Input(transcript.Conversation{}, nil); got != "" {
		t.Errorf("nothing to compare gave %q", got)
	}
}

func TestParseKeepsOnlyFindingsItCanVouchFor(t *testing.T) {
	entries := EntriesFor(items(), "loom/b7", nil, base)
	out := "Here you go:\n```json\n" + `{"findings":[
	  {"kind":"missing","text":"Merge it?","evidence":"Shall I merge?"},
	  {"kind":"missing","text":"text","evidence":"Which chats are affected?"},
	  {"kind":"answered","entry":"restart q1","evidence":"yes, restart it"},
	  {"kind":"answered","entry":"restart q4","evidence":"q4 is closed already"},
	  {"kind":"settled","entry":"nowhere q9","evidence":"not an entry"},
	  {"kind":"settled","entry":"restart q2","evidence":""},
	  {"kind":"odd","entry":"restart q2","evidence":"unknown kind"}
	]}` + "\n```"
	got, err := Parse(out, entries)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].Kind != Missing || got[1].Text != "Which chats are affected?" || got[2].Entry != "restart q1" {
		t.Errorf("findings: %+v", got)
	}
	if _, err := Parse("no object here", entries); err == nil {
		t.Error("an answer with no JSON was accepted")
	}
	if _, err := Parse("{not json}", entries); err == nil {
		t.Error("an answer with broken JSON was accepted")
	}
}

func TestCheckReusesTheReportWhileTheInputIsTheSame(t *testing.T) {
	calls := 0
	c := Checker{
		Dir: t.TempDir(),
		Summarize: func(ctx context.Context, prompt string) (string, error) {
			calls++
			return `{"findings":[{"kind":"answered","entry":"restart q1","evidence":"yes"}]}`, nil
		},
		Gather: func(string) transcript.Conversation {
			return transcript.Conversation{LastReply: transcript.Prompt{Timestamp: base, Text: "Restart?"}}
		},
		Now: func() time.Time { return base },
	}
	ctx := context.Background()
	r, fresh, err := c.Check(ctx, "loom/b7", "/w", nil, items(), false)
	if err != nil || !fresh || calls != 1 || len(r.Findings) != 1 {
		t.Fatalf("first check: %+v fresh %v calls %d err %v", r, fresh, calls, err)
	}
	if _, fresh, _ = c.Check(ctx, "loom/b7", "/w", nil, items(), false); fresh || calls != 1 {
		t.Errorf("an unchanged input was checked again: fresh %v calls %d", fresh, calls)
	}
	if _, fresh, _ = c.Check(ctx, "loom/b7", "/w", nil, items(), true); !fresh || calls != 2 {
		t.Errorf("force did not check again: fresh %v calls %d", fresh, calls)
	}
	all, err := c.LoadAll()
	if err != nil || len(all) != 1 || all[0].Bay != "loom/b7" {
		t.Errorf("LoadAll: %+v %v", all, err)
	}
	if _, err := os.Stat(filepath.Join(c.Dir, "loom", "b7.json")); err != nil {
		t.Errorf("the report is not kept at dock/bay.json: %v", err)
	}
}

func TestCheckOfABayWithNothingToCompareAsksNoModel(t *testing.T) {
	c := Checker{
		Dir:       t.TempDir(),
		Summarize: func(context.Context, string) (string, error) { t.Fatal("the model was asked"); return "", nil },
		Gather:    func(string) transcript.Conversation { return transcript.Conversation{} },
		Now:       func() time.Time { return base },
	}
	r, fresh, err := c.Check(context.Background(), "loom/b8", "/w", nil, items(), false)
	if err != nil || !fresh || len(r.Findings) != 0 || r.InputHash != "" {
		t.Errorf("report %+v fresh %v err %v", r, fresh, err)
	}
}

func TestTruncateKeepsWholeCharacters(t *testing.T) {
	if got := truncate("héllo wörld", 2); got != "h…" {
		t.Errorf("truncate: %q", got)
	}
	if got := truncate("short", 10); got != "short" {
		t.Errorf("truncate: %q", got)
	}
}

func TestCheckKeepsAnEmptyListOfFindingsAsAList(t *testing.T) {
	c := Checker{
		Dir:       t.TempDir(),
		Summarize: func(context.Context, string) (string, error) { return `{"findings":[]}`, nil },
		Gather: func(string) transcript.Conversation {
			return transcript.Conversation{LastReply: transcript.Prompt{Timestamp: base, Text: "Done."}}
		},
		Now: func() time.Time { return base },
	}
	if _, _, err := c.Check(context.Background(), "loom/b7", "/w", nil, items(), false); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(c.Dir, "loom", "b7.json"))
	if err != nil || !strings.Contains(string(data), `"findings": []`) {
		t.Errorf("kept report: %s %v", data, err)
	}
}
