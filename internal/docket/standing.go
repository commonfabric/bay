package docket

import (
	"fmt"
	"slices"
	"strings"

	"github.com/commonfabric/bay/internal/manifest"
)

// Mark says who has the next move on an item. The marks are ordered from
// the weakest to the strongest: an area shows the strongest mark among
// the items beneath it.
type Mark int

const (
	// MarkNoBay: the item has no bay, so nobody is working on it.
	MarkNoBay Mark = iota
	// MarkIdle: the item has a bay, nothing is moving and nothing is asked.
	MarkIdle
	// MarkLanding: the work is done and its PR is landing.
	MarkLanding
	// MarkOutside: the work waits on something outside.
	MarkOutside
	// MarkWorking: an agent is working.
	MarkWorking
	// MarkNeedsYou: the person has the next move.
	MarkNeedsYou
)

// AlertMark is drawn on the desk row, before the number of open alerts
// about the whole tree.
const AlertMark = "▲"

// ProblemMark is drawn on the desk row, before the number of problems
// docket doctor finds in docket's files.
const ProblemMark = "✗"

// TrialMark is drawn on a row while a trial waits for the person.
const TrialMark = "✋"

// OutsideMark is the mark of an item that waits on something outside.
const OutsideMark = "‖"

// Symbol returns the mark as it is drawn at the start of a row, and its
// style. The mark of an item that needs the person is drawn in a strong
// colour and every other mark dim.
func (m Mark) Symbol() (symbol, style string) {
	switch m {
	case MarkNeedsYou:
		return WaitingMark, "waiting"
	case MarkWorking:
		return "●", "dim"
	case MarkOutside:
		return OutsideMark, "dim"
	case MarkLanding:
		return "✓", "dim"
	case MarkIdle:
		return "○", "dim"
	}
	return "▷", "dim"
}

// Meaning says in a few words what the mark means.
func (m Mark) Meaning() string {
	switch m {
	case MarkNeedsYou:
		return "needs you"
	case MarkWorking:
		return "an agent is working"
	case MarkOutside:
		return "waits on something outside"
	case MarkLanding:
		return "done and landing"
	case MarkIdle:
		return "idle"
	}
	return "no bay"
}

// Facts is what the marks are worked out from besides the items: what bay
// and tmux know about each bay, keyed by dock/bay.
type Facts struct {
	States  map[string]string               // the lifecycle state word the bay's session set
	Waiting map[string]bool                 // the bay's session has stopped and waits for input
	Busy    map[string]bool                 // an agent in one of the bay's windows is in the middle of a turn
	Missing map[string]bool                 // the bay no longer exists
	Blocks  map[string]*manifest.CloseBlock // why bay could not close the bay
	Windows map[string]bool                 // bays that have a window
	Panes   map[string][]PaneFacts          // the agent panes of each bay, in the order of their surface IDs
}

// PaneFacts is what bay and tmux know about one agent pane of a bay.
type PaneFacts struct {
	Name    string // the pane's name in its bay
	State   string // the lifecycle state word its agent set
	Waiting bool   // its agent stopped and waits for input
	Busy    bool   // its agent is in the middle of a turn
	// OutOfQuota says, when its agent's login has hit a usage limit, until
	// when, such as "until Nov 6 at 2am (weekly limit)". Empty otherwise.
	OutOfQuota string
}

// paneNamed reports whether the panes of a bay are named in what the
// marks say: only when the bay has several agent panes.
func (f Facts) paneNamed(ref string) bool {
	return len(f.Panes[ref]) > 1
}

