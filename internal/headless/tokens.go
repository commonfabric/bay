package headless

import (
	"bufio"
	"encoding/json"
	"errors"
	"os"
)

// Tokens counts the tokens a program reports. Input includes CachedInput,
// the part that the provider read from its cache.
type Tokens struct {
	Input       int64 `json:"input"`
	CachedInput int64 `json:"cached_input"`
	Output      int64 `json:"output"`
}

// Add returns the sum of t and u.
func (t Tokens) Add(u Tokens) Tokens {
	return Tokens{t.Input + u.Input, t.CachedInput + u.CachedInput, t.Output + u.Output}
}

func (t Tokens) minus(u Tokens) Tokens {
	return Tokens{t.Input - u.Input, t.CachedInput - u.CachedInput, t.Output - u.Output}
}

// TokensUsed returns the tokens of each round that reported them, by round
// number. records are in number order and hold every round of each
// conversation in them.
//
// The count that a continued round reports covers its whole conversation, so
// the count of the conversation's rounds before it is taken off. The tokens
// of a round that ended without a report are therefore in the next round of
// its conversation that has one.
func TokensUsed(records []Record) (map[int]Tokens, error) {
	used := map[int]Tokens{}
	reported := map[string]Tokens{}
	for _, r := range records {
		total, ok, err := r.reportedTokens()
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		used[r.Number] = total
		if r.ConversationID == "" {
			continue
		}
		if r.Continues != "" {
			used[r.Number] = total.minus(reported[r.ConversationID])
		}
		reported[r.ConversationID] = total
	}
	return used, nil
}

// reportedTokens returns the last count in the round's events. ok is false
// when they hold none.
func (r Record) reportedTokens() (last Tokens, ok bool, err error) {
	adapter, err := programAdapter(r.Program)
	if err != nil {
		return last, false, nil
	}
	events, err := os.Open(r.EventsPath)
	if errors.Is(err, os.ErrNotExist) {
		return last, false, nil
	}
	if err != nil {
		return last, false, err
	}
	defer events.Close()
	scanner := bufio.NewScanner(events)
	scanner.Buffer(nil, maxEvent)
	for scanner.Scan() {
		if t, found := adapter.tokens(scanner.Bytes()); found {
			last, ok = t, true
		}
	}
	return last, ok, scanner.Err()
}

func (codexAdapter) tokens(line []byte) (Tokens, bool) {
	var event struct {
		Type  string `json:"type"`
		Usage *struct {
			Input  int64 `json:"input_tokens"`
			Cached int64 `json:"cached_input_tokens"`
			Output int64 `json:"output_tokens"`
		} `json:"usage"`
	}
	if json.Unmarshal(line, &event) != nil || event.Type != "turn.completed" || event.Usage == nil {
		return Tokens{}, false
	}
	return Tokens{event.Usage.Input, event.Usage.Cached, event.Usage.Output}, true
}

// tokens adds up Claude's input counts, which leave out what was read from
// or written to the cache.
func (claudeAdapter) tokens(line []byte) (Tokens, bool) {
	var event struct {
		Type  string `json:"type"`
		Usage *struct {
			Input      int64 `json:"input_tokens"`
			CacheRead  int64 `json:"cache_read_input_tokens"`
			CacheWrite int64 `json:"cache_creation_input_tokens"`
			Output     int64 `json:"output_tokens"`
		} `json:"usage"`
	}
	if json.Unmarshal(line, &event) != nil || event.Type != "result" || event.Usage == nil {
		return Tokens{}, false
	}
	u := event.Usage
	return Tokens{u.Input + u.CacheRead + u.CacheWrite, u.CacheRead, u.Output}, true
}
