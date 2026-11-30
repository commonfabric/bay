package cli

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/commonfabric/bay/internal/engine"
	"github.com/commonfabric/bay/internal/tmux"
)

type spinoffFixture struct {
	spinoff
	out    *bytes.Buffer
	calls  []string
	inputs map[string]string
	fail   string // the docket call that fails
	tmux   *tmux.Mock
}

func newSpinoffFixture(t *testing.T) *spinoffFixture {
	t.Helper()
	eng, mock, _, dir := testNavEngine(t)
	f := &spinoffFixture{out: &bytes.Buffer{}, inputs: map[string]string{}, tmux: mock}
	f.spinoff = spinoff{eng: eng, out: f.out, stateDir: filepath.Join(dir, "docket"),
		dataDir: filepath.Join(dir, "bay"), home: dir, sessionID: "sess"}
	f.docket = func(stdin string, args ...string) error {
		call := strings.Join(args, " ")
		f.calls = append(f.calls, call)
		f.inputs[call] = stdin
		if f.fail != "" && strings.HasPrefix(call, f.fail) {
			return errors.New("docket says no")
		}
		if args[0] == "new" {
			f.addItem(t, args[1], `{"name":"`+args[1]+`","kind":"goal","status":"open"}`)
		}
		return nil
	}
	f.addItem(t, "tooling", `{"name":"tooling","kind":"area","status":"open"}`)
	f.addItem(t, "search", `{"name":"search","kind":"goal","status":"open","parent":"tooling"}`)
	f.addItem(t, "alone", `{"name":"alone","kind":"goal","status":"open"}`)
	f.addItem(t, "over", `{"name":"over","kind":"goal","status":"closed"}`)
	logs := filepath.Join(dir, ".claude2", "projects", "-x")
	if err := os.MkdirAll(logs, 0o755); err != nil {
		t.Fatal(err)
	}
	lines := `{"type":"user","origin":{"kind":"human"},"message":{"content":"old topic"}}
{"type":"user","origin":{"kind":"human"},"message":{"content":"a new topic begins"}}
{"type":"assistant","message":{"id":"m","content":[{"type":"text","text":"a reply"}]}}
`
	if err := os.WriteFile(filepath.Join(logs, "sess.jsonl"), []byte(lines), 0o644); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *spinoffFixture) addItem(t *testing.T, name, json string) {
	t.Helper()
	dir := filepath.Join(f.stateDir, "items", name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for file, text := range map[string]string{"item.json": json, "record.md": "the record of " + name} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func (f *spinoffFixture) called(prefix string) bool {
	for _, c := range f.calls {
		if strings.HasPrefix(c, prefix) {
			return true
		}
	}
	return false
}

func (f *spinoffFixture) count(method string) int {
	n := 0
	for _, c := range f.tmux.Calls {
		if c.Method == method {
			n++
		}
	}
	return n
}

func spinoffOpts() spinoffOptions {
	return spinoffOptions{Name: "keys", Title: "Keys", Purpose: "why", State: "stopped here",
		Brief: "the brief", From: "search", Since: "new  topic", Dock: "labs"}
}

func TestSpinoffPlacement(t *testing.T) {
	cases := []struct {
		name   string
		change func(*spinoffOptions)
		want   string
	}{
		{"beside a goal", func(o *spinoffOptions) {}, "new keys --title Keys --parent tooling"},
		{"under an area", func(o *spinoffOptions) { o.From = "tooling" }, "new keys --title Keys --parent tooling"},
		{"beside a goal at the top", func(o *spinoffOptions) { o.From = "alone" }, "new keys --title Keys"},
		{"under, as asked", func(o *spinoffOptions) { o.Parent, o.ParentSet = "search", true }, "new keys --title Keys --parent search"},
		{"top, as asked", func(o *spinoffOptions) { o.Top = true }, "new keys --title Keys"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newSpinoffFixture(t)
			o := spinoffOpts()
			o.Wait = true
			c.change(&o)
			if err := f.create(o); err != nil {
				t.Fatal(err)
			}
			if f.calls[0] != c.want {
				t.Errorf("first call = %q, want %q", f.calls[0], c.want)
			}
		})
	}
}

func TestSpinoffUnderGoalSaysItMayBeAnArea(t *testing.T) {
	f := newSpinoffFixture(t)
	o := spinoffOpts()
	o.Wait, o.Parent, o.ParentSet = true, "search", true
	if err := f.create(o); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.out.String(), "may really be an area") {
		t.Errorf("output = %q", f.out)
	}
}

func TestSpinoffWaitSavesTheRecordAndStartsNothing(t *testing.T) {
	f := newSpinoffFixture(t)
	o := spinoffOpts()
	o.Wait = true
	if err := f.create(o); err != nil {
		t.Fatal(err)
	}
	if n := f.count("NewWindow"); n != 0 {
		t.Errorf("%d windows created", n)
	}
	msgs, err := os.ReadFile(filepath.Join(f.dataDir, "spinoffs", "keys.md"))
	if err != nil {
		t.Fatal(err)
	}
	if s := string(msgs); strings.Contains(s, "old topic") || !strings.Contains(s, "a new topic begins") || !strings.Contains(s, "a reply") {
		t.Errorf("messages = %q", s)
	}
	for _, want := range []string{"the brief", "spinoffs/keys.md", "docket log search"} {
		if !strings.Contains(f.inputs["write keys handoff"], want) {
			t.Errorf("handoff lacks %q", want)
		}
	}
	for _, want := range []string{"stopped here", "bay spinoff --show keys", "bay spinoff --start keys"} {
		if !strings.Contains(f.inputs["write keys state"], want) {
			t.Errorf("state lacks %q", want)
		}
	}
	if !f.called("log search The topic") {
		t.Errorf("the move was not logged on the original: %v", f.calls)
	}
}