// bayNeeds says what in the bay ref waits for the person, each part
// naming who: session is the words for the bay's session, such as "its
// session" or "the session in labs/b3".
//
// A bay with one agent pane or none reads as one session: an agent out of
// quota is said to be so; otherwise a state that waits for the person
// takes the place of "stopped and waits for input".
//
// When the bay has several agent panes, each part names its pane, and an
// agent out of quota is said to be so in place of its other parts. What
// the bay's facts say and no pane's do (a state set on the bay, a bell) is
// said of the bay's session.
func bayNeeds(ref, session string, f Facts) []string {
	panes := f.Panes[ref]
	if !f.paneNamed(ref) {
		switch state := f.States[ref]; {
		case len(panes) == 1 && panes[0].OutOfQuota != "":
			return []string{session + " is out of quota " + panes[0].OutOfQuota}
		case lifecycle[state] == MarkNeedsYou:
			return []string{session + " is " + stateMeaning(state)}
		case f.Waiting[ref]:
			return []string{session + " stopped and waits for input"}
		}
		return nil
	}
	var needs []string
	statesOnPanes := false
	for _, p := range panes {
		who := sessionInPane(ref, session, p.Name)
		statesOnPanes = statesOnPanes || p.State != ""
		switch {
		case p.OutOfQuota != "":
			needs = append(needs, who+" is out of quota "+p.OutOfQuota)
		case lifecycle[p.State] == MarkNeedsYou:
			needs = append(needs, who+" is "+stateMeaning(p.State))
		case p.Waiting:
			needs = append(needs, who+" stopped and waits for input")
		}
	}
	if state := f.States[ref]; !statesOnPanes && lifecycle[state] == MarkNeedsYou {
		needs = append(needs, session+" is "+stateMeaning(state))
	}
	if f.Waiting[ref] && !paneWaits(panes) {
		needs = append(needs, session+" stopped and waits for input")
	}
	return needs
}

// paneWaits says whether an agent pane among panes waits for input or is
// out of quota.
func paneWaits(panes []PaneFacts) bool {
	return slices.ContainsFunc(panes, func(p PaneFacts) bool { return p.Waiting || p.OutOfQuota != "" })
}

// sessionInPane is the words for the session in one pane of a bay, given
// the words for the bay's session: "the session in pane review", or
// "the session in labs/b3/review" when the bay itself is named.
func sessionInPane(ref, session, pane string) string {
	if session == "the session in "+ref {
		return session + "/" + pane
	}
	return "the session in pane " + pane
}

// paneBusy says whether an agent pane among panes is in the middle of a
// turn.
func paneBusy(panes []PaneFacts) bool {
	return slices.ContainsFunc(panes, func(p PaneFacts) bool { return p.Busy })
}

// busyWhy says, when an agent in the bay ref is in the middle of a turn,
// which agent, and the lifecycle state it last set: "its agent is in the
// middle of a turn; the bay's state is 🦚 looking after an open PR". The
// bay is named when named is set. When the bay has several agent panes and
// one of them is busy, the words name that pane and give its state.
func busyWhy(ref string, named bool, f Facts) (string, bool) {
	if !f.Busy[ref] && !paneBusy(f.Panes[ref]) {
		return "", false
	}
	who, state, of := "its agent", f.States[ref], "the bay's"
	if named {
		who = "the agent in " + ref
	}
	if f.paneNamed(ref) {
		for _, p := range f.Panes[ref] {
			if p.Busy {
				who, state, of = "the agent in pane "+p.Name, p.State, "the pane's"
				if named {
					who = "the agent in " + ref + "/" + p.Name
				}
				break
			}
		}
	}
	why := who + " is in the middle of a turn"
	if state != "" {
		why += "; " + of + " state is " + stateMeaning(state)
	}
	return why, true
}

// workingPane is the agent pane whose state is the bay's, when the bay's
// state is a pane's and the bay has several agent panes. It is empty
// otherwise.
func workingPane(ref string, f Facts) string {
	if !f.paneNamed(ref) {
		return ""
	}
	for _, p := range f.Panes[ref] {
		if p.State == f.States[ref] {
			return p.Name
		}
	}
	return ""
}

// Standing is where one item stands: its mark, and what the mark was
// worked out from.
type Standing struct {
	Mark      Mark
	Questions int  // open questions
	Trials    int  // open trials
	Decisions int  // decisions made without the person, not yet dismissed
	Blocking  bool // an open question or trial holds up all work
	Half      bool // the item is closed and a bay of it is left; Why is the reason
	// Why says in words what set the mark, after the mark's meaning: the
	// part after the colon in "needs you: 2 questions and a trial".
	Why string
}

