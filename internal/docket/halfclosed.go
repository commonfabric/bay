package docket

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/commonfabric/bay/internal/manifest"
)

// HalfMark is drawn at the start of the row of a half-closed item.
const HalfMark = "◐"

// ClosedDays is how many days a closed item stays in the list while closed
// items are listed.
const ClosedDays = 14

// liveBays lists the item's bays that exist.
func liveBays(item Item, missing map[string]bool) []string {
	var refs []string
	for _, ref := range item.BayRefs() {
		if !missing[ref] {
			refs = append(refs, ref)
		}
	}
	return refs
}

// HalfClosed reports whether the item is half-closed: it is closed and a
// bay of it is left. It is worked out from that alone. reason says in a few
// words why the bay is left, and needs whether only the person can settle
// it. Of several bays, one that needs the person gives the reason.
func HalfClosed(item Item, f Facts) (reason string, needs, half bool) {
	refs := liveBays(item, f.Missing)
	if item.Status != "closed" || len(refs) == 0 {
		return "", false, false
	}
	switch item.Cleanup {
	case "wanted":
	case "kept":
		return "kept by you", false, true
	default:
		return "not cleaned up", false, true
	}
	for _, ref := range refs {
		b := f.Blocks[ref]
		if b == nil {
			continue
		}
		if reason == "" || (b.NeedsPerson() && !needs) {
			reason, needs = b.Short(), b.NeedsPerson()
		}
	}
	if reason == "" {
		reason = "closing"
	}
	return reason, needs, true
}

// closedLately reports whether the item was closed within ClosedDays.
func closedLately(item Item, now time.Time) bool {
	at, err := time.Parse(time.RFC3339, item.ClosedAt)
	return item.Status == "closed" && err == nil && now.Sub(at) < ClosedDays*24*time.Hour
}

// closedNote says when and how an item was closed: "11-29 finished".
func closedNote(item Item) string {
	var parts []string
	if at, err := time.Parse(time.RFC3339, item.ClosedAt); err == nil {
		parts = append(parts, at.Format("01-02"))
	}
	if item.Outcome != nil {
		parts = append(parts, *item.Outcome)
	}
	return strings.Join(parts, " ")
}

// fillClosedAt gives each closed item that records no time of closing the
// time docket's log has for it.
func fillClosedAt(stateDir string, items map[string]Item) {
	need := false
	for _, item := range items {
		need = need || (item.Status == "closed" && item.ClosedAt == "")
	}
	if !need {
		return
	}
	f, err := os.Open(filepath.Join(stateDir, "log.jsonl"))
	if err != nil {
		return
	}
	defer f.Close()
	renames := Renames(items)
	at := map[string]string{}
	scan := bufio.NewScanner(f)
	scan.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scan.Scan() {
		var c closing
		if json.Unmarshal(scan.Bytes(), &c) == nil && c.Event == "closed" {
			at[Renamed(c.Name, renames)] = c.At
		}
	}
	for name, item := range items {
		if item.Status == "closed" && item.ClosedAt == "" {
			item.ClosedAt = at[name]
			items[name] = item
		}
	}
}

// openBeneath lists the open items beneath name, at any depth.
func openBeneath(items map[string]Item, rootOrder []string, name string) []string {
	var open []string
	seen := map[string]bool{name: true}
	var walk func(parent string)
	walk = func(parent string) {
		for _, kid := range Children(items, rootOrder, parent) {
			if seen[kid.Name] {
				continue
			}
			seen[kid.Name] = true
			if kid.Status == "open" {
				open = append(open, kid.Name)
			}
			walk(kid.Name)
		}
	}
	walk(name)
	return open
}

// filesText counts and names the uncommitted files of a reason.
func filesText(b *manifest.CloseBlock) string {
	text := count(b.Files, "uncommitted file")
	if b.FileNames != "" {
		text += " (" + strings.ReplaceAll(b.FileNames, "\n", ", ") + ")"
	}
	return text
}

// leftText counts and names what was checked out in a worktree before.
func leftText(b *manifest.CloseBlock) string {
	return count(b.Left, "old commit") + " (" + strings.ReplaceAll(b.LeftNames, "\n", ", ") + ")"
}

// ignoredText counts and names the ignored files of a reason.
func ignoredText(b *manifest.CloseBlock) string {
	return count(b.Ignored, "ignored file") + " (" + strings.ReplaceAll(b.IgnoredNames, "\n", ", ") + ")"
}

