package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/commonfabric/bay/internal/docket"
	"github.com/commonfabric/bay/internal/tmux"
)

func TestFitPopupKeepsAPopupInsideTheTerminal(t *testing.T) {
	for _, c := range []struct{ want, room, got int }{{40, 60, 40}, {58, 60, 58}, {59, 60, 58}, {75, 60, 58}, {75, 0, 75}} {
		if got := fitPopup(c.want, c.room); got != c.got {
			t.Errorf("fitPopup(%d, %d) = %d, want %d", c.want, c.room, got, c.got)
		}
	}
}

func TestSavedWidthIsReadBackAndACollapsedOneIsIgnored(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bay", "docket-view-width.json")
	if got := loadWidth(path, ""); got != 0 {
		t.Errorf("no saved width: got %d, want 0", got)
	}
	if err := saveWidth(path, "", 52); err != nil {
		t.Fatal(err)
	}
	if got := loadWidth(path, ""); got != 52 {
		t.Errorf("saved 52: got %d", got)
	}
	if err := saveWidth(path, "", 2); err != nil {
		t.Fatal(err)
	}
	if got := loadWidth(path, ""); got != 0 {
		t.Errorf("saved a collapsed width: got %d, want 0", got)
	}
}

func TestAWidthInDocketsFolderIsReadUntilTheNewFileIsSaved(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bay", "docket-view-width.json")
	old := filepath.Join(dir, "view-width.json")
	if err := os.WriteFile(old, []byte(`{"width":44}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := loadWidth(path, old); got != 44 {
		t.Errorf("old file only: got %d, want 44", got)
	}
	if err := saveWidth(path, old, 50); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Errorf("old file still there after a save: %v", err)
	}
	if got := loadWidth(path, old); got != 50 {
		t.Errorf("after save: got %d, want 50", got)
	}
}

func TestTheListKeepsItsWidthWhenTheTerminalChangesSize(t *testing.T) {
	// The view starts detached at 80 columns with the saved width 40.
	w := listWidth{drawn: 40, saved: 40, window: 80}
	// Attaching a terminal 200 columns wide makes tmux widen the list.
	if restore, save := w.changed(98, 200, false); restore != 40 || save {
		t.Errorf("attach: restore %d, save %v", restore, save)
	}
	// The list is given back its width, which is not saved again.
	if restore, save := w.changed(40, 200, false); restore != 0 || !save || w.saved != 40 {
		t.Errorf("after attach: restore %d, save %v, saved %d", restore, save, w.saved)
	}
	// Dragging the border is a width the person chose.
	if restore, save := w.changed(50, 200, false); restore != 0 || !save || w.saved != 50 {
		t.Errorf("drag: restore %d, save %v, saved %d", restore, save, w.saved)
	}
	// A zoomed pane or a collapsed list changes nothing.
	if restore, save := w.changed(200, 200, true); restore != 0 || save || w.saved != 50 {
		t.Errorf("zoom: restore %d, save %v, saved %d", restore, save, w.saved)
	}
}

func TestAMessageIsGivenToTmuxSoThatItShowsAsItIs(t *testing.T) {
	var calls [][]string
	showMessageWith(func(args ...string) (string, error) {
		calls = append(calls, args)
		return "", nil
	}, 3000, "bay#355 is 100% done\x1b[31m #{session_name}")
	want := []string{"display-message", "-C", "-d", "3000", tmux.PastList + `bay####355 is 100%% done\u{1b}[31m ####{session_name}`}
	if len(calls) != 1 || !slices.Equal(calls[0], want) {
		t.Errorf("tmux was given %q, want %q", calls, want)
	}
}

func TestTheShownRowAndTheFoldsAreSavedAndReadBack(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bay", "docket-view-row.json")
	if got := loadViewState(path); got.Row != "" || len(got.Folded) != 0 {
		t.Errorf("nothing saved: %+v", got)
	}
	want := viewState{Row: "\x00docket", Folded: []string{"people", "tooling"}}
	if err := saveViewState(path, want); err != nil {
		t.Fatal(err)
	}
	if got := loadViewState(path); !reflect.DeepEqual(got, want) {
		t.Errorf("read back %+v", got)
	}
	// A file that holds only a row, as an earlier list wrote it, is read.
	if err := os.WriteFile(path, []byte(`{"row":"restart"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := loadViewState(path); got.Row != "restart" || len(got.Folded) != 0 {
		t.Errorf("an older file: %+v", got)
	}
}

func TestMarksAndHotlistMoveIntoTheRootItemsFolder(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("view-marks.json", `{"a":"docket","d":"the desk"}`)
	write("view-hotlist.json", `["docket","bay-tool"]`)
	marks := loadMarks(dir)
	if len(marks) != 2 || marks["a"] != "docket" || marks["d"] != docket.DeskRow {
		t.Errorf("old marks read as %v", marks)
	}
	if got := loadHotlist(dir); len(got) != 2 || got[1] != "bay-tool" {
		t.Errorf("old hotlist read as %v", got)
	}
	marks["b"] = "bay-tool"
	if err := saveMarks(dir, marks); err != nil {
		t.Fatal(err)
	}
	if err := saveHotlist(dir, []string{"bay-tool"}); err != nil {
		t.Fatal(err)
	}
	for _, old := range []string{"view-marks.json", "view-hotlist.json"} {
		if _, err := os.Stat(filepath.Join(dir, old)); !os.IsNotExist(err) {
			t.Errorf("%s still there after a save: %v", old, err)
		}
	}
	var saved map[string]string
	data, err := os.ReadFile(filepath.Join(dir, "items", "_root", "marks.json"))
	if err != nil || json.Unmarshal(data, &saved) != nil || saved["d"] != "_root" || saved["b"] != "bay-tool" {
		t.Errorf("marks.json = %s, %v", data, err)
	}
	if got := loadHotlist(dir); len(got) != 1 || got[0] != "bay-tool" {
		t.Errorf("hotlist after save = %v", got)
	}
}

func TestViewBayKeysAreAllOnesTheViewKnowsHowToBind(t *testing.T) {
	for _, k := range viewBayKeys() {
		if !k.Tmux && k.Verb != "run-shell" && !strings.HasPrefix(k.Verb, "display-popup") {
			t.Errorf("key %s %s runs %q through %q, which the view does not bind", k.Table, k.Key, k.Command, k.Verb)
		}
	}
}

func TestTheTwinBackgroundContinuesAfterAStyledSpan(t *testing.T) {
	line := docket.Line{Spans: []docket.Span{{Text: "▾ people", Style: "area"}, {Text: " x"}}}
	want := twinStyle + styles["area"] + "▾ people\x1b[0m" + twinStyle + " x"
	if got := styledOn(line, twinStyle); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestABayIsBusyWhenAClaudeProcessInOneOfItsWindowsIsBusy(t *testing.T) {
	windows := map[string][]string{
		"loom/b1": {"loom\t@10", "loom\t@11"},
		"loom/b2": {"loom\t@20"},
		"bay/b3":  {"bay\t@30"},
	}
	records := []processRecord{
		{PID: 1, Status: "busy", Tmux: "loom:@11.%5"},
		{PID: 2, Status: "idle", Tmux: "loom:@20.%6"},
		{PID: 3, Status: "shell", Tmux: "bay:@30.%7"},
		// A window keeps its id when it moves to another session.
		{PID: 4, Status: "busy", Tmux: "elsewhere:@30.%8"},
		{PID: 5, Status: "busy", Tmux: "loom:@99.%9"},
		{PID: 6, Status: "busy"},
	}
	got := busyIn(windows, records)
	if want := map[string]bool{"loom/b1": true, "bay/b3": true}; !reflect.DeepEqual(got, want) {
		t.Errorf("busyIn = %v, want %v", got, want)
	}
}

func TestRunningRecordsSkipsTheRecordsOfEndedProcesses(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	write := func(login string, pid int, status string) {
		dir := filepath.Join(home, login, "sessions")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		data, _ := json.Marshal(map[string]any{"pid": pid, "status": status, "tmux": "s:@1.%1"})
		if err := os.WriteFile(filepath.Join(dir, strconv.Itoa(pid)+".json"), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(".claude", os.Getpid(), "busy")
	write(".claude2", 1<<30, "busy")
	got := runningRecords()
	if len(got) != 1 || got[0].PID != os.Getpid() || got[0].Status != "busy" || got[0].Tmux != "s:@1.%1" {
		t.Errorf("runningRecords = %+v, want only this process's record", got)
	}
}