// Words is the standing in words: the mark's meaning, what set it, and
// the decisions that wait to be dismissed.
func (s Standing) Words() string {
	text := s.Mark.Meaning()
	if s.Half {
		text = "half-closed"
	}
	if s.Why != "" {
		text += ": " + s.Why
	}
	if s.Decisions > 0 {
		text += fmt.Sprintf("; %s made without you", count(s.Decisions, "decision"))
	}
	return text
}

// count writes a number of things: "a question", "2 questions".
func count(n int, thing string) string {
	if n == 1 {
		article := "a"
		if strings.ContainsRune("aeiou", rune(thing[0])) {
			article = "an"
		}
		return article + " " + thing
	}
	return fmt.Sprintf("%d %ss", n, thing)
}

// list joins parts as "a", "a and b" or "a, b and c".
func list(parts []string) string {
	if len(parts) < 2 {
		return strings.Join(parts, "")
	}
	return strings.Join(parts[:len(parts)-1], ", ") + " and " + parts[len(parts)-1]
}

// stateMeaning returns a lifecycle state as its mark and meaning, such as
// "🦚 looking after an open PR".
func stateMeaning(word string) string {
	for _, m := range manifest.StateMarks {
		if m.Word == word {
			return m.Mark + " " + m.Meaning
		}
	}
	return word
}

// lifecycle groups the lifecycle states by whose move they say it is,
// from each state's rank.
var lifecycle = func() map[string]Mark {
	marks := map[manifest.StateRank]Mark{
		manifest.RankNeedsYou: MarkNeedsYou,
		manifest.RankWorking:  MarkWorking,
		manifest.RankOutside:  MarkOutside,
		manifest.RankLanding:  MarkLanding,
	}
	groups := map[string]Mark{}
	for _, m := range manifest.StateMarks {
		groups[m.Word] = marks[m.Rank]
	}
	return groups
}()

// Stand works out where an item stands. The first rule that matches
// decides the mark:
//
//  1. Needs you: an open question or trial.
//  2. Waits on something outside: the item has a hold. A hold says the
//     work waits, whatever the item's bays last said.
//  3. Needs you: a bay whose lifecycle state waits for the person
//     (judging, trying), a bay whose session has stopped and waits for
//     input, or a bay with an agent out of quota. When a bay has several
//     agent panes, the words name the pane.
//  4. An agent is working: a bay is building, answering or fixing main;
//     an agent in one of the item's bays is in the middle of a turn,
//     whatever its bay's lifecycle state; or the primary bay has set no
//     lifecycle state and docket's work state is running.
//  5. Waits on something outside: the item's work state is held, or its
//     primary bay is stacked on unmerged work or waits for its area to
//     review and merge it.
//  6. Done and landing: the primary bay looks after an open PR, watches
//     CI, has merged, or has nothing left to do.
//  7. Idle when the item has a bay that exists, and no bay otherwise.
//
// A decision made without the person is counted and does not change the
// mark. The primary bay is the first of the item's bays.
func Stand(item Item, f Facts) Standing {
	var s Standing
	for _, q := range item.OpenEntries(KindDecision) {
		if !q.Minor() {
			s.Decisions++
		}
	}
	if item.Status == "closed" {
		// A closed item asks nothing. It has a standing only while it is
		// half-closed.
		if reason, needs, half := HalfClosed(item, f); half {
			s.Half, s.Why = true, reason
			if needs {
				s.Mark = MarkNeedsYou
			}
		}
		return s
	}
	for _, q := range item.OpenEntries(KindQuestion, KindTrial) {
		if q.KindOf() == KindTrial {
			s.Trials++
		} else {
			s.Questions++
		}
		s.Blocking = s.Blocking || q.BlocksAll
	}
	var bays []string
	for _, ref := range item.BayRefs() {
		if !f.Missing[ref] {
			bays = append(bays, ref)
		}
	}
	var needs []string
	if s.Questions > 0 {
		needs = append(needs, count(s.Questions, "question"))
	}
	if s.Trials > 0 {
		needs = append(needs, count(s.Trials, "trial"))
	}
	held := func() Standing {
		var on []string
		for _, h := range item.Holds {
			on = append(on, h.On)
		}
		s.Mark, s.Why = MarkOutside, strings.Join(on, "; ")
		return s
	}
	if len(needs) == 0 && len(item.Holds) > 0 {
		return held()
	}
	// A bay is named only when the item has several.
	session := "its session"
	for _, ref := range bays {
		if len(bays) > 1 {
			session = "the session in " + ref
		}
		needs = append(needs, bayNeeds(ref, session, f)...)
	}
	if len(needs) > 0 {
		s.Mark, s.Why = MarkNeedsYou, list(needs)
		if s.Blocking {
			s.Why += "; all work is stopped until you answer"
		}
		return s
	}
	primary := ""
	if len(bays) > 0 {
		primary = f.States[bays[0]]
	}
	for _, ref := range bays {
		if state := f.States[ref]; lifecycle[state] == MarkWorking {
			s.Mark, s.Why = MarkWorking, stateMeaning(state)
			if pane := workingPane(ref, f); pane != "" {
				s.Why += ", in pane " + pane
			}
			return s
		}
	}
	for _, ref := range bays {
		if why, busy := busyWhy(ref, len(bays) > 1, f); busy {
			s.Mark, s.Why = MarkWorking, why
			return s
		}
	}
	if primary == "" && item.Work == "running" {
		s.Mark = MarkWorking
		return s
	}
	switch {
	case lifecycle[primary] == MarkOutside:
		s.Mark, s.Why = MarkOutside, stateMeaning(primary)
		return s
	case item.Work == "held":
		s.Mark = MarkOutside
		return s
	}
	if lifecycle[primary] == MarkLanding {
		s.Mark, s.Why = MarkLanding, stateMeaning(primary)
		return s
	}
	if len(bays) > 0 {
		s.Mark, s.Why = MarkIdle, "nothing is moving and nothing is asked"
		return s
	}
	s.Mark, s.Why = MarkNoBay, "nobody is working on it"
	return s
}