// Loss says what closing a bay now would lose, from what was found in its
// worktree, and whether the close must be forced. A nil block holds
// nothing uncommitted, ignored or unmerged.
func Loss(ref string, b *manifest.CloseBlock) (text string, force bool) {
	if b == nil {
		return ref + ": no uncommitted or ignored files, and no unmerged commits", false
	}
	if b.Kind == manifest.BlockError {
		return ref + ": not checked (" + b.Detail + "), so it is left", false
	}
	var parts []string
	if b.Files > 0 {
		parts = append(parts, "loses "+filesText(b))
	}
	if b.Ignored > 0 {
		parts = append(parts, "loses "+ignoredText(b))
	}
	if b.Commits > 0 {
		commits := count(b.Commits, "unmerged commit")
		if b.Branch == "" {
			parts = append(parts, "loses "+commits+" that may be on no branch")
		} else {
			parts = append(parts, commits+" may be left only on branch "+b.Branch)
		}
	}
	if b.Left > 0 {
		parts = append(parts, leftText(b)+" may be lost")
	}
	if b.NoLog {
		parts = append(parts, "git has no full log, so dropped commits cannot be told")
	}
	// git removes ignored files, and the log of what was checked out,
	// without being forced.
	return ref + ": " + strings.Join(parts, "; "), b.Kind != manifest.BlockIgnored && b.Kind != manifest.BlockLeft
}

// Finish is a half-closed item's bays to close now.
type Finish struct {
	Item string
	Bays []FinishBay
}

// FinishBay is one bay to close, with what was found in it when the person
// was asked.
type FinishBay struct {
	Ref   string
	Found *manifest.CloseBlock
	// Named is the bay's item as the bay names it, and Path its folder.
	Named, Path string
	// Snapshot names the content the bay had then.
	Snapshot string
	// Foreign names a window or pane that the bay records and that is not
	// shown to be its own. Such a bay is not closed.
	Foreign string
	// Session is what runs in the bay, which the close ends; empty when
	// nothing does.
	Session string
}

// AskFinish asks whether to close the bays of a half-closed item now. It
// names what each loses. The list must be wide enough to show that.
func (s *Sidebar) AskFinish(f Finish) {
	if s.Collapsed() {
		s.notice = "expand the list first (b); it has to show what would be lost"
		return
	}
	s.finish, s.pending = f, "finish"
	s.details = []string{"ends their worktrees, windows and sessions now:"}
	for _, b := range f.Bays {
		text, _ := Loss(b.Ref, b.Found)
		if b.Foreign != "" {
			text = b.Ref + ": not closed, because " + b.Foreign + " is not shown to be its own"
		} else if b.Session != "" {
			text += "; ends what runs there (" + b.Session + ")"
		}
		s.details = append(s.details, text)
	}
}

// Idle reports whether the list waits for no key of a prompt or a line
// being typed.
func (s *Sidebar) Idle() bool {
	return s.pending == "" && !s.dropping && s.following == "" && !s.typing && !s.searching && !s.command
}

// BayAsked returns the bay InspectBay is about.
func (s *Sidebar) BayAsked() BayClose { return s.inspect }

// AskBayClose asks whether to close one bay, and names what that loses.
func (s *Sidebar) AskBayClose(b BayClose, found FinishBay) {
	b.Snapshot = found.Snapshot
	text, _ := Loss(b.Ref, found.Found)
	if found.Found != nil && found.Found.Kind == manifest.BlockError {
		text = b.Ref + ": what it would lose could not be checked (" + found.Found.Detail + ")"
	}
	s.bayClose, s.pending, s.details = b, "x", []string{text}
}

// FinishRequest returns the bays FinishClose asks to close.
func (s *Sidebar) FinishRequest() Finish {
	f := s.finish
	s.finish = Finish{}
	return f
}

// startItemClose asks how an open item or area closes, or says why it
// cannot.
func (s *Sidebar) startItemClose(name string, item Item) {
	if open := openBeneath(s.items, s.rootOrder, name); len(open) > 0 {
		s.notice = name + " has open items under it: " + strings.Join(open, ", ")
		return
	}
	s.closing, s.pending, s.details = name, "x", nil
	bays := liveBays(item, s.missing)
	if len(bays) == 0 {
		return
	}
	s.details = []string{
		"ends " + strings.Join(bays, ", ") + ": worktree, windows and sessions, once clean and merged",
		"F finished, D dropped: keep " + map[bool]string{true: "the bay", false: "the bays"}[len(bays) == 1],
	}
}

// closeChosen goes on from the outcome: it closes the item, or asks first
// about its open questions and trials.
func (s *Sidebar) closeChosen() Action {
	s.ignored = nil
	item := s.items[s.closing]
	for _, q := range item.OpenEntries(KindQuestion, KindTrial) {
		s.ignored = append(s.ignored, q.ID)
	}
	if len(s.ignored) == 0 {
		return CloseItem
	}
	s.pending = "ignore"
	s.details = []string{"the right side lists what is open: " + strings.Join(s.ignored, ", ")}
	return ShowOpenEntries
}

