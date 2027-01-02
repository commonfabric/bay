package cli

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/commonfabric/bay/internal/docket"
	"github.com/commonfabric/bay/internal/git"
	"github.com/commonfabric/bay/internal/panes"
	"github.com/commonfabric/bay/internal/tmux"
)

func TestStart(t *testing.T) {
	f := newSpinoffFixture(t)
	if err := f.start("over", "labs", "", ""); err == nil || !strings.Contains(err.Error(), "docket reopen over") {
		t.Error("started a closed item")
	}
	if err := f.start("nothing", "labs", "", ""); err == nil {
		t.Error("started an item docket does not have")
	}
	if err := f.start("search", "labs", "", ""); err != nil {
		t.Fatal(err)
	}
	if err := f.start("search", "labs", "", ""); err == nil || !strings.Contains(err.Error(), "already has a bay, labs/b1001") {
		t.Errorf("starting an item that has a bay: %v", err)
	}
}

func TestStartAntigravity(t *testing.T) {
	f := newSpinoffFixture(t)
	if err := f.start("search", "labs", "antigravity", ""); err != nil {
		t.Fatal(err)
	}
	want := "agy --prompt-interactive '" + strings.ReplaceAll(startPrompt("search"), "'", `'\''`) + "'"
	var got string
	for _, c := range f.tmux.Calls {
		if c.Method == "RespawnPane" && len(c.Args) >= 3 {
			got = c.Args[2]
		}
	}
	if got != want {
		t.Errorf("agent command = %q, want %q", got, want)
	}
}

func TestStartShowChangesNothing(t *testing.T) {
	f := newSpinoffFixture(t)
	if err := f.show("search", "", ""); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{startPrompt("search"), "bay start search", "the record of search"} {
		if !strings.Contains(f.out.String(), want) {
			t.Errorf("output lacks %q", want)
		}
	}
	if len(f.calls) != 0 {
		t.Errorf("calls = %v", f.calls)
	}
}

func TestTheListStartsAnItemOnceAtATime(t *testing.T) {
	starts := startsInProgress{}
	if note, ok := starts.begin(docket.StartRequest{Item: "search", Dock: "labs"}); !ok || !strings.Contains(note, "search in labs") {
		t.Errorf("first: %q, %v", note, ok)
	}
	// Another dock or branch is still the same item.
	if note, ok := starts.begin(docket.StartRequest{Item: "search", Dock: "dev", Branch: "left"}); ok || !strings.Contains(note, "already being started") {
		t.Errorf("second: %q, %v", note, ok)
	}
	if _, ok := starts.begin(docket.StartRequest{Item: "alone", Dock: "labs"}); !ok {
		t.Error("another item was refused")
	}
	starts.end(startKey(docket.StartRequest{Item: "search"}))
	if _, ok := starts.begin(docket.StartRequest{Item: "search", Dock: "labs"}); !ok {
		t.Error("refused after the start ended")
	}
}

// duringLaunch runs then once, in the middle of making a bay, when its
// window has been made and the bay has not been recorded.
type duringLaunch struct {
	tmux.Interface
	then func()
}

func (d *duringLaunch) NewWindowInBackground(session, name, cwd string) (string, error) {
	id, err := d.Interface.NewWindowInBackground(session, name, cwd)
	if then := d.then; then != nil {
		d.then = nil
		then()
	}
	return id, err
}

func TestOnlyOneOfTwoStartsOfAnItemAtOnceMakesABay(t *testing.T) {
	f := newSpinoffFixture(t)
	hook := &duringLaunch{Interface: tmuxOf(f.eng)}
	ran := false
	hook.then = func() {
		ran = true
		if err := f.start("search", "labs", "", ""); err != nil {
			t.Errorf("the start in between: %v", err)
		}
	}
	f.eng.Panes = panes.Tmux(hook)
	err := f.start("search", "labs", "", "")
	if !ran {
		t.Fatal("the second start did not run")
	}
	if err == nil || !strings.Contains(err.Error(), "already has a primary bay") {
		t.Errorf("the start overtaken: %v", err)
	}
	m, err := f.eng.LoadManifest()
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, b := range docket.BayLinksFromManifest(m) {
		if b.Item == "search" {
			n++
		}
	}
	if n != 1 {
		t.Errorf("%d bays for the item", n)
	}
	sites := 0
	for _, c := range f.calls {
		if strings.HasPrefix(c, "site search bay ") {
			sites++
		}
	}
	if sites != 1 {
		t.Errorf("calls = %v", f.calls)
	}
}