// StandBay works out where one bay of an open item stands, for the bay's
// own row. It counts the open questions and trials that the bay asked.
// The first rule that matches decides the mark:
//
//  1. Needs you: an open question or trial the bay asked, a lifecycle
//     state that waits for the person, a session that has stopped and
//     waits for input, or an agent out of quota.
//  2. An agent is working: the bay is building, answering or fixing main,
//     or an agent in the bay is in the middle of a turn, whatever the
//     bay's lifecycle state.
//  3. Waits on something outside: the bay is stacked on unmerged work or
//     waits for its area to review and merge it.
//  4. Done and landing: the bay looks after an open PR, watches CI, has
//     merged, or has nothing left to do.
//  5. For the primary bay when it has set no lifecycle state, the item's
//     work state: an agent is working when it is running, and the work
//     waits on something outside when it is held.
//  6. Idle.
//
// The item's decisions and holds are drawn on the item's own row.
func StandBay(item Item, ref string, f Facts) Standing {
	var s Standing
	for _, q := range item.OpenEntries(KindQuestion, KindTrial) {
		if q.Bay != ref {
			continue
		}
		if q.KindOf() == KindTrial {
			s.Trials++
		} else {
			s.Questions++
		}
		s.Blocking = s.Blocking || q.BlocksAll
	}
	var needs []string
	if s.Questions > 0 {
		needs = append(needs, count(s.Questions, "question"))
	}
	if s.Trials > 0 {
		needs = append(needs, count(s.Trials, "trial"))
	}
	needs = append(needs, bayNeeds(ref, "its session", f)...)
	if len(needs) > 0 {
		s.Mark, s.Why = MarkNeedsYou, list(needs)
		return s
	}
	state := f.States[ref]
	if why, busy := busyWhy(ref, false, f); busy && lifecycle[state] != MarkWorking {
		s.Mark, s.Why = MarkWorking, why
		return s
	}
	switch mark := lifecycle[state]; mark {
	case MarkWorking, MarkOutside, MarkLanding:
		s.Mark, s.Why = mark, stateMeaning(state)
		if pane := workingPane(ref, f); pane != "" && mark == MarkWorking {
			s.Why += ", in pane " + pane
		}
		return s
	}
	if bays := item.BayRefs(); state == "" && len(bays) > 0 && bays[0] == ref {
		switch item.Work {
		case "running":
			s.Mark = MarkWorking
			return s
		case "held":
			s.Mark = MarkOutside
			return s
		}
	}
	s.Mark, s.Why = MarkIdle, "nothing is moving and nothing is asked"
	return s
}

