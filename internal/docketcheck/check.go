// Package docketcheck compares what a bay's agent session says with the
// docket entries for that bay, and reports where they differ. It reads
// transcripts and docket's files and writes only its own reports; it never
// changes docket.
//
// Three kinds of difference are reported:
//
//   - missing: the agent's latest reply asks the person for a decision, a
//     review or a go-ahead that no open entry records;
//   - answered: a message from the person in the session answers an entry
//     that docket still holds open;
//   - settled: the session shows that an open entry no longer needs an
//     answer.
//
// A model makes the comparison, so a report can be wrong. Each finding
// carries a quotation from the session as its evidence.
package docketcheck

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/commonfabric/bay/internal/docket"
	"github.com/commonfabric/bay/internal/transcript"
)

// Finding kinds.
const (
	Missing  = "missing"
	Answered = "answered"
	Settled  = "settled"
)

const (
	maxReplyLen   = 3000
	maxPromptLen  = 400
	maxPrompts    = 20
	maxEntryLen   = 600
	recentClosed  = 14 * 24 * time.Hour
	promptsBefore = 24 * time.Hour
)

// Entry is a docket entry as the check sees it.
type Entry struct {
	Item   string
	ID     string
	Kind   string
	Text   string
	Added  time.Time
	Open   bool
	Answer string // for a closed entry, its answer or the reason it closed
}

// Key names the entry across items, as "item id".
func (e Entry) Key() string { return e.Item + " " + e.ID }

// Finding is one difference between the session and docket.
type Finding struct {
	Kind     string `json:"kind"`
	Entry    string `json:"entry,omitempty"` // "item id" for answered and settled
	Text     string `json:"text,omitempty"`  // for missing, the question the reply asks
	Evidence string `json:"evidence"`        // a quotation from the session
}

// Report is the result of one check of one bay.
type Report struct {
	Bay       string    `json:"bay"`
	CheckedAt time.Time `json:"checked_at"`
	InputHash string    `json:"input_hash"`
	Findings  []Finding `json:"findings"`
}

// EntriesFor lists the entries that belong to the bay ref: those asked from
// it, and those that record no bay on an open item the bay works on, which
// is an item that lists the bay as a site or one named in linked. Alerts and decisions are left out; they do not wait on the session.
// Closed entries are kept only when they closed in the last two weeks.
func EntriesFor(items map[string]docket.Item, ref string, linked []string, now time.Time) []Entry {
	var out []Entry
	for _, item := range items {
		site := item.Status == "open" && (slices.Contains(item.BayRefs(), ref) || slices.Contains(linked, item.Name))
		for _, q := range item.Questions {
			kind := q.KindOf()
			if kind != docket.KindQuestion && kind != docket.KindTrial {
				continue
			}
			if q.Bay != ref && !(q.Bay == "" && site) {
				continue
			}
			e := Entry{Item: item.Name, ID: q.ID, Kind: kind, Text: q.FullText(), Added: parseTime(q.Added), Open: q.Open()}
			if !e.Open {
				closed := parseTime(*q.Answered)
				if closed.IsZero() || now.Sub(closed) > recentClosed {
					continue
				}
				e.Answer = q.Answer
			}
			out = append(out, e)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].Added.Equal(out[j].Added) {
			return out[i].Added.Before(out[j].Added)
		}
		return out[i].Key() < out[j].Key()
	})
	return out
}

