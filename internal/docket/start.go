package docket

import (
	"slices"
	"strings"
	"unicode"

	"github.com/commonfabric/bay/internal/manifest"
)

// DockSite is the kind of the sites that name the docks recommended for an
// item's bay, the first recommended first.
const DockSite = "dock"

// StartFacts is what the choice of a dock for a new session is made from.
type StartFacts struct {
	Docks []string // the docks that can hold a worktree
	// Last is, for each item whose primary bay was closed, the one last
	// used. Its keys can be old names of items.
	Last map[string]ClosedBay
}

// ClosedBay is a bay that was closed, and the branch it had, if any.
type ClosedBay struct {
	Dock, Branch string
	used         int64
}

// LastBay returns the named item's last closed primary bay.
func (f StartFacts) LastBay(items map[string]Item, name string) (last ClosedBay, ok bool) {
	renames := Renames(items)
	for _, n := range append([]string{name}, items[name].Aliases...) {
		if b, has := f.Last[n]; has && Renamed(n, renames) == name && (!ok || b.used > last.used) {
			last, ok = b, true
		}
	}
	return last, ok
}

// StartAsk is what is asked before a session is started: for which item,
// in which dock, and, when the item's last closed bay left a branch with
// work that is not merged, whether on that branch.
type StartAsk struct {
	Item    string
	Docks   []string
	Offered bool // the first dock is the one to offer
	// Branch is the branch left, and BranchDock the dock it is in. The
	// branch is "" when there is none. Until the caller has checked the
	// branch, it may be merged or gone.
	Branch, BranchDock string
}

// StartRequest is an item's lead to start, or to go to when it runs. Dock is
// "" for an item with a primary bay, where the lead is. Branch is "" for the
// default branch.
type StartRequest struct{ Item, Dock, Branch string }

// NewStartAsk returns what is asked to start a session for the named item.
func NewStartAsk(items map[string]Item, name string, f StartFacts) StartAsk {
	a := StartAsk{Item: name}
	a.Docks, a.Offered = StartDocks(items, name, f)
	if last, ok := f.LastBay(items, name); ok && slices.Contains(a.Docks, last.Dock) && plainWord(last.Branch) {
		a.Branch, a.BranchDock = last.Branch, last.Dock
	}
	return a
}

// StartFactsFrom reads the docks from bay's manifest, and the closed bays
// from its archive.
func StartFactsFrom(m, archive *manifest.Manifest) StartFacts {
	f := StartFacts{Last: map[string]ClosedBay{}}
	if m != nil {
		for _, d := range m.Docks {
			if d.Path != "" {
				f.Docks = append(f.Docks, d.Name)
			}
		}
	}
	if archive != nil {
		for _, d := range archive.Docks {
			for _, b := range d.Bays {
				if b.Item == "" || b.Role != "" {
					continue
				}
				// Within a dock, the bay closed later is later in the archive.
				if was, ok := f.Last[b.Item]; !ok || b.LastActive >= was.used {
					last := ClosedBay{Dock: d.Name, used: b.LastActive}
					if b.Worktree != nil {
						last.Branch = b.Worktree.Branch
					}
					f.Last[b.Item] = last
				}
			}
		}
	}
	return f
}

// OwnDocks lists the docks that the item itself points to: the one of its
// last closed bay, and those recommended for it.
func (f StartFacts) OwnDocks(items map[string]Item, name string) (docks []string) {
	add := func(dock string) {
		if slices.Contains(f.Docks, dock) && !slices.Contains(docks, dock) {
			docks = append(docks, dock)
		}
	}
	if last, ok := f.LastBay(items, name); ok {
		add(last.Dock)
	}
	for _, s := range items[name].Sites {
		if s.Kind == DockSite {
			add(s.Ref)
		}
	}
	return docks
}

// StartDocks lists the docks a session for the named item can start in.
// offered reports whether the first of them is the one to offer: the dock
// of the item's last closed bay, or the first dock recommended for the
// item, or the usual one of its area, as AreaDock gives it.
// The other recommended docks come next.
func StartDocks(items map[string]Item, name string, f StartFacts) (docks []string, offered bool) {
	docks = f.OwnDocks(items, name)
	add := func(dock string) {
		if slices.Contains(f.Docks, dock) && !slices.Contains(docks, dock) {
			docks = append(docks, dock)
		}
	}
	offered = len(docks) > 0
	if !offered {
		add(AreaDock(items, name))
		offered = len(docks) > 0
	}
	for _, d := range f.Docks {
		add(d)
	}
	return docks, offered
}

// UsualAgent returns the usual agent that the nearest open area at or above
// the item names, and that area. Both are "" when none names one. The agent
// "default" is the default one of the session's repository.
func UsualAgent(items map[string]Item, name string) (agent, area string) {
	return nearestAbove(items, name, func(it Item) string { return it.Agent })
}

// UsualRepo returns the usual repository that the nearest open area at or
// above the item names, and that area. Both are "" when none names one.
func UsualRepo(items map[string]Item, name string) (repo, area string) {
	return nearestAbove(items, name, func(it Item) string { return it.Repo })
}

