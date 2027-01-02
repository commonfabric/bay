package cli

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/docket"
	"github.com/commonfabric/bay/internal/manifest"
)

func TestStopLeads(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	idle := leadFacts{Status: "idle", TurnEnd: now.Add(-time.Hour), PID: 10, Procs: []commandProc{{PID: 10, PPID: 1, Command: "claude"}}}
	busy := idle
	busy.Status = "busy"
	held := map[string]bool{}
	var tried []string
	l := leadStopper{
		now:   now,
		areas: func() ([]string, error) { return []string{"told", "none", "unread", "busy", "fails", "idle"}, nil },
		lock: func(area string) (func(), error) {
			if area == "told" {
				return nil, errLockHeld
			}
			held[area] = true
			return func() { held[area] = false }, nil
		},
		facts: func(area string) (*leadFacts, leadPane, error) {
			switch area {
			case "none":
				return nil, leadPane{}, nil
			case "unread":
				return nil, leadPane{}, errors.New("no")
			case "busy":
				return &busy, leadPane{}, nil
			}
			return &idle, leadPane{Ref: "d/" + area}, nil
		},
		stop: func(area string, f leadFacts, s leadPane) error {
			tried = append(tried, s.Ref)
			if !held[area] || f.PID != 10 {
				t.Errorf("%s: stopped without its lock, or with the facts %+v", area, f)
			}
			if area == "fails" {
				return errors.New("no")
			}
			return nil
		},
	}
	stopped, err := l.stopLeads()
	if !slices.Equal(stopped, []string{"idle"}) || err == nil {
		t.Errorf("stopped %q, %v", stopped, err)
	}
	if !slices.Equal(tried, []string{"d/fails", "d/idle"}) {
		t.Errorf("tried %q", tried)
	}
	for area, on := range held {
		if on {
			t.Errorf("the lock of %s is still held", area)
		}
	}
}

func TestResumesLead(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	for ago, want := range map[time.Duration]bool{31 * time.Minute: true, time.Hour - time.Second: true, time.Hour: false, -time.Minute: false} {
		if got := resumesLead(now.Add(-ago), now); got != want {
			t.Errorf("%s after its last turn: %v, want %v", ago, got, want)
		}
	}
}

func TestOnlyShell(t *testing.T) {
	for _, c := range []struct {
		procs string
		want  bool
	}{
		{"10 1 10 /bin/zsh -l", true},
		{"10 1 10 /bin/zsh -l\n11 10 11 /bin/zsh -l\n12 10 12 <defunct>\n13 10 13 (zsh)", true},
		{"10 1 10 -bash\n12 10 12 [git] <defunct>", true},
		{"10 1 10 -zsh\n11 10 11 -zsh", true},
		{"10 1 10 /bin/zsh -l\n11 10 11 vim notes", false},
		{"10 1 10 /bin/zsh -l\n11 10 11 /bin/zsh -l build.sh", false},
		{"10 1 10 -zsh\n11 10 11 -zsh\n12 11 11 npm test", false},
		{"10 1 10 -zsh\n11 10 11 zsh\n12 11 12 vim notes", false},
		{"10 1 10 -zsh\n11 10 11 zsh", true},
		{"10 1 10 vim notes", false},
		{"11 1 11 /bin/zsh -l", false},
	} {
		if got := onlyShell(parseCommands(c.procs), 10); got != c.want {
			t.Errorf("%q: %v, want %v", c.procs, got, c.want)
		}
	}
}

func TestHoldsMessageSince(t *testing.T) {
	at := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	line := func(text, stamp string) string { return `{"content":"` + text + `"` + stamp + "}\n" }
	data := []byte(line("news", `,"timestamp":"2026-12-30T11:00:00.500Z"`) + line("late", `,"timestamp":"2026-12-30T12:00:00.100Z"`) + line("undated", ""))
	for text, want := range map[string]bool{"news": false, "late": true, "undated": true, "other": false} {
		if got := holdsMessageSince(data, text, at.Add(300*time.Millisecond)); got != want {
			t.Errorf("%s: %v, want %v", text, got, want)
		}
	}
}

func TestLeftCommands(t *testing.T) {
	const shell = "zsh -c source /x/shell-snapshots/a.sh"
	before := parseCommands("  10 1 10 claude\n 20 10 20 " + shell + "\n 21 20 20 docket follow loom\n 30 10 30 " + shell + "\n 40 10 10 node server\n 50 11 50 " + shell + "\nbad\n")
	if len(before) != 6 {
		t.Fatalf("parsed %+v", before)
	}
	after := parseCommands("20 1 20 " + shell + "\n30 1 30 another program\n40 1 10 node server\n50 11 50 " + shell + "\n")
	if got := leftCommands(before, after, 10); !slices.Equal(got, []int{20}) {
		t.Errorf("left %v, want 20 alone", got)
	}
}