// Input assembles what the model reads: the entries, the person's messages
// since shortly before the oldest open entry, and the agent's latest reply.
// It is "" when there is nothing to compare: no reply and no open entry.
func Input(conv transcript.Conversation, entries []Entry) string {
	var open []Entry
	for _, e := range entries {
		if e.Open {
			open = append(open, e)
		}
	}
	if conv.LastReply.Text == "" && len(open) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("=== Docket entries for this workspace ===\n")
	if len(entries) == 0 {
		b.WriteString("(none)\n")
	}
	for _, e := range entries {
		state := "OPEN"
		if !e.Open {
			state = "closed, answer: " + oneLine(truncate(e.Answer, maxEntryLen))
		}
		fmt.Fprintf(&b, "- [%s] %s (%s, %s): %s\n", e.Key(), e.Kind, state, e.Added.Format("2006-01-02"),
			oneLine(truncate(e.Text, maxEntryLen)))
	}
	since := time.Time{}
	if len(open) > 0 && !open[0].Added.IsZero() {
		since = open[0].Added.Add(-promptsBefore)
	}
	var prompts []transcript.Prompt
	for _, p := range conv.Prompts {
		if since.IsZero() || p.Timestamp.IsZero() || !p.Timestamp.Before(since) {
			prompts = append(prompts, p)
		}
	}
	if len(prompts) > maxPrompts {
		prompts = prompts[len(prompts)-maxPrompts:]
	}
	b.WriteString("\n=== The person's messages in the session, oldest first ===\n")
	if len(prompts) == 0 {
		b.WriteString("(none)\n")
	}
	for _, p := range prompts {
		fmt.Fprintf(&b, "- (%s) %s\n", p.Timestamp.Format("2006-01-02 15:04"), oneLine(truncate(p.Text, maxPromptLen)))
	}
	b.WriteString("\n=== The agent's latest reply ===\n")
	if conv.LastReply.Text == "" {
		b.WriteString("(none)\n")
	} else {
		fmt.Fprintf(&b, "(%s)\n%s\n", conv.LastReply.Timestamp.Format("2006-01-02 15:04"), truncate(conv.LastReply.Text, maxReplyLen))
	}
	return b.String()
}

// Instruction tells the model what to compare and how to answer.
const Instruction = `You compare an agent's work session with the list of open questions the agent recorded for a person in a tracker called docket. Report only real differences, each with a short exact quotation from the session as evidence. Report nothing you cannot quote. When in doubt, report nothing.

Kinds of difference:
- "missing": the agent's latest reply asks the person for a decision, a review, an answer or a go-ahead, and no OPEN docket entry asks for the same thing. The reply must ask the person for something. An opinion, a plan, a status report, or a statement that nothing needs an answer is not a request. A request is NOT missing when an OPEN entry asks for it, even in other words or as one part of a longer entry, or when the reply names the entry (such as "q2" or "docket q2"). Give the request in one line as "text".
- "answered": one of the person's own messages, quoted, gives the answer an OPEN entry asks for. Events such as a merge or a passing check are not answers.
- "settled": the session shows that an OPEN entry no longer needs any answer at all, for example everything it asked about was done or dropped. An entry of which only a part is done is not settled.

For "answered" and "settled", give the entry as "entry", exactly as shown in brackets, such as "loom-ci q2".

Answer with JSON only, no code fences, in this form:
{"findings":[{"kind":"missing","text":"<the request, in one line>","evidence":"<exact quotation>"},{"kind":"answered","entry":"item q1","evidence":"<exact quotation>"}]}
With no differences, answer {"findings":[]}.`

// Parse reads the model's answer. It accepts a JSON object, possibly inside
// a code fence or after some text, and drops findings of unknown kinds or
// without evidence. An answer that names an entry not given is dropped.
func Parse(out string, entries []Entry) ([]Finding, error) {
	start, end := strings.Index(out, "{"), strings.LastIndex(out, "}")
	if start < 0 || end < start {
		return nil, fmt.Errorf("the answer holds no JSON object: %q", truncate(out, 200))
	}
	var parsed struct {
		Findings []Finding `json:"findings"`
	}
	if err := json.Unmarshal([]byte(out[start:end+1]), &parsed); err != nil {
		return nil, fmt.Errorf("the answer is not the JSON asked for: %w", err)
	}
	known := map[string]bool{}
	for _, e := range entries {
		if e.Open {
			known[e.Key()] = true
		}
	}
	var findings []Finding
	for _, f := range parsed.Findings {
		f.Evidence = strings.TrimSpace(f.Evidence)
		if f.Evidence == "" {
			continue
		}
		switch f.Kind {
		case Missing:
			f.Text = strings.TrimSpace(f.Text)
			if placeholder(f.Text) {
				f.Text = f.Evidence
			}
			f.Entry = ""
		case Answered, Settled:
			if !known[strings.TrimSpace(f.Entry)] {
				continue
			}
			f.Entry = strings.TrimSpace(f.Entry)
		default:
			continue
		}
		findings = append(findings, f)
	}
	return findings, nil
}