// An item whose last bay was closed by hand, and an area, can be started.
func TestStartAfterTheLastBayIsClosed(t *testing.T) {
	for _, name := range []string{"search", "tooling"} {
		f := newSpinoffFixture(t)
		if err := f.start(name, "labs", "", ""); err != nil {
			t.Fatal(err)
		}
		if err := f.eng.BayClose("labs", "b1001", true); err != nil {
			t.Fatal(err)
		}
		f.out.Reset()
		if err := f.start(name, "labs", "", ""); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !strings.Contains(f.out.String(), "Started an agent on "+name) {
			t.Errorf("%s: output = %q", name, f.out.String())
		}
	}
}

func TestStartRefusesAnItemWhoseBayHasItsOldName(t *testing.T) {
	f := newSpinoffFixture(t)
	if err := f.start("search", "labs", "", ""); err != nil {
		t.Fatal(err)
	}
	f.addItem(t, "search", `{"name":"search","kind":"goal","status":"closed"}`)
	if err := f.start("search", "labs", "", ""); err == nil {
		t.Fatal("started a closed item")
	}
	f.addItem(t, "find", `{"name":"find","kind":"goal","status":"open","aliases":["search"]}`)
	if err := os.RemoveAll(filepath.Join(f.stateDir, "items", "search")); err != nil {
		t.Fatal(err)
	}
	if err := f.start("find", "labs", "", ""); err == nil || !strings.Contains(err.Error(), "already has a bay, labs/b1001") {
		t.Errorf("err = %v", err)
	}
}