// CloseOptions returns, for the item that CloseItem asks to close, whether
// its bays are kept, and the ids of the questions and trials the person was
// shown and ignores.
func (s *Sidebar) CloseOptions() (keep bool, ignored []string) { return s.keep, s.ignored }

// Asked returns the item whose open entries ShowOpenEntries asks to show.
func (s *Sidebar) Asked() string { return s.closing }

// closedRow returns the item under the cursor when it is closed.
func (s *Sidebar) closedRow() (Item, bool) {
	row := s.Current()
	name, _, _ := strings.Cut(row.Name, " ")
	item, ok := s.items[name]
	return item, ok && !row.Desk && item.Status == "closed"
}

// ReopenRequest returns the item Reopen asks to reopen, and the level it
// has.
func (s *Sidebar) ReopenRequest() (item, level string) {
	it, _ := s.closedRow()
	return it.Name, levelOrder[levelRank(it.Level)]
}

// startFollowUp begins typing the line that names a follow-up of the item
// under the cursor.
func (s *Sidebar) startFollowUp() {
	item, ok := s.closedRow()
	if !ok {
		s.notice = "N makes a follow-up of a closed item; c lists those"
		return
	}
	s.following, s.followText = item.Name, ""
}

// typeFollowUp applies one key while that line is typed.
func (s *Sidebar) typeFollowUp(key string) Action {
	switch key {
	case "enter":
		if strings.TrimSpace(s.followText) == "" {
			s.notice = "type what the follow-up is for"
			return None
		}
		return FollowUp
	case "esc":
		s.following = ""
	case "backspace":
		if r := []rune(s.followText); len(r) > 0 {
			s.followText = string(r[:len(r)-1])
		}
	default:
		if len([]rune(key)) == 1 {
			s.followText += key
		}
	}
	return None
}

// FollowUpRequest returns the item FollowUp asks for a follow-up of, the
// item it goes under ("" for the top of the tree), and its line.
func (s *Sidebar) FollowUpRequest() (of, parent, text string) {
	of, text = s.following, strings.TrimSpace(s.followText)
	s.following, s.followText = "", ""
	if p := s.items[of].Parent; p != nil {
		parent = *p
	}
	return of, parent, text
}

// GoTo moves the cursor to the named item, bringing it into the list.
func (s *Sidebar) GoTo(name string) Action { return s.did(s.jump("go to", name)) }

// listsClosed reports whether a closed item is in the list: it is
// half-closed, or it was closed lately and closed items are listed.
func (s *Sidebar) listsClosed(item Item) bool {
	if item.Status != "closed" {
		return false
	}
	if len(liveBays(item, s.missing)) > 0 {
		return true
	}
	return s.closedToo && closedLately(item, s.clock())
}

func (s *Sidebar) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

// SetBlocks tells the list why bay could not close bays, keyed by dock/bay,
// and reports whether that changed anything.
func (s *Sidebar) SetBlocks(blocks map[string]*manifest.CloseBlock) bool {
	same := len(s.blocks) == len(blocks)
	for ref, b := range blocks {
		same = same && b.Same(s.blocks[ref])
	}
	if same {
		return false
	}
	s.blocks = blocks
	s.rebuild()
	return true
}

// markClosed sets on a row what the list shows of a closed item, and on
// the row of an open item the bay that could not be closed.
func (s *Sidebar) markClosed(row *Row, item Item) {
	if item.Status != "closed" {
		for _, ref := range item.BayRefs() {
			if b := s.blocks[ref]; b != nil {
				row.Left = b.Short()
				return
			}
		}
		return
	}
	row.Level = ""
	if reason, _, half := HalfClosed(item, s.Facts()); half {
		row.Half, row.Note = true, reason
		return
	}
	row.Closed, row.Note = true, closedNote(item)
}

// baySpan says a bay's state on the page of a half-closed item.
func bayLeft(ref string, b *manifest.CloseBlock) string {
	if b == nil {
		return ref + ": no uncommitted or ignored files, and every commit is merged"
	}
	var parts []string
	if b.Files > 0 {
		parts = append(parts, count(b.Files, "uncommitted file"))
	}
	if b.Ignored > 0 {
		parts = append(parts, count(b.Ignored, "ignored file"))
	}
	if b.Commits > 0 {
		parts = append(parts, count(b.Commits, "commit")+" not merged")
	}
	if b.Left > 0 {
		parts = append(parts, count(b.Left, "old commit"))
	}
	if b.NoLog {
		parts = append(parts, "no full log of what was checked out")
	}
	if b.Branch != "" {
		parts = append(parts, "branch "+b.Branch)
	} else if b.Commits > 0 {
		parts = append(parts, "no branch")
	}
	if b.PR != "" {
		parts = append(parts, "PR "+b.PR)
	}
	if b.Detail != "" {
		parts = append(parts, b.Detail)
	}
	return ref + ": " + strings.Join(parts, ", ")
}

