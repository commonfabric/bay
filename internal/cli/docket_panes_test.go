package cli

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/docket"
	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/running"
	"github.com/commonfabric/bay/internal/transcript"
)

// A pane is an agent pane when it was made for an agent, the list of what
// runs in each pane names an agent in it, or an agent in it set a state.
// The panes come in the order of their surface IDs.
func TestAgentPanes(t *testing.T) {
	bay := manifest.Bay{ID: "b1", Surfaces: []manifest.Surface{
		{ID: 4, Name: "late", Type: manifest.SurfaceTypeShell, State: "building",
			Tmux: &manifest.TmuxAttrs{WindowID: "@2", PaneID: "%9"}},
		{ID: 1, Name: "agent", Type: manifest.SurfaceTypeAgent, Tmux: &manifest.TmuxAttrs{WindowID: "@1", PaneID: "%1"}},
		{ID: 2, Name: "shell", Type: manifest.SurfaceTypeShell, Tmux: &manifest.TmuxAttrs{WindowID: "@1", PaneID: "%2"}},
		{ID: 3, Name: "claude", Type: manifest.SurfaceTypeShell, Tmux: &manifest.TmuxAttrs{WindowID: "@1", PaneID: "%3"}},
		{ID: 5, Name: "codex", Type: manifest.SurfaceTypeShell},
	}}
	list := &running.List{Panes: []running.Pane{
		{Dock: "labs", Bay: "b1", Surface: "claude", Agent: &running.Agent{Program: "claude", File: "/t/c.jsonl"}},
		{Dock: "labs", Bay: "b1", Surface: "codex", Agent: &running.Agent{Program: "codex", File: "/t/x.jsonl"}},
		{Dock: "labs", Bay: "b2", Surface: "shell", Agent: &running.Agent{Program: "claude", File: "/t/o.jsonl"}},
		{Dock: "labs", Bay: "b1", Surface: "shell"},
	}}
	want := []agentPane{
		{name: "agent", window: "labs\t@1", pane: "labs\t%1"},
		{name: "claude", window: "labs\t@1", pane: "labs\t%3", transcript: "/t/c.jsonl"},
		{name: "late", state: "building", window: "labs\t@2", pane: "labs\t%9"},
		{name: "codex"},
	}
	if got := agentPanes("labs", &bay, list); !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v\nwant %+v", got, want)
	}
	if got := agentPanes("labs", &bay, nil); len(got) != 2 || got[0].name != "agent" || got[1].name != "late" {
		t.Errorf("with no list: %+v", got)
	}
}

func TestParseTmuxMarks(t *testing.T) {
	out := "labs\t@1\t%1\t1\t0\nlabs\t@1\t%2\t\t0\nlabs\t@2\t%3\t\t1\nother\t@2\t%3\t\t0\nshort line"
	m := parseTmuxMarks(out)
	if !reflect.DeepEqual(m.panes, map[string]bool{"labs\t%1": true}) ||
		!reflect.DeepEqual(m.bells, map[string]bool{"labs\t@2": true}) ||
		!reflect.DeepEqual(m.windows, map[string]bool{"labs\t@1": true, "labs\t@2": true}) {
		t.Errorf("got %+v", m)
	}
}

// A pane waits by its mark. A bell counts for a pane when it is the bay's
// only agent pane in the window that rang it.
func TestPaneFacts(t *testing.T) {
	var b bayWindows
	b.agents = map[string][]agentPane{
		"labs/b1": {
			{name: "a", window: "labs\t@1", pane: "labs\t%1"},
			{name: "b", window: "labs\t@1", pane: "labs\t%2"},
			{name: "c", window: "labs\t@2", pane: "labs\t%3", state: "building"},
		},
	}
	marks := &tmuxMarks{
		panes: map[string]bool{"labs\t%2": true},
		bells: map[string]bool{"labs\t@1": true, "labs\t@2": true},
	}
	want := []docket.PaneFacts{{Name: "a"}, {Name: "b", Waiting: true}, {Name: "c", State: "building", Waiting: true}}
	if got := b.paneFacts(marks, nil, time.Now()); !reflect.DeepEqual(got["labs/b1"], want) {
		t.Errorf("got %+v\nwant %+v", got["labs/b1"], want)
	}
	if got := b.paneFacts(nil, nil, time.Now()); got["labs/b1"][1].Waiting {
		t.Error("with no marks read, a pane waits")
	}
	// A pane is busy by its tmux pane id, whatever session it is in.
	got := b.paneFacts(nil, map[string]bool{"%3": true}, time.Now())["labs/b1"]
	if got[0].Busy || got[1].Busy || !got[2].Busy {
		t.Errorf("with pane %%3 busy: %+v", got)
	}
}

