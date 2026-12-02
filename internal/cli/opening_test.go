package cli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/commonfabric/bay/internal/config"
	"github.com/commonfabric/bay/internal/docket"
)

func TestEditOpening(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	write := func(text string) func(string) error {
		return func(file string) error { return os.WriteFile(file, []byte(text), 0o600) }
	}
	keep := func(string) error { return nil }
	for name, c := range map[string]struct {
		edit       func(string) error
		ok, edited bool
	}{
		"unchanged": {keep, true, false},
		"changed":   {write("one\n\ntwo\n"), true, true},
		"empty":     {write("\n"), false, false},
		"dash":      {write("-x"), false, false},
		"failed":    {func(string) error { return errors.New("exit 1") }, false, false},
	} {
		r := editOpening(docket.StartRequest{Item: "a", Role: "review"}, "the default", c.edit)
		if r.ok != c.ok || (r.file != "") != c.edited || (r.note == "") != c.ok {
			t.Errorf("%s: %+v", name, r)
		}
		if r.file != "" {
			again := editOpening(docket.StartRequest{Item: "a", Opening: r.file}, "the default", keep)
			if data, _ := os.ReadFile(again.file); string(data) != "one\n\ntwo\n" {
				t.Errorf("edited again: %q", data)
			}
			os.Remove(again.file)
		}
	}
	if left, _ := os.ReadDir(os.Getenv("TMPDIR")); len(left) != 0 {
		t.Errorf("files left: %v", left)
	}
}

func TestEditOpeningRefusesWhatAnAgentCannotTake(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	for name, text := range map[string]string{
		"one word": "update", "zero byte": "before\x00after it", "long": strings.Repeat("a b ", openingLimit),
	} {
		r := editOpening(docket.StartRequest{Item: "a", Role: "review"}, "the default", func(file string) error {
			return os.WriteFile(file, []byte(text), 0o600)
		})
		if r.ok || r.note == "" {
			t.Errorf("%s: %+v", name, r)
		}
	}
	if left, _ := os.ReadDir(os.Getenv("TMPDIR")); len(left) != 0 {
		t.Errorf("files left: %v", left)
	}
}

// openingFile returns the name of a new file, and whether a file is there.
func openingFile(t *testing.T) (file string, there func() bool) {
	t.Helper()
	file = filepath.Join(t.TempDir(), "opening")
	if err := os.WriteFile(file, []byte("Build it."), 0o600); err != nil {
		t.Fatal(err)
	}
	return file, func() bool { _, err := os.Stat(file); return err == nil }
}

func TestOpeningFilesAreRemoved(t *testing.T) {
	for name, c := range map[string]struct {
		run  func(file string)
		kept bool
	}{
		"given up":            {func(f string) { releaseOpening(f, "", docket.None) }, false},
		"still held":          {func(f string) { releaseOpening(f, f, docket.None) }, true},
		"handed to the start": {func(f string) { releaseOpening(f, "", docket.StartSession) }, true},
		"unused edit":         {func(f string) { openingResult{file: f}.settle(false) }, false},
		"unused edit of it":   {func(f string) { openingResult{req: docket.StartRequest{Opening: f}}.settle(false) }, false},
		"used edit":           {func(f string) { openingResult{file: f}.settle(true) }, true},
		"duplicate start": {func(f string) {
			s := startsInProgress{}
			s.begin(docket.StartRequest{Item: "a", Role: "review"})
			s.begin(docket.StartRequest{Item: "a", Role: "review", Opening: f})
		}, false},
		"first start": {func(f string) { startsInProgress{}.begin(docket.StartRequest{Item: "a", Opening: f}) }, true},
	} {
		file, there := openingFile(t)
		c.run(file)
		if there() != c.kept {
			t.Errorf("%s: kept = %v", name, there())
		}
	}
}

// A stand-in for bay records its arguments and prints what is given to it.
func TestStartSessionPassesTheRoleAndTheOpening(t *testing.T) {
	dir := t.TempDir()
	stub := filepath.Join(dir, "stub")
	script := "#!/bin/sh\necho \"$@\" > '" + dir + "/args'\necho 'Started an agent on a in labs/b7 with the role review.'\n"
	if err := os.WriteFile(stub, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	was := startProgram
	startProgram = func() (string, error) { return stub, nil }
	t.Cleanup(func() { startProgram = was })
	file, there := openingFile(t)
	r := startSession(docket.StartRequest{Item: "a", Dock: "labs", Role: "review", Opening: file})
	args, _ := os.ReadFile(filepath.Join(dir, "args"))
	want := "start a --dock labs --role=review --prompt-file=" + file + "\n"
	if string(args) != want {
		t.Errorf("arguments = %q, want %q", args, want)
	}
	if !r.ok || r.bay != "labs/b7" || r.role != "review" || r.key != startKey(docket.StartRequest{Item: "a", Role: "review"}) {
		t.Errorf("result = %+v", r)
	}
	if there() {
		t.Error("the opening file was kept after the start")
	}
}

func TestStartedBay(t *testing.T) {
	for text, want := range map[string]string{
		"Started an agent on a in labs/b7.": "labs/b7",
		"Item a already has a bay with the role review: labs/b6.\nStarted an agent on a in labs/b7 with the role review.": "labs/b7",
		"Warning: no": "",
	} {
		if got := startedBay(text); got != want {
			t.Errorf("%q: %q", text, got)
		}
	}
}

func TestPopupEditorReplacesOneWithAWindowOfItsOwn(t *testing.T) {
	t.Setenv("EDITOR", "")
	for editor, want := range map[string]string{"code": "vi", "nano": "nano"} {
		t.Setenv("VISUAL", editor)
		if got, err := popupEditor(&config.Config{}); err != nil || got != want {
			t.Errorf("%s: %q, %v", editor, got, err)
		}
	}
}
