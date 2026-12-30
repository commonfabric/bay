package docket

import (
	"regexp"
	"slices"
	"strings"
)

// Pointer is an entry of an item that another item's record or open
// entries name by the item's name and the entry's id, such as
// "answer-once q5". Item is the name as written, which can be an old name
// of the item. Docket finds the pointers when it writes the record or the
// entry and keeps them in item.json as points_to.
type Pointer struct {
	Item string `json:"item"`
	ID   string `json:"id"`
}

// pointerRe matches what can be a pointer. A match is a pointer only when
// the item lists it in points_to and nothing that can be part of a name
// stands before or after it. The space between the name and the id can
// be several spaces or tabs, or one line break.
var pointerRe = regexp.MustCompile(`(?:_root|[a-z0-9][a-z0-9-]*)(?:[ \t]+|[ \t]*\n[ \t]*)[qtda][1-9][0-9]*`)

// pointerStateWidth is the most characters of an answer a mark shows.
const pointerStateWidth = 80

// itemNames maps each item's name and each of its old names to the item.
func itemNames(items map[string]Item) map[string]Item {
	out := make(map[string]Item, len(items))
	for _, it := range items {
		out[it.Name] = it
		for _, old := range it.Aliases {
			out[old] = it
		}
	}
	return out
}

// MarkPointers returns text with the state now of each entry that from
// points to, in brackets after the pointer: "answer-once q5 [open]", or
// "answer-once q5 [answered 2026-12-14: (a) keep it]". names comes from
// itemNames.
func MarkPointers(text string, from Item, names map[string]Item) string {
	if len(from.PointsTo) == 0 {
		return text
	}
	var b strings.Builder
	at := 0
	for _, m := range pointerRe.FindAllStringIndex(text, -1) {
		if !pointerBoundary(text, m[0]-1) || !pointerBoundary(text, m[1]) {
			continue
		}
		f := strings.Fields(text[m[0]:m[1]])
		name, id := f[0], f[1]
		if !from.pointsTo(name, id, names) {
			continue
		}
		q, ok := names[name].entry(id)
		if !ok {
			continue
		}
		b.WriteString(text[at:m[1]])
		b.WriteString(" [" + q.pointerState() + "]")
		at = m[1]
	}
	if at == 0 {
		return text
	}
	return b.String() + text[at:]
}

// PointersIn returns the entries of items that text points to, in the order
// they first appear, each once and by its item's name now.
func PointersIn(text string, items map[string]Item) []Pointer {
	names := itemNames(items)
	var found []Pointer
	for _, m := range pointerRe.FindAllStringIndex(text, -1) {
		if !pointerBoundary(text, m[0]-1) || !pointerBoundary(text, m[1]) {
			continue
		}
		f := strings.Fields(text[m[0]:m[1]])
		item, ok := names[f[0]]
		if !ok {
			continue
		}
		p := Pointer{Item: item.Name, ID: f[1]}
		if _, ok := item.entry(p.ID); ok && !slices.Contains(found, p) {
			found = append(found, p)
		}
	}
	return found
}

// pointerBoundary reports whether the byte at i, if any, cannot be part
// of a name or an id.
func pointerBoundary(text string, i int) bool {
	if i < 0 || i >= len(text) {
		return true
	}
	c := text[i]
	return !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_')
}

// pointsTo reports whether the item lists the entry id of the item that
// name names. Docket lists an entry once, under the name first written,
// so a pointer by another name of the same item counts too.
func (it Item) pointsTo(name, id string, names map[string]Item) bool {
	target, ok := names[name]
	if !ok {
		return false
	}
	for _, p := range it.PointsTo {
		if p.ID == id && (p.Item == name || names[p.Item].Name == target.Name) {
			return true
		}
	}
	return false
}

func (it Item) entry(id string) (Question, bool) {
	for _, q := range it.Questions {
		if q.ID == id {
			return q, true
		}
	}
	return Question{}, false
}

// pointerState is the entry's state now, as a mark shows it: open, or
// how and when it was closed, with the answer cut to pointerStateWidth.
func (q Question) pointerState() string {
	if q.Open() {
		return "open"
	}
	state := q.ClosedAs() + " " + (*q.Answered)[:min(10, len(*q.Answered))]
	if q.Answer == "" {
		return state
	}
	answer := q.Answer
	if q.Chosen != nil {
		answer = "(" + q.Chosen.Label + ") " + q.Chosen.Words
	}
	answer = strings.Join(strings.Fields(answer), " ")
	if r := []rune(answer); len(r) > pointerStateWidth {
		answer = string(r[:pointerStateWidth-1]) + "…"
	}
	return state + ": " + answer
}
