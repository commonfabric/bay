package docket

import (
	"regexp"
	"sort"
	"strings"
)

// Parts are the parts of a question's text. Docket stores a question as
// one text, in which the asker names the context, the options and the
// recommendation.
type Parts struct {
	Ask            string   // what is being decided: the text before the first named part
	Context        string   // what is needed to decide
	Options        []string // the options, one each
	Recommendation string
	// Lacks names the parts docket asks for that the text does not give:
	// "context", "options", "a recommendation", "a confidence".
	Lacks []string
}

// The places where a named part of a question begins: at the start of the
// text, or after the end of a sentence.
var (
	partStarts = []struct {
		name string
		re   *regexp.Regexp
	}{
		{"context", regexp.MustCompile(`(?i)(?:^|[.?!;\n]\s*)(context\s*:)`)},
		{"options", regexp.MustCompile(`(?i)(?:^|[.?!;\n]\s*)(options?\s*:)`)},
		{"recommendation", regexp.MustCompile(`(?i)(?:^|[.?!;\n]\s*)((?:recommendation|recommended|recommend|i recommend|we recommend)\b\s*:?)`)},
	}
	optionStart = regexp.MustCompile(`(?:^|\s)(\((?:[a-z]|[0-9])\)\s)`)

	// What docket ask looks for in a question, part by part.
	partGiven = []struct {
		name string
		re   *regexp.Regexp
	}{
		{"context", regexp.MustCompile(`(?i)\bcontext\b`)},
		{"options", regexp.MustCompile(`(?is)\boptions?\b|\(a\).*\(b\)`)},
		{"a recommendation", regexp.MustCompile(`(?i)\brecommend`)},
		{"a confidence", regexp.MustCompile(`(?i)\b(low|medium|high)\b[ ,-]*confidence|confidence\b\W*(low|medium|high)\b|split recommendation`)},
	}
)

// QuestionParts divides a question's text into its parts. A part the text
// does not name is empty, and a text that names none is all Ask.
func QuestionParts(text string) Parts {
	type start struct {
		name     string
		at, body int // where the part's name begins, and where its text begins
	}
	var starts []start
	for _, p := range partStarts {
		if m := p.re.FindStringSubmatchIndex(text); m != nil {
			starts = append(starts, start{p.name, m[2], m[3]})
		}
	}
	sort.Slice(starts, func(i, j int) bool { return starts[i].at < starts[j].at })
	parts := Parts{Ask: strings.TrimSpace(text)}
	for k, s := range starts {
		if k == 0 {
			parts.Ask = strings.TrimSpace(text[:s.at])
		}
		end := len(text)
		if k+1 < len(starts) {
			end = starts[k+1].at
		}
		body := strings.TrimSpace(text[s.body:end])
		switch s.name {
		case "context":
			parts.Context = body
		case "options":
			parts.Options = splitOptions(body)
		case "recommendation":
			parts.Recommendation = body
		}
	}
	for _, p := range partGiven {
		if !p.re.MatchString(text) {
			parts.Lacks = append(parts.Lacks, p.name)
		}
	}
	return parts
}

// splitOptions divides the text of the options at each "(a) ", "(b) " or
// "(1) ". A text with no such mark is one option.
func splitOptions(text string) []string {
	var out []string
	last := 0
	for _, m := range optionStart.FindAllStringSubmatchIndex(text, -1) {
		if part := strings.TrimSpace(text[last:m[2]]); part != "" {
			out = append(out, part)
		}
		last = m[2]
	}
	if part := strings.TrimSpace(text[last:]); part != "" {
		out = append(out, part)
	}
	return out
}