// A pane whose Claude conversation ends in a usage limit is out of quota
// until the limit resets. The transcript is read again when it changes.
func TestPaneFacts_OutOfQuota(t *testing.T) {
	path := filepath.Join(t.TempDir(), "c.jsonl")
	notice := `{"type":"assistant","error":"rate_limit","message":{"content":[{"type":"text","text":"You've hit your weekly limit · resets Nov 6 at 2am (America/Los_Angeles)"}]},"timestamp":"2026-11-04T16:10:35Z"}` + "\n"
	if err := os.WriteFile(path, []byte(notice), 0o644); err != nil {
		t.Fatal(err)
	}
	var b bayWindows
	b.agents = map[string][]agentPane{"labs/b1": {{name: "agent", transcript: path}}}
	la, _ := time.LoadLocation("America/Los_Angeles")
	now := time.Date(2026, 11, 4, 9, 0, 0, 0, la)
	if got := b.paneFacts(nil, nil, now)["labs/b1"][0].OutOfQuota; got != "until Nov 6 at 2am (weekly limit)" {
		t.Errorf("got %q", got)
	}
	if got := b.paneFacts(nil, nil, time.Date(2026, 11, 6, 2, 0, 0, 0, la))["labs/b1"][0].OutOfQuota; got != "" {
		t.Errorf("after the reset: %q", got)
	}
	prompt := `{"type":"user","message":{"content":"go on"},"timestamp":"2026-11-06T10:00:00Z"}` + "\n"
	if err := os.WriteFile(path, []byte(notice+prompt), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := b.paneFacts(nil, nil, now)["labs/b1"][0].OutOfQuota; got != "" {
		t.Errorf("after a prompt: %q", got)
	}
}

func TestOutOfQuota(t *testing.T) {
	now := time.Date(2026, 11, 4, 9, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		limit *transcript.Limit
		want  string
	}{
		{nil, ""},
		{&transcript.Limit{Kind: "Fable", Resets: "3pm", Until: now.Add(6 * time.Hour)}, "until 3pm (Fable limit)"},
		{&transcript.Limit{Kind: "weekly", Until: now.Add(30*time.Hour + 30*time.Minute)}, "until Nov 5 at 3:30pm (weekly limit)"},
		{&transcript.Limit{Kind: "weekly", Until: now}, ""},
		{&transcript.Limit{Kind: "weekly", Resets: "Smarch 3 at noon", At: now.Add(-time.Hour)}, "(weekly limit, resets Smarch 3 at noon)"},
		{&transcript.Limit{Resets: "API Error: rate limited", At: now.Add(-6 * 24 * time.Hour)}, "(Claude wrote: API Error: rate limited)"},
		// A notice whose reset cannot be read ends a week after it was written.
		{&transcript.Limit{Kind: "weekly", Resets: "Smarch 3 at noon", At: now.Add(-transcript.LongestLimit)}, ""},
		{&transcript.Limit{Resets: "API Error: rate limited", At: now.Add(-8 * 24 * time.Hour)}, ""},
		{&transcript.Limit{Resets: "API Error: rate limited"}, ""},
	} {
		if got := outOfQuota(c.limit, now); got != c.want {
			t.Errorf("%+v: %q, want %q", c.limit, got, c.want)
		}
	}
}

// A list is made beside the caller, and again when it is due. One that
// cannot be made leaves the last.
func TestLiveRunning(t *testing.T) {
	var none *liveRunning
	if none.get(time.Now()) != nil {
		t.Error("a nil liveRunning gave a list")
	}
	built := make(chan time.Time)
	fail := false
	l := &liveRunning{build: func(now time.Time) (*running.List, error) {
		built <- now
		if fail {
			return nil, errors.New("tmux")
		}
		return &running.List{Made: now.Format(time.RFC3339)}, nil
	}}
	wait := func() {
		t.Helper()
		<-built
		for i := 0; ; i++ {
			l.mu.Lock()
			busy := l.busy
			l.mu.Unlock()
			if !busy {
				return
			}
			if i > 500 {
				t.Fatal("the list was not finished")
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	t0 := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	if l.get(t0) != nil {
		t.Error("a list before one is made")
	}
	if l.get(t0.Add(time.Hour)) != nil { // the first is not finished
		t.Error("a list before one is made")
	}
	wait()
	first := l.get(t0.Add(liveRunningEvery - time.Second))
	if first == nil || first.Made != t0.Format(time.RFC3339) {
		t.Fatalf("the first list: %+v", first)
	}
	fail = true
	if got := l.get(t0.Add(liveRunningEvery)); got != first {
		t.Errorf("while the next is made: %+v", got)
	}
	wait()
	if got := l.get(t0.Add(liveRunningEvery + time.Second)); got != first {
		t.Errorf("after one that failed: %+v", got)
	}
}

// A stopped pane whose conversation goes on in another pane is left out
// while that pane is there. In the new pane, a notice from before it took
// the conversation over is about the earlier login.
func TestAgentPanes_CarriedOn(t *testing.T) {
	path := filepath.Join(t.TempDir(), "c.jsonl")
	notice := `{"type":"assistant","error":"rate_limit","message":{"content":[{"type":"text","text":"You've hit your weekly limit · resets Nov 6 at 2am (UTC)"}]},"timestamp":"2026-11-04T16:00:00Z"}` + "\n"
	if err := os.WriteFile(path, []byte(notice), 0o644); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 11, 4, 18, 0, 0, 0, time.UTC)
	agent := &running.Agent{Program: running.Claude, Conversation: "c", File: path}
	list := &running.List{Panes: []running.Pane{
		{Dock: "labs", Bay: "b1", Surface: "agent-stopped", Agent: agent},
		{Dock: "labs", Bay: "b1", Surface: "agent", Agent: agent},
	}}
	stopped := manifest.Surface{ID: 1, Name: "agent-stopped", Type: manifest.SurfaceTypeAgent,
		CarriedOn: &manifest.CarriedOn{Conversation: "c", Surface: 2}}
	next := manifest.Surface{ID: 2, Name: "agent", Type: manifest.SurfaceTypeAgent, CarriedAt: now.Add(-time.Hour).Unix()}
	facts := func(surfaces ...manifest.Surface) []docket.PaneFacts {
		var b bayWindows
		b.agents = map[string][]agentPane{"labs/b1": agentPanes("labs", &manifest.Bay{ID: "b1", Surfaces: surfaces}, list)}
		return b.paneFacts(nil, nil, now)["labs/b1"]
	}
	if got := facts(stopped, next); len(got) != 1 || got[0].Name != "agent" || got[0].OutOfQuota != "" || !got[0].Waiting {
		t.Errorf("while the new pane is there: %+v", got)
	}
	if got := facts(stopped); len(got) != 1 || got[0].OutOfQuota == "" {
		t.Errorf("after the new pane closes: %+v", got)
	}
	list.Panes[0].Agent = &running.Agent{Program: running.Claude, Conversation: "d"}
	if got := facts(stopped, next); len(got) != 2 || got[0].Name != "agent-stopped" {
		t.Errorf("another conversation in the stopped pane: %+v", got)
	}
	list.Panes[0].Agent = agent
	next.CarriedAt = now.Add(-3 * time.Hour).Unix()
	if got := facts(stopped, next); len(got) != 1 || got[0].OutOfQuota == "" {
		t.Errorf("a notice from after the carry-on: %+v", got)
	}
}

func TestRunningBays(t *testing.T) {
	got := runningBays(&running.List{Panes: []running.Pane{
		{Dock: "labs", Bay: "b1", Agent: &running.Agent{Program: "codex"}},
		{Dock: "labs", Bay: "b2"},
		{Agent: &running.Agent{Program: running.Claude}},
	}})
	if len(got) != 1 || !got["labs/b1"] || len(runningBays(nil)) != 0 {
		t.Errorf("%v", got)
	}
}