func TestUnmergedBranch(t *testing.T) {
	dir := t.TempDir()
	repo := filepath.Join(dir, "repo")
	git := func(at string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", at, "-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(repo, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		git(repo, "add", "-A")
		git(repo, "commit", "-qm", name)
	}
	git(dir, "init", "-q", "--bare", "-b", "main", "origin.git")
	git(dir, "clone", "-q", "origin.git", "repo")
	git(repo, "checkout", "-q", "-B", "main")
	write("base", "x")
	git(repo, "push", "-q", "-u", "origin", "main")
	git(repo, "remote", "set-head", "origin", "main")
	git(repo, "branch", "same")
	git(repo, "checkout", "-q", "-b", "open")
	write("open", "x")
	git(repo, "checkout", "-q", "-b", "pushed")
	write("pushed", "x")
	git(repo, "push", "-q", "origin", "pushed")
	git(repo, "checkout", "-q", "main")
	git(repo, "branch", "-D", "pushed")
	// A branch of two commits, squashed into main.
	git(repo, "checkout", "-q", "-b", "squashed", "main")
	write("one", "x")
	write("two", "x")
	git(repo, "checkout", "-q", "main")
	git(repo, "merge", "-q", "--squash", "squashed")
	git(repo, "commit", "-qm", "squash")
	write("later", "x")
	git(repo, "push", "-q", "origin", "main")
	for branch, want := range map[string]bool{"open": true, "pushed": true, "same": false, "squashed": false, "absent": false} {
		if got := unmergedBranch(repo, branch); got != want {
			t.Errorf("%s: %v, want %v", branch, got, want)
		}
	}
}

func TestStartOnABranchThatIsNotThereChangesNothing(t *testing.T) {
	f := newSpinoffFixture(t)
	if err := f.start("search", "labs", "", "absent"); err == nil || !strings.Contains(err.Error(), "no branch") {
		t.Errorf("err = %v", err)
	}
	if len(f.calls) != 0 || f.count("NewWindowInBackground") != 0 {
		t.Errorf("calls = %v", f.calls)
	}
}

func TestSpinoffRecordsTheDockItRecommends(t *testing.T) {
	f := newSpinoffFixture(t)
	o := spinoffOpts()
	o.Wait, o.Recommended = true, true
	if err := f.create(o); err != nil {
		t.Fatal(err)
	}
	if !f.called("site keys dock labs") {
		t.Errorf("calls = %v", f.calls)
	}
	f = newSpinoffFixture(t)
	o.Dock = "nowhere"
	if err := f.create(o); err == nil || len(f.calls) != 0 {
		t.Errorf("an unknown dock: %v, calls %v", err, f.calls)
	}
	// A dock that was not named is not a recommendation.
	f = newSpinoffFixture(t)
	if err := f.create(spinoffOpts()); err != nil || f.called("site keys dock") {
		t.Errorf("%v, calls %v", err, f.calls)
	}
}

func TestStartSecond(t *testing.T) {
	f := newSpinoffFixture(t)
	if err := f.startSecond("search", "", "", "review", ""); err == nil || !strings.Contains(err.Error(), "no primary bay") {
		t.Errorf("with no primary bay: %v", err)
	}
	if err := f.start("search", "labs", "", ""); err != nil {
		t.Fatal(err)
	}
	if err := f.start("search", "labs", "", ""); err == nil || !strings.Contains(err.Error(), "--role") {
		t.Errorf("the refusal does not name --role: %v", err)
	}
	for _, role := range []string{"", "Bad Role", "-x"} {
		if err := f.startSecond("search", "", "", role, ""); err == nil {
			t.Errorf("accepted the role %q", role)
		}
	}
	if err := f.startSecond("over", "", "", "review", ""); err == nil {
		t.Error("started a closed item")
	}
	if err := f.startSecond("search", "", "", "review", ""); err != nil {
		t.Fatal(err)
	}
	bay, err := f.eng.BayShow("labs", "b1002")
	if err != nil || bay.Item != "search" || bay.Role != "review" {
		t.Fatalf("bay = %+v, %v", bay, err)
	}
	f.out.Reset()
	if err := f.startSecond("search", "", "", "review", "Build it."); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.out.String(), "already has a bay with the role review: labs/b1002") {
		t.Errorf("output = %q", f.out.String())
	}
}

func TestStartShowSecond(t *testing.T) {
	f := newSpinoffFixture(t)
	if err := f.start("search", "labs", "", ""); err != nil {
		t.Fatal(err)
	}
	calls := len(f.calls)
	for prompt, want := range map[string]string{"": secondPrompt("search", "review", "labs/b1001"), "Build it.": "Build it."} {
		f.out.Reset()
		if err := f.showSecond("search", "review", prompt); err != nil {
			t.Fatal(err)
		}
		if f.out.String() != want+"\n" {
			t.Errorf("output = %q", f.out.String())
		}
	}
	if len(f.calls) != calls {
		t.Error("showing changed docket")
	}
}

func TestReadOpening(t *testing.T) {
	file := filepath.Join(t.TempDir(), "opening")
	for text, ok := range map[string]bool{
		"Two\n\nparagraphs\n": true, " \n": false, "-x": false, "update": false, "~/notes.md": false,
		"before\x00after it":                          false, // The quotes around the instruction count too.
		strings.Repeat("a ", openingLimit/2-2) + "bb": true, strings.Repeat("a ", openingLimit/2-2) + "bbb": false,
		strings.Repeat("it's ", openingLimit/8-1) + "x": true, strings.Repeat("it's ", openingLimit/8+1): false,
		strings.Repeat("' ", openingLimit/5): false,
	} {
		if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		for _, flag := range [][2]string{{"prompt", text}, {"prompt-file", file}} {
			cmd := newStartCmd()
			if err := cmd.Flags().Set(flag[0], flag[1]); err != nil {
				t.Fatal(err)
			}
			got, err := readOpening(cmd, text, file)
			if (err == nil) != ok || ok && got != strings.TrimSpace(text) {
				t.Errorf("--%s %.40q (%d bytes): %.40q, %v", flag[0], text, len(text), got, err)
			}
		}
	}
}