// Checker runs checks and keeps their reports in Dir.
type Checker struct {
	Dir       string
	Summarize func(ctx context.Context, prompt string) (string, error)
	Gather    func(cwd string) transcript.Conversation
	Now       func() time.Time
}

// Check compares the bay ref, whose worktree is at path, with docket.
// linked names the items the bay works on by bay's own record. When
// the input is the same as at the last check, it returns the stored report
// and fresh is false, without asking the model again.
func (c Checker) Check(ctx context.Context, ref, path string, linked []string, items map[string]docket.Item, force bool) (r Report, fresh bool, err error) {
	now := c.now()
	entries := EntriesFor(items, ref, linked, now)
	input := Input(c.Gather(path), entries)
	hash := ""
	if input != "" {
		sum := sha256.Sum256([]byte(input))
		hash = hex.EncodeToString(sum[:])
	}
	if old, ok := c.Load(ref); ok && old.InputHash == hash && !force {
		return old, false, nil
	}
	r = Report{Bay: ref, CheckedAt: now, InputHash: hash, Findings: []Finding{}}
	if input != "" {
		out, err := c.Summarize(ctx, Instruction+"\n\n"+input)
		if err != nil {
			return Report{}, false, err
		}
		found, err := Parse(out, entries)
		if err != nil {
			return Report{}, false, err
		}
		if found != nil {
			r.Findings = found
		}
	}
	return r, true, c.save(r)
}

// Load returns the stored report for the bay ref.
func (c Checker) Load(ref string) (Report, bool) {
	data, err := os.ReadFile(c.path(ref))
	if err != nil {
		return Report{}, false
	}
	var r Report
	if json.Unmarshal(data, &r) != nil {
		return Report{}, false
	}
	return r, true
}

// LoadAll returns every stored report, ordered by bay.
func (c Checker) LoadAll() ([]Report, error) {
	var out []Report
	err := filepath.WalkDir(c.Dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return filepath.SkipDir
			}
			return err
		}
		if d.IsDir() || filepath.Ext(p) != ".json" {
			return nil
		}
		rel, _ := filepath.Rel(c.Dir, strings.TrimSuffix(p, ".json"))
		if r, ok := c.Load(filepath.ToSlash(rel)); ok {
			out = append(out, r)
		}
		return nil
	})
	sort.Slice(out, func(i, j int) bool { return out[i].Bay < out[j].Bay })
	return out, err
}

func (c Checker) save(r Report) error {
	path := c.path(r.Bay)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(r, "", " ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// path is where the report for "dock/bay" is kept: Dir/dock/bay.json.
func (c Checker) path(ref string) string {
	return filepath.Join(c.Dir, filepath.FromSlash(ref)+".json")
}

func (c Checker) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

func parseTime(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}
	}
	return t
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8Start(s[n]) {
		n--
	}
	return s[:n] + "…"
}

func utf8Start(b byte) bool { return b&0xC0 != 0x80 }

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// placeholder reports whether text is empty or is one of the words a model
// copies from the answer format instead of giving the request.
func placeholder(text string) bool {
	switch strings.ToLower(strings.Trim(text, ".<> ")) {
	case "", "text", "the request", "the request, in one line":
		return true
	}
	return false
}