// nearestAbove returns the first value of field that is not "" in an open
// item, from the item up to the top of the tree, and the name of its item.
func nearestAbove(items map[string]Item, name string, field func(Item) string) (value, at string) {
	for seen := 0; seen < len(items) && name != "" && name != RootItem; seen++ {
		item := items[name]
		if v := field(item); v != "" && item.Status != "closed" {
			return v, item.Name
		}
		if item.Parent == nil {
			break
		}
		name = *item.Parent
	}
	return "", ""
}

// AreaDock returns the repository that UsualRepo gives. Without one, it returns the only dock of the
// bays of the nearest of the item and the areas above it that has bays, on
// itself or on the open items beneath it. It returns "" when those bays are
// in several docks or there are none.
func AreaDock(items map[string]Item, name string) string {
	if repo, _ := UsualRepo(items, name); repo != "" {
		return repo
	}
	for seen := 0; seen < len(items) && name != "" && name != RootItem; seen++ {
		item := items[name]
		found := map[string]bool{}
		last := ""
		for _, it := range append([]Item{item}, beneath(items, nil, name)...) {
			for _, ref := range it.BayRefs() {
				if dock, _, ok := strings.Cut(ref, "/"); ok {
					found[dock], last = true, dock
				}
			}
		}
		switch {
		case len(found) == 1:
			return last
		case len(found) > 1 || item.Parent == nil:
			return ""
		}
		name = *item.Parent
	}
	return ""
}

// StartRefusal says why no session can be started for the named item, or ""
// when one can.
func StartRefusal(items map[string]Item, name string, f StartFacts) string {
	item, ok := items[name]
	switch {
	case !ok || name == RootItem:
		return "only an item or an area has a lead to start"
	case item.Status != "open":
		return name + " is closed; R in the list reopens it"
	}
	if ref := item.primaryBay(); ref != "" {
		return name + " already has a bay, " + ref
	}
	if len(f.Docks) == 0 {
		return "bay has no dock with a checkout to start a session in"
	}
	return ""
}

// startPrompt asks the questions of a StartAsk.
type startPrompt struct {
	ask StartAsk
	at  int // the dock chosen; -1 when none is
}

func newStartPrompt(ask StartAsk) *startPrompt {
	p := &startPrompt{ask: ask, at: -1}
	if ask.Offered {
		p.at = 0
	}
	return p
}

// branch returns the branch that can be chosen in the dock chosen, or "".
func (p *startPrompt) branch() string {
	if p.at >= 0 && p.ask.Docks[p.at] == p.ask.BranchDock {
		return p.ask.Branch
	}
	return ""
}

// key applies a key. open reports whether the prompt still waits, and start
// whether the session in req is to be started.
func (p *startPrompt) key(key string) (open, start bool, req StartRequest) {
	branch := p.branch()
	if p.at >= 0 {
		req = StartRequest{Item: p.ask.Item, Dock: p.ask.Docks[p.at]}
	}
	switch {
	case key == "tab":
		p.at = (p.at + 1) % len(p.ask.Docks)
		return true, false, req
	case key == "y" && p.at >= 0 && branch == "", key == "m" && branch != "":
		return false, true, req
	case key == "b" && branch != "":
		req.Branch = branch
		return false, true, req
	case key == "y":
		return true, false, req
	}
	return false, false, req
}

// question is the prompt as it is drawn. The dock and the branch are among
// the keys, which are never left out.
func (p *startPrompt) question() keyQuestion {
	q := keyQuestion{full: "start a session for " + p.ask.Item + "?", short: "start?"}
	switch {
	case p.at < 0:
		q.keys = []string{"tab", "chooses the dock"}
	case p.branch() != "":
		q.keys = []string{"m", "starts in " + p.ask.Docks[p.at] + " on main", "b", "on " + p.branch() + " (not merged)"}
	default:
		q.keys = []string{"y", "starts in " + p.ask.Docks[p.at]}
	}
	if p.at >= 0 && len(p.ask.Docks) > 1 {
		q.keys = append(q.keys, "tab", "other dock")
	}
	q.keys = append(q.keys, "esc", "cancels")
	return q
}

// plainWord reports whether text is one word of printable characters.
func plainWord(text string) bool {
	return text != "" && strings.IndexFunc(text, func(r rune) bool {
		return unicode.IsSpace(r) || !unicode.IsPrint(r)
	}) < 0
}

// primaryBay returns the item's primary bay, or "".
func (i Item) primaryBay() string {
	for _, ref := range i.BayRefs() {
		if i.Roles[ref] == "" {
			return ref
		}
	}
	return ""
}

// GoToBay puts the cursor on the item's row, unless it is on one of the item's
// rows already, as in the hotlist, and makes the bay, dock/bay, the tab that
// the item shows. It reports whether the list has the row and the
// item the bay.
func (s *Sidebar) GoToBay(item, ref string) bool {
	name := item + " " + ref
	if !slices.Contains(s.items[item].BayRefs(), ref) {
		return false
	}
	if s.Current().Name != item {
		k := s.landing(name)
		if k < 0 {
			return false
		}
		s.cursor = k
	}
	s.chooseTab(name)
	return true
}