func TestInsideAgentWrote(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "c1.jsonl")
	if got, err := insideAgentWrote(log); err != nil || !got.IsZero() {
		t.Errorf("with no agent: %v, %v", got, err)
	}
	at := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	for name, when := range map[string]time.Time{"agent-a.jsonl": at.Add(-time.Hour), "deeper/agent-b.jsonl": at, "agent-c.jsonl": at.Add(-time.Minute)} {
		path := filepath.Join(dir, "c1", "subagents", name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, when, when); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := insideAgentWrote(log); err != nil || !got.Equal(at) {
		t.Errorf("got %v, %v; want %v", got, err, at)
	}
}

func TestWakeLeads(t *testing.T) {
	stopped := func(id, item string, tries int) manifest.Bay {
		return manifest.Bay{ID: id, Item: item, StoppedLead: &manifest.StoppedLead{Agent: "claude", TurnEnd: 100, Tries: tries}}
	}
	review := stopped("b4", "loom", 0)
	review.Role = "review"
	m := &manifest.Manifest{Docks: []manifest.Dock{{Name: "labs", Bays: []manifest.Bay{
		stopped("b1", "loom", 0), stopped("b2", "old-name", 0), stopped("b3", "quiet", 0), review, stopped("b5", "goal", 0),
		stopped("b6", "closed", 0), {ID: "b7", Item: "never"}, stopped("b8", "runs", 0), stopped("b9", "fails", maxLeadTries), stopped("b10", "last", 0),
	}}}}
	items := map[string]docket.Item{"goal": {Name: "goal", Kind: "goal", Status: "open"}}
	for _, name := range []string{"loom", "quiet", "runs", "never", "closed", "new-name", "fails", "last"} {
		items[name] = docket.Item{Name: name, Kind: "area", Status: "open"}
	}
	closed, renamed := items["closed"], items["new-name"]
	closed.Status, renamed.Aliases = "closed", []string{"old-name"}
	items["closed"], items["new-name"] = closed, renamed

	var asked, told []string
	room := error(nil)
	w := leadWaker{
		settle: func(a stoppedArea) (bool, error) { return a.area == "runs", nil },
		missed: func(a stoppedArea) (string, error) {
			asked = append(asked, a.area+" "+a.ref)
			switch a.area {
			case "loom":
				return "", errors.New("no")
			case "quiet":
				return "\n", nil
			}
			return "docket: one.\ndocket: two.\n", nil
		},
		room: func() error { return room },
		tell: func(area, text string) error { told = append(told, area+": "+text); return nil },
	}
	areas, over := stoppedAreas(m, items)
	if want := []string{"labs/b4", "labs/b5", "labs/b6"}; !slices.Equal(over, want) {
		t.Errorf("bays without an area to lead: %q", over)
	}
	err := w.wake(areas)
	const news = ": While you were stopped: docket: one. docket: two."
	if want := []string{"new-name" + news, "last" + news}; !slices.Equal(told, want) || err == nil {
		t.Errorf("told %q, %v", told, err)
	}
	if want := []string{"loom labs/b1", "new-name labs/b2", "quiet labs/b3", "last labs/b10"}; !slices.Equal(asked, want) {
		t.Errorf("docket was asked about %q", asked)
	}
	told, room = nil, errors.New("the machine is busy")
	if err := w.wake(areas); !errors.Is(err, room) || told != nil {
		t.Errorf("with no room: told %q, %v", told, err)
	}
	if got := wakeText("a\nb\nc\nd\ne\n"); got != "While you were stopped: a b c There are 2 more changes: run docket changes." {
		t.Errorf("many: %q", got)
	}
}

func TestBesideIt(t *testing.T) {
	const lead = "10 1 10 -zsh\n20 10 20 claude\n21 20 21 go test ./...\n"
	for _, c := range []struct{ procs, want string }{
		{lead, ""},
		{lead + "11 10 11 -zsh", ""},
		{lead + "30 10 30 npm run dev", "npm run dev"},
		{lead + "11 10 11 -zsh\n30 11 11 npm run dev", "npm run dev"},
		{"10 1 10 -zsh\n12 10 12 /bin/sh /x/start\n20 12 12 claude\n", ""},
	} {
		if got := besideIt(parseCommands(c.procs), 10, 20); got != c.want {
			t.Errorf("%q: %q, want %q", c.procs, got, c.want)
		}
	}
	if got := besideIt(parseCommands("20 1 20 claude\n30 20 30 npm run dev"), 20, 20); got != "" {
		t.Errorf("Claude is the pane's own process: %q", got)
	}
}