func TestStartFlagsExcludeEachOther(t *testing.T) {
	for _, args := range [][]string{
		{"a", "--prompt", "Build it."},
		{"a", "--prompt-file", "x"},
		{"a", "--role", "", "--prompt", "Build it."},
		{"a", "--role", "review", "--prompt", "Build it.", "--prompt-file", "x"},
		{"a", "--role", "review", "--branch", "b"},
	} {
		cmd := newStartCmd()
		cmd.SetArgs(args)
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		if err := cmd.Execute(); err == nil {
			t.Errorf("%v: no error", args)
		}
	}
}

// respawned is the command the last pane was given.
func (f *spinoffFixture) respawned() string {
	last := ""
	for _, c := range f.tmux.Calls {
		if c.Method == "RespawnPane" {
			last = c.Args[2]
		}
	}
	return last
}

func TestStartSecondGivesTheOpeningAndTheRole(t *testing.T) {
	f := newSpinoffFixture(t)
	if err := f.start("search", "labs", "", ""); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ prompt, want string }{
		{"", secondPrompt("search", "review", "labs/b1001")},
		{"Build it.", "Build it."},
	} {
		if err := f.startSecond("search", "", "", "review", c.prompt); err != nil {
			t.Fatal(err)
		}
		if got := f.respawned(); !strings.HasSuffix(got, "'"+strings.ReplaceAll(c.want, "'", `'\''`)+"'") {
			t.Errorf("command = %q", got)
		}
	}
	if !f.called("site search bay labs/b1002 --role review") {
		t.Errorf("calls = %v", f.calls)
	}
}

func TestASecondSessionsOpeningIsAlwaysQuoted(t *testing.T) {
	f := newSpinoffFixture(t)
	if err := f.start("search", "labs", "", ""); err != nil {
		t.Fatal(err)
	}
	if err := f.startSecond("search", "", "", "review", "~/notes.md"); err != nil {
		t.Fatal(err)
	}
	if got := f.respawned(); !strings.HasSuffix(got, " '~/notes.md'") {
		t.Errorf("command = %q", got)
	}
}

// A closed item that still has a primary bay is refused as closed.
func TestStartSecondRefusesAClosedItemWithAPrimaryBay(t *testing.T) {
	f := newSpinoffFixture(t)
	if err := f.start("search", "labs", "", ""); err != nil {
		t.Fatal(err)
	}
	f.addItem(t, "search", `{"name":"search","kind":"goal","status":"closed","parent":"tooling"}`)
	if err := f.startSecond("search", "", "", "review", ""); err == nil || !strings.Contains(err.Error(), "is closed") {
		t.Errorf("closed item: %v", err)
	}
}

// A failure to start the agent leaves no bay, no worktree and no record.
func TestAStartWhoseAgentFailsLeavesNothing(t *testing.T) {
	f := newSpinoffFixture(t)
	if err := f.start("search", "labs", "", ""); err != nil {
		t.Fatal(err)
	}
	calls, before := len(f.calls), len(f.tmux.Calls)
	f.tmux.RespawnPaneErr = errors.New("command too long")
	err := f.startSecond("search", "", "", "review", "Build it.")
	if err == nil || !strings.Contains(err.Error(), "command too long") {
		t.Fatalf("err = %v", err)
	}
	m, err := f.eng.LoadManifest()
	if err != nil {
		t.Fatal(err)
	}
	links := docket.BayLinksFromManifest(m)
	if len(links) != 1 || len(f.calls) != calls {
		t.Errorf("links = %v, calls = %v", links, f.calls)
	}
	kills, removals := 0, len(f.eng.Git.(*git.Mock).RemovedWorktrees())
	for _, c := range f.tmux.Calls[before:] {
		if c.Method == "KillWindow" {
			kills++
		}
	}
	if kills != 1 || removals != 1 {
		t.Errorf("%d windows killed, %d worktrees removed", kills, removals)
	}
}

