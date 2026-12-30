package headless

import (
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

// finished returns a round with the given events that ran for a minute.
func finished(t *testing.T, number int, program, conversation, events string) Record {
	t.Helper()
	path := filepath.Join(t.TempDir(), "events.jsonl")
	if err := os.WriteFile(path, []byte(events), 0o600); err != nil {
		t.Fatal(err)
	}
	started := time.Date(2026, 12, 1, 20, 0, 0, 0, time.UTC)
	ended := started.Add(time.Minute)
	return Record{Number: number, Program: program, Role: Review, State: Done, ConversationID: conversation,
		EventsPath: path, Started: &started, Ended: &ended}
}

func TestTokensUsedCountsAConversationOnce(t *testing.T) {
	t.Parallel()
	first := finished(t, 1, "codex", "a", `{"type":"turn.completed","usage":{"input_tokens":100,"cached_input_tokens":60,"output_tokens":10}}`)
	other := finished(t, 2, "codex", "b", "not JSON\n"+`{"type":"turn.completed","usage":{"input_tokens":7,"cached_input_tokens":0,"output_tokens":1}}`)
	stopped := finished(t, 3, "codex", "a", `{"type":"thread.started","thread_id":"a"}`)
	stopped.State, stopped.Continues = Stopped, "r1"
	last := finished(t, 4, "codex", "a", `{"type":"turn.completed","usage":{"input_tokens":250,"cached_input_tokens":160,"output_tokens":30}}`)
	last.Continues = "r3"
	claude := finished(t, 5, "claude", "c", `{"type":"result","usage":{"input_tokens":3,"cache_read_input_tokens":40,"cache_creation_input_tokens":5,"output_tokens":9}}`)
	missing := finished(t, 6, "codex", "", "")
	missing.EventsPath += ".gone"

	got, err := TokensUsed([]Record{first, other, stopped, last, claude, missing})
	want := map[int]Tokens{1: {100, 60, 10}, 2: {7, 0, 1}, 4: {150, 100, 20}, 5: {48, 40, 9}}
	if err != nil || !maps.Equal(got, want) {
		t.Errorf("TokensUsed = %v, %v; want %v", got, err, want)
	}
}

func TestSummarizeGroupsByItemAndLead(t *testing.T) {
	t.Parallel()
	usage := `{"type":"turn.completed","usage":{"input_tokens":10,"cached_input_tokens":6,"output_tokens":1}}`
	round := func(number int, item, lead string, change func(*Record)) Record {
		r := finished(t, number, "codex", "", usage)
		r.Item, r.Lead, r.Agent = item, lead, "astra"
		if change != nil {
			change(&r)
		}
		return r
	}
	implement := func(result string) func(*Record) {
		return func(r *Record) {
			r.Role, r.Implementation = Implement, &Implementation{BaseCommit: "base", ResultCommit: result}
		}
	}
	got, err := Summarize([]Record{
		round(1, "old-name", "neon-astra", implement("made")),
		round(2, "other", "", nil),
		round(3, "item", "neon-astra", implement("base")),
		round(4, "item", "neon-astra", func(r *Record) { r.State, r.EventsPath = Failed, r.EventsPath+".gone" }),
		round(5, "item", "claude", func(r *Record) { r.State, r.Ended, r.EventsPath = Running, nil, r.EventsPath+".gone" }),
	}, func(name string) string {
		if name == "old-name" {
			return "item"
		}
		return name
	})
	want := []Summary{
		{Item: "item", Lead: "neon-astra", Helpers: []Helper{{"astra", Implement}, {"astra", Review}}, Rounds: 3, NoResult: 2, Seconds: 180, Tokens: Tokens{20, 12, 2}, NoTokens: 1},
		{Item: "other", Helpers: []Helper{{"astra", Review}}, Rounds: 1, Seconds: 60, Tokens: Tokens{10, 6, 1}},
		{Item: "item", Lead: "claude", Helpers: []Helper{{"astra", Review}}, Rounds: 1, Unfinished: 1},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("Summarize = %+v, %v; want %+v", got, err, want)
	}
}
