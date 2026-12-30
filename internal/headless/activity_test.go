package headless

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestActivityReadsCodexEventsAsTheyAreWritten(t *testing.T) {
	r := Record{EventsPath: filepath.Join(t.TempDir(), "events.jsonl")}
	var a Activity
	if err := a.Read(r); err != nil || a.Steps != nil {
		t.Fatalf("with no events: %+v, %v", a.Steps, err)
	}
	add := func(text string) {
		t.Helper()
		f, err := os.OpenFile(r.EventsPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if _, err := f.WriteString(text); err != nil {
			t.Fatal(err)
		}
		if err := a.Read(r); err != nil {
			t.Fatal(err)
		}
	}
	add(`{"type":"thread.started","thread_id":"c"}
{"type":"item.completed","item":{"id":"i0","type":"agent_message","text":"I start."}}
{"type":"item.started","item":{"id":"i1","type":"tool_call","tool":"exec"}}
{"type":"item.started","item":{"id":"i2","type":"command_execution","command":"/bin/zsh -lc 'go test ./...'","exit_code":null,"status":"in_progress"}}
{"type":"item.completed","item":{"id":"i2","type":"command_exec`)
	want := []Step{{Kind: StepMessage, Text: "I start.", id: "i0"}, {Kind: StepCommand, Text: "go test ./...", Running: true, id: "i2"}}
	if !reflect.DeepEqual(a.Steps, want) {
		t.Fatalf("steps = %+v", a.Steps)
	}
	add(`ution","command":"/bin/zsh -lc 'go test ./...'","aggregated_output":"FAIL\n","exit_code":1,"status":"failed"}}
{"type":"item.completed","item":{"id":"i3","type":"file_change","changes":[{"path":"/a.go","kind":"add"}],"status":"completed"}}
{"type":"item.completed","item":{"id":"i4","type":"web_search","query":"go flock"}}
not json
{"type":"turn.failed","error":{"message":"out of quota"}}
`)
	want = append(want[:1], Step{Kind: StepCommand, Text: "go test ./...", Output: "FAIL\nexit status 1", Failed: true, id: "i2"},
		Step{Kind: StepFiles, Text: "add /a.go", id: "i3"}, Step{Kind: StepTool, Text: "web search go flock", id: "i4"},
		Step{Kind: StepError, Text: "out of quota", Failed: true})
	if !reflect.DeepEqual(a.Steps, want) {
		t.Fatalf("steps = %+v\nwant    %+v", a.Steps, want)
	}
}

func TestActivityReadsClaudeEvents(t *testing.T) {
	r := Record{EventsPath: filepath.Join(t.TempDir(), "events.jsonl")}
	events := `{"type":"system","subtype":"init","session_id":"s"}
{"type":"assistant","message":{"content":[{"type":"text","text":"I read."},{"type":"tool_use","id":"t1","name":"Read","input":{"file_path":"/a"}}]}}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"x","is_error":true}]}}
{"type":"result","result":"done"}
`
	if err := os.WriteFile(r.EventsPath, []byte(events), 0o600); err != nil {
		t.Fatal(err)
	}
	var a Activity
	if err := a.Read(r); err != nil {
		t.Fatal(err)
	}
	want := []Step{{Kind: StepMessage, Text: "I read."}, {Kind: StepTool, Text: `Read {"file_path":"/a"}`, Failed: true, id: "t1"}}
	if !reflect.DeepEqual(a.Steps, want) {
		t.Fatalf("steps = %+v", a.Steps)
	}
}

func TestPlainCommandAndTail(t *testing.T) {
	for in, want := range map[string]string{
		"/bin/zsh -lc 'ls -l'":            "ls -l",
		"/bin/bash -lc ls":                "ls",
		"/bin/zsh -lc \"a\nb\"":           "a\nb",
		`/bin/zsh -lc 'it'"'"'s'`:         `'it'"'"'s'`,
		"go test":                         "go test",
		"/usr/bin/env FOO=1 zsh -lc 'ls'": "/usr/bin/env FOO=1 zsh -lc 'ls'",
	} {
		if got := plainCommand(in); got != want {
			t.Errorf("plainCommand(%q) = %q, want %q", in, got, want)
		}
	}
	if got := tail(strings.Repeat("0123456789\n", 1000)); len(got) > outputKept || !strings.HasPrefix(got, "0123456789\n") {
		t.Errorf("tail kept %d bytes from %q", len(got), got[:12])
	}
}
