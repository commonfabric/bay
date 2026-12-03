package cli

import (
	"strings"
	"testing"

	"github.com/commonfabric/bay/internal/engine"
	"github.com/commonfabric/bay/internal/manifest"
)

func setItem(t *testing.T, manifestPath, dock, bay, item, role string) {
	t.Helper()
	if err := manifest.LockedUpdate(manifestPath, func(m *manifest.Manifest) error {
		b := m.FindDock(dock).FindBayByID(bay)
		b.Item, b.Role = item, role
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// itemAddressFixture is surfaceArgFixture with labs:b1002 as the primary bay of the
// item naming, and labs2:b1001 as its review bay.
func itemAddressFixture(t *testing.T) (*engine.Engine, string) {
	t.Helper()
	eng, path := surfaceArgFixtureAt(t)
	setItem(t, path, "labs", "b1002", "naming", "")
	setItem(t, path, "labs2", "b1001", "naming", "review")
	return eng, path
}

func TestSplitItemAddress(t *testing.T) {
	cases := []struct {
		in, item, role, pane string
		wantErr              bool
	}{
		{"naming", "naming", "", "", false},
		{"naming:review", "naming", "review", "", false},
		{"naming/agent", "naming", "", "agent", false},
		{"naming:review/agent", "naming", "review", "agent", false},
		{"", "", "", "", true},
		{":review", "", "", "", true},
		{"naming:", "", "", "", true},
		{"naming/", "", "", "", true},
		{"naming:a:b", "", "", "", true},
		{"naming/a/b", "", "", "", true},
		{"naming/a:b", "naming", "", "a:b", false},
	}
	for _, c := range cases {
		item, role, pane, err := splitItemAddress(c.in)
		if (err != nil) != c.wantErr || item != c.item || role != c.role || pane != c.pane {
			t.Errorf("splitItemAddress(%q) = (%q,%q,%q,%v), want (%q,%q,%q, err %v)",
				c.in, item, role, pane, err, c.item, c.role, c.pane, c.wantErr)
		}
	}
}

func TestItemAddress_Bays(t *testing.T) {
	eng, _ := itemAddressFixture(t)
	type resolver func(string) (string, string, error)
	resolvers := map[string]resolver{
		"resolveBayArg":        func(a string) (string, string, error) { return resolveBayArg(eng, a, "") },
		"resolveTarget":        func(a string) (string, string, error) { return resolveTarget(eng, a) },
		"resolveSurfaceBay":    func(a string) (string, string, error) { return resolveSurfaceBay(eng, a, "") },
		"resolveBareBayOrItem": func(a string) (string, string, error) { return resolveBareBayOrItem(eng, a) },
		"parseWhoTarget": func(a string) (string, string, error) {
			d, b, s, err := parseWhoTarget(eng, a)
			if err == nil && s != "" {
				t.Errorf("parseWhoTarget(%q) gave surface %q", a, s)
			}
			return d, b, err
		},
	}
	for name, r := range resolvers {
		for _, c := range []struct{ arg, dock, bay string }{
			{"naming", "labs", "b1002"},
			{"naming:review", "labs2", "b1001"},
			{"labs:b1001", "labs", "b1001"},
			{"b1002", "labs", "b1002"},
		} {
			dock, bay, err := r(c.arg)
			if err != nil || dock != c.dock || bay != c.bay {
				t.Errorf("%s(%q) = (%q,%q,%v), want (%q,%q)", name, c.arg, dock, bay, err, c.dock, c.bay)
			}
		}
		if _, _, err := r("naming:other"); err == nil || !strings.Contains(err.Error(), "item naming has no bay with role other; its bays: labs2:b1001 (review), labs:b1002") {
			t.Errorf("%s(naming:other): %v", name, err)
		}
		if _, _, err := r("nothing"); err == nil || strings.Contains(err.Error(), "item") {
			t.Errorf("%s(nothing): want the bay lookup's own error, got %v", name, err)
		}
		if name != "parseWhoTarget" {
			if _, _, err := r("naming/agent"); err == nil || !strings.Contains(err.Error(), "names a pane") {
				t.Errorf("%s(naming/agent): %v", name, err)
			}
		}
	}
}

func TestItemAddress_Panes(t *testing.T) {
	eng, _ := itemAddressFixture(t)
	for _, c := range []struct{ arg, bayFlag, dock, bay, pane string }{
		{"naming/agent", "", "labs", "b1002", "agent"},
		{"naming:review/agent", "", "labs2", "b1001", "agent"},
		{"agent", "naming:review", "labs2", "b1001", "agent"},
		{"agent", "naming", "labs", "b1002", "agent"},
	} {
		dock, bay, pane, err := resolveSurfaceArg(eng, c.arg, c.bayFlag, "")
		if err != nil || dock != c.dock || bay != c.bay || pane != c.pane {
			t.Errorf("resolveSurfaceArg(%q, --bay %q) = (%q,%q,%q,%v), want (%q,%q,%q)",
				c.arg, c.bayFlag, dock, bay, pane, err, c.dock, c.bay, c.pane)
		}
	}
	dock, bay, pane, err := parseWhoTarget(eng, "naming:review/agent")
	if err != nil || dock != "labs2" || bay != "b1001" || pane != "agent" {
		t.Errorf("parseWhoTarget(naming:review/agent) = (%q,%q,%q,%v)", dock, bay, pane, err)
	}
	for _, c := range []struct{ arg, bayFlag, want string }{
		{"naming/agent", "b1002", "cannot be combined"},
		{"naming:review/", "", "invalid item address"},
		{"nothing/agent", "", "no bay works on item nothing"},
		// Without a slash, a:b in a pane argument is bay:pane, as before.
		{"naming:review", "", "not found"},
	} {
		if _, _, _, err := resolveSurfaceArg(eng, c.arg, c.bayFlag, ""); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("resolveSurfaceArg(%q, --bay %q): %v, want %q", c.arg, c.bayFlag, err, c.want)
		}
	}
}

// A bay ID or dock:id that names a bay is read that way, even when an item
// has the same name.
func TestItemAddress_BayIDsFirst(t *testing.T) {
	eng, path := itemAddressFixture(t)
	setItem(t, path, "labs", "b1001", "b1002", "")
	setItem(t, path, "labs2", "b1001", "labs", "b1001")
	if dock, bay, err := resolveBayArg(eng, "b1002", ""); err != nil || dock != "labs" || bay != "b1002" {
		t.Errorf("b1002 = (%q,%q,%v), want labs:b1002", dock, bay, err)
	}
	if dock, bay, err := resolveBayArg(eng, "labs:b1001", ""); err != nil || dock != "labs" || bay != "b1001" {
		t.Errorf("labs:b1001 = (%q,%q,%v), want labs:b1001", dock, bay, err)
	}
}

func TestItemAddress_TwoPrimaryBays(t *testing.T) {
	eng, path := itemAddressFixture(t)
	setItem(t, path, "labs", "b1001", "naming", "")
	_, _, err := resolveBayArg(eng, "naming", "")
	if err == nil || !strings.Contains(err.Error(), "item naming has 2 bays as its primary bay: labs:b1001, labs:b1002; give dock:id") {
		t.Errorf("got %v", err)
	}
}

// --dock makes the argument a bay ID, never an item.
func TestItemAddress_NotWithDockFlag(t *testing.T) {
	eng, _ := itemAddressFixture(t)
	if _, _, err := resolveBayArg(eng, "naming", "labs"); err == nil {
		t.Error("naming with --dock labs resolved")
	}
}

func captureRemovalNotice(t *testing.T) *strings.Builder {
	t.Helper()
	var b strings.Builder
	old := removalNotice
	removalNotice = &b
	t.Cleanup(func() { removalNotice = old })
	return &b
}

// A removing command prints what an item address resolved to, refuses an
// item address with --force, and leaves bay IDs and --dock alone.
func TestItemAddress_Removal(t *testing.T) {
	eng, _ := itemAddressFixture(t)
	notice := captureRemovalNotice(t)

	if dock, bay, err := resolveBayToRemove(eng, "naming:review", "", false); err != nil || dock != "labs2" || bay != "b1001" {
		t.Errorf("naming:review = (%q,%q,%v), want labs2:b1001", dock, bay, err)
	}
	if got := notice.String(); got != "naming:review is bay labs2:b1001\n" {
		t.Errorf("notice = %q", got)
	}

	notice.Reset()
	_, _, err := resolveBayToRemove(eng, "naming", "", true)
	if err == nil || !strings.Contains(err.Error(), `"naming" is an item address, which --force does not take; name it as labs:b1002`) {
		t.Errorf("naming --force: %v", err)
	}
	for _, c := range []struct{ arg, dockFlag string }{
		{"b1002", ""},
		{"labs2:b1001", ""},
		{"b1002", "labs"},
	} {
		if _, _, err := resolveBayToRemove(eng, c.arg, c.dockFlag, true); err != nil {
			t.Errorf("%q --dock %q: %v", c.arg, c.dockFlag, err)
		}
	}
	if got := notice.String(); got != "" {
		t.Errorf("notice for a refusal or a bay ID: %q", got)
	}
}

func TestItemAddress_RemovalOfPanes(t *testing.T) {
	eng, _ := itemAddressFixture(t)
	notice := captureRemovalNotice(t)

	if dock, bay, pane, err := resolveSurfaceToRemove(eng, "naming:review/agent", "", "", false); err != nil || dock != "labs2" || bay != "b1001" || pane != "agent" {
		t.Errorf("naming:review/agent = (%q,%q,%q,%v)", dock, bay, pane, err)
	}
	if dock, bay, pane, err := resolveSurfaceToRemove(eng, "agent", "naming", "", false); err != nil || dock != "labs" || bay != "b1002" || pane != "agent" {
		t.Errorf("agent --bay naming = (%q,%q,%q,%v)", dock, bay, pane, err)
	}
	want := "naming:review/agent is pane agent in bay labs2:b1001\nnaming is pane agent in bay labs:b1002\n"
	if got := notice.String(); got != want {
		t.Errorf("notice = %q, want %q", got, want)
	}

	notice.Reset()
	for _, c := range []struct{ arg, bayFlag, want string }{
		{"naming/agent", "", `"naming/agent" is an item address, which --force does not take; name it as labs:b1002:agent`},
		{"agent", "naming:review", `"naming:review" is an item address, which --force does not take; name it as labs2:b1001:agent`},
	} {
		if _, _, _, err := resolveSurfaceToRemove(eng, c.arg, c.bayFlag, "", true); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%q --bay %q --force: %v, want %q", c.arg, c.bayFlag, err, c.want)
		}
	}
	if _, _, _, err := resolveSurfaceToRemove(eng, "labs:b1002:agent", "", "", true); err != nil {
		t.Errorf("labs:b1002:agent --force: %v", err)
	}
	if got := notice.String(); got != "" {
		t.Errorf("notice = %q", got)
	}
}

// Where an argument names one bay by its ID and is also an item's address,
// a removing command refuses it, while other commands take the bay ID.
func TestItemAddress_RemovalRefusesAmbiguity(t *testing.T) {
	eng, path := itemAddressFixture(t)
	setItem(t, path, "labs", "b1001", "b1002", "")
	notice := captureRemovalNotice(t)

	if _, _, err := resolveBayToRemove(eng, "b1002", "", false); err == nil ||
		!strings.Contains(err.Error(), `"b1002" names bay labs:b1002 and is also an address of item b1002; to remove bay labs:b1002, give --dock labs and the bay ID b1002`) {
		t.Errorf("b1002: %v", err)
	}
	if _, _, _, err := resolveSurfaceToRemove(eng, "agent", "b1002", "", false); err == nil || !strings.Contains(err.Error(), "is also an address of item b1002") {
		t.Errorf("agent --bay b1002: %v", err)
	}
	if dock, bay, err := resolveBayToRemove(eng, "b1002", "labs", true); err != nil || dock != "labs" || bay != "b1002" {
		t.Errorf("b1002 --dock labs = (%q,%q,%v)", dock, bay, err)
	}
	if dock, bay, err := resolveBayArg(eng, "b1002", ""); err != nil || dock != "labs" || bay != "b1002" {
		t.Errorf("resolveBayArg(b1002) = (%q,%q,%v)", dock, bay, err)
	}
	if got := notice.String(); got != "" {
		t.Errorf("notice = %q", got)
	}
}
