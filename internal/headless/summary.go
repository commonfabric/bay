package headless

import (
	"cmp"
	"slices"
	"time"
)

// Summary adds up the rounds of one item that one agent directed.
type Summary struct {
	Item        string   `json:"item"` // "" for rounds that recorded none
	Lead        string   `json:"lead"` // "" when no agent of the bay started them
	Helpers     []Helper `json:"helpers"`
	Rounds      int      `json:"rounds"`
	Unfinished  int      `json:"unfinished"`  // waiting or running
	Corrections int      `json:"corrections"` // rounds that continue another
	NoResult    int      `json:"no_result"`   // see Record.noResult
	Seconds     int64    `json:"seconds"`     // from each program's start to its end
	Tokens      Tokens   `json:"tokens"`
	NoTokens    int      `json:"rounds_without_tokens"` // ended without reporting them
}

// Helper is an agent that did rounds, and in which role.
type Helper struct {
	Agent string `json:"agent"`
	Role  string `json:"role"`
}

// noResult reports whether the round ended without what it was for: it did
// not end as done, or it is an implement round that made no commit.
func (r Record) noResult() bool {
	if r.active() {
		return false
	}
	return r.State != Done || r.Implementation != nil && (r.ResultCommit == "" || r.ResultCommit == r.BaseCommit)
}

// Summarize adds up records by item and lead, in the order of their first
// rounds. itemName gives an item's name now for the one a round recorded.
// records are as TokensUsed wants them.
func Summarize(records []Record, itemName func(string) string) ([]Summary, error) {
	tokens, err := TokensUsed(records)
	if err != nil {
		return nil, err
	}
	summaries := []Summary{}
	for _, r := range records {
		item := itemName(r.Item)
		at := slices.IndexFunc(summaries, func(s Summary) bool { return s.Item == item && s.Lead == r.Lead })
		if at < 0 {
			at = len(summaries)
			summaries = append(summaries, Summary{Item: item, Lead: r.Lead, Helpers: []Helper{}})
		}
		s := &summaries[at]
		s.Rounds++
		if h := (Helper{cmp.Or(r.ModelLabel(), r.Program), r.RoundRole()}); !slices.Contains(s.Helpers, h) {
			s.Helpers = append(s.Helpers, h)
		}
		if r.Continues != "" {
			s.Corrections++
		}
		if r.noResult() {
			s.NoResult++
		}
		if r.Started != nil && r.Ended != nil {
			s.Seconds += int64(r.Ended.Sub(*r.Started).Round(time.Second) / time.Second)
		}
		used, ok := tokens[r.Number]
		s.Tokens = s.Tokens.Add(used)
		switch {
		case r.active():
			s.Unfinished++
		case !ok:
			s.NoTokens++
		}
	}
	return summaries, nil
}