// A start that fails leaves a window in a session that was there before it,
// and no window in a session made for it.
func TestAFailedStartAndTheDocksSession(t *testing.T) {
	for _, there := range []bool{true, false} {
		f := newSpinoffFixture(t)
		if there {
			if err := f.tmux.NewSession("labs"); err != nil {
				t.Fatal(err)
			}
			ws, _ := f.tmux.ListWindows("labs")
			if err := f.tmux.SetWindowOption(ws[0].ID, panes.PlaceholderMarker, "1"); err != nil {
				t.Fatal(err)
			}
		}
		f.tmux.RespawnPaneErr = errors.New("command too long")
		if err := f.start("search", "labs", "", ""); err == nil {
			t.Fatal("the start did not fail")
		}
		ws, err := f.tmux.ListWindows("labs")
		if err != nil {
			t.Fatal(err)
		}
		if (len(ws) == 1) != there || len(ws) > 1 {
			t.Errorf("session there before: %v; windows after: %v", there, ws)
		}
	}
}

func TestStartPromptContinuesTheWork(t *testing.T) {
	prompt := startPrompt("search")
	for _, unwanted := range []string{"design discussion", "do not build"} {
		if strings.Contains(prompt, unwanted) {
			t.Errorf("an item's first instruction still says %q", unwanted)
		}
	}
	for _, want := range []string{"docket show search", "continue the work", "docket decided", "a design decision the record does not settle, a trial, or a problem that blocks the work"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("an item's first instruction lacks %q", want)
		}
	}
}

func TestFirstPromptByKind(t *testing.T) {
	goal := docket.Item{Name: "search", Kind: "goal"}
	area := docket.Item{Name: "tooling", Kind: "area"}

	prompt, note := firstPrompt(goal, true)
	if prompt != startPrompt("search") || note != "" {
		t.Errorf("goal: %q, %q", prompt, note)
	}
	prompt, note = firstPrompt(area, true)
	if prompt != areaPrompt("tooling", "", "") || note != "" {
		t.Errorf("area with role: %q, %q", prompt, note)
	}
	for _, want := range []string{areaRoleFile, "docket show tooling", "docket reports tooling", "what waits on Mike"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("an area's first instruction lacks %q", want)
		}
	}

	prompt, note = firstPrompt(area, false)
	if prompt != startPrompt("tooling") || !strings.Contains(note, areaRoleFile) {
		t.Errorf("area without role: %q, %q", prompt, note)
	}
}

func TestOnlyTheFirstPromptOfANewItemAsksForAPlace(t *testing.T) {
	const step = "docket set search --before"
	item := docket.Item{Name: "search", Kind: "goal", Status: "open", Level: "front"}
	if prompt, _ := firstPrompt(item, true); strings.Contains(prompt, step) {
		t.Errorf("a placed item: %q", prompt)
	}
	item.Unplaced = "2027-01-01T10:00:00+01:00"
	for _, kind := range []string{"goal", "area"} {
		item.Kind = kind
		if prompt, _ := firstPrompt(item, true); !strings.Contains(prompt, step) {
			t.Errorf("a new %s: %q", kind, prompt)
		}
		if prompt := newItemPrompt("search", "find it", kind == "area"); !strings.Contains(prompt, step) {
			t.Errorf("an %s just made: %q", kind, prompt)
		}
	}
}

func TestAreaPromptSaysWhoTheMessageIsFrom(t *testing.T) {
	for _, c := range []struct{ from, want string }{
		{fromMike, "Then answer Mike's message, which he typed on the area's status page: what is stalled?"},
		{fromDocket, "Then act on this notice from docket: what is stalled?"},
		{fromAgent, "Then answer this message, which another session sent and Mike did not write: what is stalled?"},
	} {
		if prompt := areaPrompt("tooling", "what is stalled?", c.from); !strings.HasSuffix(prompt, c.want) {
			t.Errorf("from %s: %q", c.from, prompt)
		}
	}
}