// Tally adds up where the items of an area stand: how many need the
// person, whether all work is stopped on one of them, and the strongest
// mark among them.
type Tally struct {
	Items     int // the items counted
	Need      int // the items whose mark is MarkNeedsYou
	Blocking  bool
	Strongest Mark
	Working   int
	Outside   int
	Landing   int
	Aged      int // the items that show an age
	Oldest    int // the highest level of age among them
}

// AddAge counts one item's level of age.
func (t *Tally) AddAge(level int) {
	if level > 0 {
		t.Aged++
		t.Oldest = max(t.Oldest, level)
	}
}

// Add counts one item's standing.
func (t *Tally) Add(s Standing) {
	t.Items++
	t.Strongest = max(t.Strongest, s.Mark)
	switch s.Mark {
	case MarkNeedsYou:
		t.Need++
		t.Blocking = t.Blocking || s.Blocking
	case MarkWorking:
		t.Working++
	case MarkOutside:
		t.Outside++
	case MarkLanding:
		t.Landing++
	}
}

// Merge counts everything another tally counted.
func (t *Tally) Merge(o Tally) {
	t.Items += o.Items
	t.Need += o.Need
	t.Blocking = t.Blocking || o.Blocking
	t.Strongest = max(t.Strongest, o.Strongest)
	t.Working += o.Working
	t.Outside += o.Outside
	t.Landing += o.Landing
	t.Aged += o.Aged
	t.Oldest = max(t.Oldest, o.Oldest)
}

// Token returns what an area's row draws after its title, and its style:
// "▶3" when three items need the person, with "!" when all work is
// stopped on one of them; otherwise the strongest mark among the items
// when an agent is working, something waits outside or something is
// landing; otherwise nothing.
func (t Tally) Token() (text, style string) {
	if t.Need > 0 {
		text = fmt.Sprintf("%s%d", WaitingMark, t.Need)
		if t.Blocking {
			text += "!"
		}
		return text, "waiting"
	}
	if t.Strongest >= MarkLanding {
		return t.Strongest.Symbol()
	}
	return "", ""
}

// Words says the tally in words, for an area.
func (t Tally) Words() string {
	if t.Need > 0 {
		text := count(t.Need, "item") + " here need you"
		if t.Need == 1 {
			text = "an item here needs you"
		}
		if t.Blocking {
			text += "; all work is stopped on one"
		}
		return text
	}
	switch t.Strongest {
	case MarkWorking:
		return "an agent is working here; nothing needs you"
	case MarkOutside:
		return "work here waits on something outside; nothing needs you"
	case MarkLanding:
		return "work here is done and landing; nothing needs you"
	}
	return "nothing here is moving and nothing needs you"
}

// Counts says how many items the tally counted and where they stand:
// "7 items: 2 need you, 3 working, 1 waits outside, 1 landing".
func (t Tally) Counts() string {
	var parts []string
	add := func(n int, text string) {
		if n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, text))
		}
	}
	need := "need you"
	if t.Need == 1 {
		need = "needs you"
	}
	add(t.Need, need)
	add(t.Working, "working")
	outside := "wait outside"
	if t.Outside == 1 {
		outside = "waits outside"
	}
	add(t.Outside, outside)
	add(t.Landing, "landing")
	add(t.Items-t.Need-t.Working-t.Outside-t.Landing, "idle or with no bay")
	text := count(t.Items, "item")
	if t.Items == 1 {
		text = "1 item"
	}
	if len(parts) > 0 {
		text += ": " + strings.Join(parts, ", ")
	}
	return text
}
