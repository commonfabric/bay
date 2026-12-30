package docket

import (
	"regexp"
	"slices"
	"strings"
)

// secondRoles are the roles Tab offers for a second session.
var secondRoles = []string{"implementer", "review", "helper"}

// roleRe is bay's rule for a role.
var roleRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

// secondPrompt asks for what a second session on an item needs: its role,
// and then whether to start it, in which dock, and with which opening.
type secondPrompt struct {
	item    string
	docks   []string
	at      int
	role    string
	roles   map[string]string // the roles of the item's bays, by dock/bay
	chosen  bool              // the role is settled
	opening string            // the file that holds the edited opening; "" for the default one
	editing bool              // the opening is being edited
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

// newSecondPrompt returns the prompt for a second session on the named item,
// or nil when the item is not open, has no primary bay, or no dock can hold
// a worktree. The primary bay's dock is offered first.
func newSecondPrompt(items map[string]Item, name string, f StartFacts) *secondPrompt {
	item, ok := items[name]
	primary := item.primaryBay()
	if !ok || name == RootItem || item.Status != "open" || primary == "" || len(f.Docks) == 0 {
		return nil
	}
	p := &secondPrompt{item: name, roles: map[string]string{}}
	for _, ref := range item.BayRefs() {
		p.roles[ref] = f.Roles[ref]
	}
	if dock, _, _ := strings.Cut(primary, "/"); slices.Contains(f.Docks, dock) {
		p.docks = append(p.docks, dock)
	}
	for _, d := range f.Docks {
		if !slices.Contains(p.docks, d) {
			p.docks = append(p.docks, d)
		}
	}
	return p
}

// key applies a key. open reports whether the prompt still waits.
func (p *secondPrompt) key(key string) (open bool, action Action) {
	if !p.chosen {
		switch {
		case key == "esc":
			return false, None
		case key == "enter":
			p.chosen = roleRe.MatchString(p.role)
		case key == "tab":
			p.role = secondRoles[(slices.Index(secondRoles, p.role)+1)%len(secondRoles)]
		case key == "backspace" && p.role != "":
			p.role = p.role[:len(p.role)-1]
		case roleRe.MatchString(p.role+key) && len(key) == 1:
			p.role += key
		}
		return true, None
	}
	switch {
	case p.editing:
		return key != "esc", None
	case key == "tab":
		p.at = (p.at + 1) % len(p.docks)
		return true, None
	case key == "e":
		p.editing = true
		return true, EditOpening
	case key == "y":
		return false, StartSession
	}
	return false, None
}

// same returns the item's bays that already have the role.
func (p *secondPrompt) same() (refs []string) {
	for ref, role := range p.roles {
		if role == p.role {
			refs = append(refs, ref)
		}
	}
	slices.Sort(refs)
	return refs
}

func (p *secondPrompt) request() StartRequest {
	return StartRequest{Item: p.item, Dock: p.docks[p.at], Role: p.role, Opening: p.opening}
}

// question is the prompt as it is drawn. The role is among the keys, which
// are never left out.
func (p *secondPrompt) question() keyQuestion {
	q := keyQuestion{full: "second session for " + p.item + ":", short: "second session:"}
	switch {
	case !p.chosen:
		q.keys = []string{"enter", "takes the role " + p.role + "_", "tab", "offers one"}
	case p.editing:
		q.keys = []string{"", "editing the opening of the " + p.role + " session"}
	default:
		opening := "default opening"
		if p.opening != "" {
			opening = "edited opening"
		}
		q.keys = []string{"y", "starts " + p.role + " in " + p.docks[p.at] + ", " + opening, "e", "edits it"}
		if same := p.same(); len(same) > 0 {
			q.keys = append([]string{"", "already " + p.role + ": " + strings.Join(same, ", ") + ";"}, q.keys...)
		}
		if len(p.docks) > 1 {
			q.keys = append(q.keys, "tab", "other dock")
		}
	}
	q.keys = append(q.keys, "esc", "cancels")
	return q
}

// EditRequest returns the second session whose opening EditOpening asks the
// caller to edit.
func (s *Sidebar) EditRequest() StartRequest {
	if s.second == nil {
		return StartRequest{}
	}
	return s.second.request()
}

// OpeningEdited takes the result of editing the opening that r asked for: the
// file that holds it, or "" for the default opening. ok is false when the
// edit was given up, which gives up the prompt. used is false when the
// prompt no longer waits for the result; the file is then not needed.
func (s *Sidebar) OpeningEdited(r StartRequest, file string, ok bool) (used bool) {
	p := s.second
	if p == nil || !p.editing || p.request() != r {
		return false
	}
	p.editing = false
	if !ok {
		s.second = nil
		return false
	}
	p.opening = file
	return true
}

// GoToBay puts the cursor on the item's row and makes the bay, dock/bay, the
// tab that the item shows. It reports whether the list has the row and the
// item the bay.
func (s *Sidebar) GoToBay(item, ref string) bool {
	name := item + " " + ref
	k := s.landing(name)
	if k < 0 || !slices.Contains(s.items[item].BayRefs(), ref) {
		return false
	}
	s.cursor = k
	s.chooseTab(name)
	return true
}

// SecondOpening returns the file of the opening that the prompt holds, or "".
func (s *Sidebar) SecondOpening() string {
	if s.second == nil {
		return ""
	}
	return s.second.opening
}
