package manifest

// StateMark is one lifecycle state a bay's session can set: the word
// stored in the bay's record, the mark lists draw for it, and what it
// means.
type StateMark struct {
	Word    string
	Mark    string
	Meaning string
	Rank    StateRank
}

// StateRank says whose move a state says it is. A higher rank is the
// stronger claim on the person's attention.
type StateRank int

const (
	RankNone     StateRank = iota // no state
	RankLanding                   // done and landing
	RankOutside                   // waits on something outside
	RankWorking                   // an agent is working
	RankNeedsYou                  // waits for the person
)

// StateMarks lists the lifecycle states, in the order the work usually
// passes through them.
var StateMarks = []StateMark{
	{"building", "🧱", "building", RankWorking},
	{"answering", "💬", "answering a question", RankWorking},
	{"judging", "🐤", "waiting for the person to judge the result", RankNeedsYou},
	{"trying", "✋", "waiting for the person to try something by hand", RankNeedsYou},
	{"stacked", "📚", "stacked on unmerged work", RankOutside},
	{"review", "🔎", "built and waits for its area to review and merge it", RankOutside},
	{"pr", "🦚", "looking after an open PR", RankLanding},
	{"ci", "👀", "watching CI", RankLanding},
	{"merged", "🪻", "merged and doing follow-ups", RankLanding},
	{"main", "🚨", "fixing a broken main branch", RankWorking},
	{"done", "🫖", "nothing left to do; the bay can be closed", RankLanding},
}

// ParseState returns the stored word for a state given as its word or its
// mark, and false when s is neither.
func ParseState(s string) (string, bool) {
	for _, m := range StateMarks {
		if s == m.Word || s == m.Mark {
			return m.Word, true
		}
	}
	return "", false
}

// StateMarkOf returns the mark drawn for a stored state word, or "" for
// an empty or unknown word.
func StateMarkOf(word string) string {
	for _, m := range StateMarks {
		if word == m.Word {
			return m.Mark
		}
	}
	return ""
}

// StateRankOf returns the rank of a stored state word, or RankNone for an
// empty or unknown word.
func StateRankOf(word string) StateRank {
	for _, m := range StateMarks {
		if word == m.Word {
			return m.Rank
		}
	}
	return RankNone
}

// WorkState returns the bay's lifecycle state and the surface it comes
// from. Each agent pane keeps its own state; the bay's is the strongest
// of them by rank, and of two with the same rank the one in the surface
// with the lower ID. A bay none of whose surfaces has a state has the
// state set on the bay, with an empty surface.
func (b *Bay) WorkState() (word, surface string) {
	var lead *Surface
	for i := range b.Surfaces {
		s := &b.Surfaces[i]
		if s.State == "" {
			continue
		}
		if lead == nil || StateRankOf(s.State) > StateRankOf(lead.State) ||
			(StateRankOf(s.State) == StateRankOf(lead.State) && s.ID < lead.ID) {
			lead = s
		}
	}
	if lead == nil {
		return b.State, ""
	}
	return lead.State, lead.Name
}
