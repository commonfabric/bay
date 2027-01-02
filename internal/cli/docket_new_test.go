package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/commonfabric/bay/internal/docket"
	"github.com/commonfabric/bay/internal/docketwrite"
	"github.com/commonfabric/bay/internal/manifest"
)

// newItemFixture is a starter whose store has the area tooling with the
// item search beneath it, and the item alone at the top.
func newItemFixture(t *testing.T) *spinoffFixture {
	t.Helper()
	f := newSpinoffFixture(t)
	f.stateDir = t.TempDir()
	for _, n := range []docketwrite.NewItem{
		{Text: "Tooling", Area: true}, {Text: "Search", Parent: "tooling"}, {Text: "Alone"},
	} {
		if _, err := docketwrite.Create(f.stateDir, n); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

func (f *spinoffFixture) items(t *testing.T) map[string]docket.Item {
	t.Helper()
	items, err := docket.LoadItems(f.stateDir)
	if err != nil {
		t.Fatal(err)
	}
	return items
}

func TestDocketNewNotesAnItemWithNoBay(t *testing.T) {
	f := newItemFixture(t)
	if err := f.starter.create(docketNewOptions{Text: "Find items faster", Under: "search", UnderSet: true}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if f.out.String() != "find-items-faster\n" {
		t.Errorf("output = %q", f.out)
	}
	if it := f.items(t)["find-items-faster"]; it.Parent == nil || *it.Parent != "search" || it.Level != "front" {
		t.Errorf("item = %+v", it)
	}
	if n := f.count("NewWindow") + f.count("NewWindowInBackground"); n != 0 {
		t.Errorf("%d windows were made", n)
	}
}

func TestDocketNewStartsAnAgentWithTheText(t *testing.T) {
	f := newItemFixture(t)
	if err := f.starter.create(docketNewOptions{Text: "Find items faster", Start: true, Repo: "labs"}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(f.out.String(), "find-items-faster\n") || !strings.Contains(f.out.String(), "Started an agent on find-items-faster in labs/b1001") {
		t.Errorf("output = %q", f.out)
	}
	if it := f.items(t)["find-items-faster"]; it.Parent == nil || *it.Parent != docketwrite.Inbox {
		t.Errorf("item = %+v", it)
	}
	if n := f.count("NewWindowInBackground"); n != 1 {
		t.Errorf("%d windows were made", n)
	}
	started := false
	for _, c := range f.tmux.Calls {
		started = started || c.Method == "RespawnPane" && len(c.Args) >= 3 && strings.Contains(c.Args[2], "Purpose:\n\nFind items faster")
	}
	if !started {
		t.Error("no agent was given the text")
	}
}

func TestDocketNewMakesNoItemWhenNoAgentCanStart(t *testing.T) {
	f := newItemFixture(t)
	before := len(f.items(t))
	for _, o := range []docketNewOptions{
		{Text: "x", Start: true, Repo: "nowhere"},
		{Text: "x", Start: true, Repo: "labs", Agent: "nobody"},
		{Text: "x", Start: true, Repo: "labs", Under: "nothing", UnderSet: true},
		{Text: "x\x00y"},
		{Text: "  "},
	} {
		if err := f.starter.create(o, &bytes.Buffer{}); err == nil {
			t.Errorf("%+v was accepted", o)
		}
	}
	if after := len(f.items(t)); after != before {
		t.Errorf("%d items became %d", before, after)
	}
}

func TestDocketNewStartsInTheNotesWithoutARepository(t *testing.T) {
	for name, c := range map[string]struct {
		o      docketNewOptions
		warned bool
		prompt bool
	}{
		"none is known":  {docketNewOptions{Text: "Plan the work"}, true, true},
		"asked for":      {docketNewOptions{Text: "Plan the work", Notes: true}, false, true},
		"without a text": {docketNewOptions{Notes: true}, false, false},
		"for a new area": {docketNewOptions{Text: "Plan the work", Ongoing: true}, true, true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newItemFixture(t)
			warn := &bytes.Buffer{}
			c.o.Start = true
			if err := f.starter.create(c.o, warn); err != nil {
				t.Fatal(err)
			}
			if got := strings.Contains(warn.String(), "no repository is known"); got != c.warned {
				t.Errorf("warned: %q", warn)
			}
			made, _, _ := strings.Cut(f.out.String(), "\n")
			m, err := f.eng.LoadManifest()
			if err != nil {
				t.Fatal(err)
			}
			bays := m.FindDock("labs").Bays
			b := bays[len(bays)-1]
			if b.Type != manifest.BayTypeExternal || b.Path != f.notesDir(f.items(t)[made]) || b.Item != made || b.Role != "" {
				t.Errorf("the bay is %+v", b)
			}
			given := false
			for _, call := range f.tmux.Calls {
				given = given || strings.Contains(strings.Join(call.Args, " "), "Plan the work")
			}
			if given != c.prompt {
				t.Errorf("the agent was given the text: %v", given)
			}
		})
	}
}

func TestDocketNewDoesNotReplaceAnAreasMissingRepositoryByNotes(t *testing.T) {
	f := newItemFixture(t)
	path := filepath.Join(docket.ItemDir(f.stateDir, f.items(t)["tooling"]), "item.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Replace(string(data), "{", `{"repo": "gone",`, 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	o := docketNewOptions{Text: "Plan", Start: true, Under: "tooling", UnderSet: true}
	if err := f.starter.create(o, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "name the repository with --repo") {
		t.Errorf("err = %v", err)
	}
	o.Notes = true
	if err := f.starter.create(o, &bytes.Buffer{}); err != nil {
		t.Errorf("with --notes: %v", err)
	}
}

func TestDocketNewUsesTheRepositoryOfTheAreasBays(t *testing.T) {
	f := newItemFixture(t)
	if err := f.start("search", "labs", "", ""); err != nil {
		t.Fatal(err)
	}
	items := f.items(t)
	if repo, err := f.repoUnder(items, "tooling"); err != nil || repo != "labs" {
		t.Errorf("repoUnder = %q, %v", repo, err)
	}
}

func TestDocketNewUsesTheAreasUsualAgent(t *testing.T) {
	f := newItemFixture(t)
	path := filepath.Join(docket.ItemDir(f.stateDir, f.items(t)["tooling"]), "item.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	set := func(agent, repo string) {
		t.Helper()
		text := strings.Replace(string(data), "{", `{"repo": "`+repo+`", "agent": "`+agent+`",`, 1)
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	set("no-such-agent", "labs")
	o := docketNewOptions{Text: "Find items", Start: true, Under: "search", UnderSet: true}
	if err := f.starter.create(o, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "docket set tooling --agent") {
		t.Errorf("err = %v", err)
	}
	o.Agent = "default"
	if err := f.starter.create(o, &bytes.Buffer{}); err != nil || !strings.Contains(f.out.String(), "in labs/") {
		t.Errorf("err = %v, output = %q", err, f.out)
	}
	for _, c := range [][3]string{
		{"codex", "", "codex"}, {"codex", "default", ""}, {"codex", "claude", "claude"},
		{"default", "", ""}, {"no-such-agent", "claude", "claude"},
	} {
		set(c[0], "labs")
		if got, err := f.agentFor("search", c[1]); got != c[2] || err != nil {
			t.Errorf("area's agent %q, asked for %q: %q, %v; want %q", c[0], c[1], got, err, c[2])
		}
	}
	set("no-such-agent", "labs")
	const agentFix = "docket set tooling --agent"
	if err := f.start("search", "labs", "", ""); err == nil || !strings.Contains(err.Error(), agentFix) {
		t.Errorf("start: %v", err)
	}
	if err := f.start("search", "labs", "claude", ""); err != nil {
		t.Fatal(err)
	}
	if err := f.startSecond("search", "", "", "review", ""); err == nil || !strings.Contains(err.Error(), agentFix) {
		t.Errorf("startSecond: %v", err)
	}
	set("codex", "nowhere")
	o.Agent = ""
	const fix = "docket set tooling --repo"
	if err := f.starter.create(o, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), fix) || !strings.Contains(err.Error(), "give --repo") {
		t.Errorf("create: %v", err)
	}
	if dock, err := f.offeredDock("search", giveDock); err == nil || !strings.Contains(err.Error(), fix) || !strings.Contains(err.Error(), "give --dock") {
		t.Errorf("offeredDock = %q, %v", dock, err)
	}
}

func TestOpenAreaOf(t *testing.T) {
	f := newItemFixture(t)
	items := f.items(t)
	for name, want := range map[string]string{"search": "tooling", "tooling": "tooling", "alone": "", "": "", "nothing": ""} {
		if got := openAreaOf(items, name); got != want {
			t.Errorf("openAreaOf(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestNewItemPromptRefersToALongText(t *testing.T) {
	if p := newItemPrompt("search", strings.Repeat("it's long ", 2000), false); checkOpening(p) != nil || !strings.Contains(p, "docket show search` prints") {
		t.Errorf("prompt of %d bytes: %v", len(p), checkOpening(p))
	}
	if p := newItemPrompt("search", "find it", true); !strings.Contains(p, areaRoleFile) || !strings.HasSuffix(p, "find it") {
		t.Errorf("prompt = %q", p)
	}
}

func TestDocketNewSaysWhereTheItemWent(t *testing.T) {
	f := newItemFixture(t)
	for _, c := range []struct {
		o     docketNewOptions
		where string
	}{
		{docketNewOptions{Text: "One"}, "under inbox\n"},
		{docketNewOptions{Text: "Two", Ongoing: true}, "at the top of the tree\n"},
		{docketNewOptions{Text: "Three", Ongoing: true, Under: "tooling", UnderSet: true}, "under tooling\n"},
	} {
		var warn bytes.Buffer
		if err := f.starter.create(c.o, &warn); err != nil || warn.String() != c.where {
			t.Errorf("%+v: %q, %v; want %q", c.o, warn.String(), err, c.where)
		}
	}
}

func TestStartAgainKeepsTheChoicesGiven(t *testing.T) {
	got := startAgain("search", docketNewOptions{Repo: "labs", Agent: "codex", Account: "two"})
	if want := "bay start search --dock " + shellQuote("labs") + " --agent " + shellQuote("codex") + " --account " + shellQuote("two"); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestDocketRefusesACommandItDoesNotHave(t *testing.T) {
	cmd := newDocketCmd()
	cmd.SetArgs([]string{"newer", "Search the item list"})
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "unknown command") {
		t.Errorf("err = %v", err)
	}
}

func TestDocketNewWithNoTextStartsABlankAgent(t *testing.T) {
	f := newItemFixture(t)
	if err := f.starter.create(docketNewOptions{Start: true, Repo: "labs"}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(f.out.String(), "untitled-1\n") || !strings.Contains(f.out.String(), "Started an agent on untitled-1 in labs/b1001") {
		t.Errorf("output = %q", f.out)
	}
	for _, c := range f.tmux.Calls {
		if c.Method == "RespawnPane" && len(c.Args) >= 3 && strings.Contains(c.Args[2], "untitled-1") {
			t.Errorf("the agent was given an instruction: %q", c.Args[2])
		}
	}
	if err := f.starter.create(docketNewOptions{Start: true, Ongoing: true, Repo: "labs"}, &bytes.Buffer{}); err == nil {
		t.Error("an area with no text was made")
	}
}