func TestSpinoffStartsAnAgentInTheBackground(t *testing.T) {
	f := newSpinoffFixture(t)
	if err := f.create(spinoffOpts()); err != nil {
		t.Fatal(err)
	}
	if f.count("NewWindowInBackground") != 1 {
		t.Error("the window was not created in the background")
	}
	item, _, err := f.eng.BayItem("labs", "b1")
	if err != nil || item != "keys" {
		t.Errorf("bay's item = %q, %v", item, err)
	}
	if !f.called("site keys bay labs/b1") {
		t.Errorf("calls = %v", f.calls)
	}
	var respawn []string
	for _, c := range f.tmux.Calls {
		if c.Method == "RespawnPane" {
			respawn = c.Args
		}
	}
	if len(respawn) != 3 || respawn[2] != "claude '"+strings.ReplaceAll(spinoffPrompt("keys"), "'", `'\''`)+"'" {
		t.Errorf("agent command = %q", respawn)
	}
}

func TestSpinoffRefusalsChangeNothing(t *testing.T) {
	cases := map[string]func(*spinoffFixture, *spinoffOptions){
		"no brief":               func(_ *spinoffFixture, o *spinoffOptions) { o.Brief = " " },
		"no start of the topic":  func(_ *spinoffFixture, o *spinoffOptions) { o.Since = "" },
		"text in no message":     func(_ *spinoffFixture, o *spinoffOptions) { o.Since = "absent" },
		"text in two messages":   func(_ *spinoffFixture, o *spinoffOptions) { o.Since = "topic" },
		"name taken":             func(_ *spinoffFixture, o *spinoffOptions) { o.Name = "alone" },
		"bad name":               func(_ *spinoffFixture, o *spinoffOptions) { o.Name = "Keys" },
		"no such original":       func(_ *spinoffFixture, o *spinoffOptions) { o.From = "nothing" },
		"no such parent":         func(_ *spinoffFixture, o *spinoffOptions) { o.Parent, o.ParentSet = "nothing", true },
		"no such dock":           func(_ *spinoffFixture, o *spinoffOptions) { o.Dock = "nowhere" },
		"agent without a prompt": func(_ *spinoffFixture, o *spinoffOptions) { o.Agent = "antigravity" },
		"no session":             func(f *spinoffFixture, _ *spinoffOptions) { f.sessionID = "" },
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			f := newSpinoffFixture(t)
			o := spinoffOpts()
			change(f, &o)
			if err := f.create(o); err == nil {
				t.Error("no error")
			}
			if len(f.calls) != 0 || f.count("NewWindow") != 0 {
				t.Errorf("calls = %v", f.calls)
			}
		})
	}
}

func TestSpinoffDropsAnItemWhoseRecordIsNotWritten(t *testing.T) {
	f := newSpinoffFixture(t)
	f.fail = "write keys handoff"
	if err := f.create(spinoffOpts()); err == nil {
		t.Fatal("no error")
	}
	if !f.called("close keys dropped") || f.called("log search") || f.count("NewWindow") != 0 {
		t.Errorf("calls = %v", f.calls)
	}
}

func TestSpinoffKeepsTheItemWhenNoAgentStarts(t *testing.T) {
	f := newSpinoffFixture(t)
	f.tmux.KillSession("labs")
	f.eng.Tmux = failingWindows{f.tmux}
	err := f.create(spinoffOpts())
	if err == nil || !strings.Contains(err.Error(), "bay spinoff --start keys") {
		t.Fatalf("err = %v", err)
	}
	if f.called("close keys") || !f.called("log search") {
		t.Errorf("calls = %v", f.calls)
	}
}

type failingWindows struct{ *tmux.Mock }

func (failingWindows) NewWindowInBackground(string, string, string) (string, error) {
	return "", errors.New("no window")
}

func TestSpinoffStart(t *testing.T) {
	f := newSpinoffFixture(t)
	if err := f.start("over", "labs", ""); err == nil || !strings.Contains(err.Error(), "docket reopen over") {
		t.Error("started a closed item")
	}
	if err := f.start("nothing", "labs", ""); err == nil {
		t.Error("started an item docket does not have")
	}
	if err := f.start("search", "labs", ""); err != nil {
		t.Fatal(err)
	}
	if err := f.start("search", "labs", ""); err == nil || !strings.Contains(err.Error(), "already has a bay, labs/b1") {
		t.Errorf("starting an item that has a bay: %v", err)
	}
}

func TestSpinoffShowChangesNothing(t *testing.T) {
	f := newSpinoffFixture(t)
	if err := f.show("search"); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{spinoffPrompt("search"), "the record of search"} {
		if !strings.Contains(f.out.String(), want) {
			t.Errorf("output lacks %q", want)
		}
	}
	if len(f.calls) != 0 {
		t.Errorf("calls = %v", f.calls)
	}
}

func TestBayNewPromptNeedsAnAgentThatTakesIt(t *testing.T) {
	f := newSpinoffFixture(t)
	if _, err := f.eng.BayNew(engine.BayNewOptions{Dock: "labs", Shell: true, Prompt: "x"}); err == nil {
		t.Error("a shell was given a first instruction")
	}
}