// names lists what closing a bay would lose, a name to a line.
func (b *pageBuilder) names(ref string, block *manifest.CloseBlock) {
	for _, list := range []struct{ heading, names string }{
		{"Uncommitted files", block.FileNames},
		{"Ignored files", block.IgnoredNames},
		{"Old commits", block.LeftNames},
	} {
		if list.names == "" {
			continue
		}
		b.text("", list.heading+" in "+ref+":")
		for name := range strings.SplitSeq(list.names, "\n") {
			b.line("waiting", "    "+name)
		}
	}
}

// notClosed adds the section on an open item's bays that lost their last
// window and could not be closed.
func (b *pageBuilder) notClosed(item Item) {
	headed := false
	for _, ref := range liveBays(item, b.src.Facts.Missing) {
		block := b.src.Facts.Blocks[ref]
		if block == nil || b.src.Facts.Windows[ref] {
			continue
		}
		recorded := true
		if found, checked := b.src.Found[ref]; checked && (found == nil || found.Kind != manifest.BlockError) {
			if block, recorded = found, false; block == nil {
				continue
			}
		}
		if !headed {
			b.heading("Not closed")
			headed = true
		}
		b.text("bay", bayLeft(ref, block))
		if recorded {
			b.text("", "As last recorded, up to 15 minutes ago:")
		}
		b.names(ref, block)
	}
}

// halfClosed adds the section on what is left of a half-closed item.
func (b *pageBuilder) halfClosed(item Item) {
	reason, _, half := HalfClosed(item, b.src.Facts)
	if !half {
		b.heading("Closed")
		b.text("", "Nothing of it is left. In the list: R reopens it; N makes a follow-up beside it.")
		return
	}
	b.heading("Left to close")
	b.text("held", "Half-closed: "+reason)
	for _, ref := range liveBays(item, b.src.Facts.Missing) {
		block, recorded := b.src.Facts.Blocks[ref]
		found, checked := b.src.Found[ref]
		if recorded {
			b.text("bay", "cleanup of "+bayLeft(ref, block))
		}
		if checked {
			b.text("bay", "now "+bayLeft(ref, found))
		}
		// The names are those found now, unless that could not be told.
		if checked && (found == nil || found.Kind != manifest.BlockError) {
			block = found
		} else if block != nil {
			b.text("", "As cleanup last recorded, up to 15 minutes ago:")
		}
		if block == nil {
			continue
		}
		b.names(ref, block)
	}
	b.text("", "In the list: Enter opens the bay; x finishes closing, and says first what would be lost; R reopens the item; N makes a follow-up beside it.")
}

// half lists the half-closed items beneath an area.
func (b *pageBuilder) halfBeneath(area Item) {
	var lines []string
	var names []string
	for name := range b.src.Items {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		item := b.src.Items[name]
		if reason, _, half := HalfClosed(item, b.src.Facts); half && under(b.src.Items, name, area.Name) {
			lines = append(lines, fmt.Sprintf("%s %s: %s", HalfMark, name, reason))
		}
	}
	if len(lines) == 0 {
		return
	}
	b.heading("Half-closed")
	for _, l := range lines {
		b.text("", l)
	}
}

// ClosingPage is the page shown while the person is asked whether to close
// an item with open questions or trials. It has each in full, and the
// decisions not yet dismissed.
func ClosingPage(src PageSource, name string, width int) (Page, error) {
	item, ok := src.Items[name]
	if !ok {
		return Page{}, fmt.Errorf("docket has no item named %q", name)
	}
	b := &pageBuilder{src: src, width: width}
	b.indented("heading", "", "Closing "+item.Name+": "+item.Title)
	b.heading("Withdrawn as ignored, if you close it")
	open := item.OpenEntries(KindQuestion, KindTrial)
	for _, q := range open {
		b.entry(item, q)
	}
	if len(open) == 0 {
		b.text("dim", "No question or trial is open.")
	}
	if decisions := item.OpenEntries(KindDecision); len(decisions) > 0 {
		b.heading("Decided without you, left as they are")
		for _, q := range decisions {
			b.entry(item, q)
		}
	}
	b.blank()
	b.line("heading", "In the list: y closes the item, Esc gives up.")
	// No key on this page acts on an entry.
	b.page.Entries = nil
	return b.page, nil
}

// BaysOf lists the named item's bays that exist.
func (s *Sidebar) BaysOf(name string) []string { return liveBays(s.items[name], s.missing) }
