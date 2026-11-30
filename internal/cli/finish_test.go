package cli

import (
	"errors"
	"slices"
	"testing"

	"github.com/commonfabric/bay/internal/docket"
	"github.com/commonfabric/bay/internal/manifest"
)

func TestCloseArgs(t *testing.T) {
	got := closeArgs("job", "dropped", "why", true, []string{"q1", "t2"})
	want := []string{"close", "job", "dropped", "why", "--keep-bays", "--ignore-questions", "q1,t2"}
	if !slices.Equal(got, want) {
		t.Error(got)
	}
	if got := closeArgs("job", "finished", "", false, nil); !slices.Equal(got, []string{"close", "job", "finished"}) {
		t.Error(got)
	}
}

func TestFinishForcesOnlyWhatThePersonWasShown(t *testing.T) {
	files := &manifest.CloseBlock{Kind: manifest.BlockFiles, Files: 3}
	ignored := &manifest.CloseBlock{Kind: manifest.BlockIgnored, Ignored: 2, IgnoredNames: ".env\nkey"}
	both := &manifest.CloseBlock{Kind: manifest.BlockCommits, Commits: 1, Ignored: 2, IgnoredNames: ".env\nkey"}
	failed := &manifest.CloseBlock{Kind: manifest.BlockError, Detail: "no"}
	commits := &manifest.CloseBlock{Kind: manifest.BlockCommits, Commits: 2}
	for name, c := range map[string]struct {
		shown, now *manifest.CloseBlock
		item       string
		refuse     bool // an unforced close is refused
		forced     []bool
		snapshot   string
	}{
		"clean":                      {nil, nil, "job", false, []bool{false}, ""},
		"files":                      {files, files, "job", true, []bool{true}, ""},
		"pushed commits":             {commits, commits, "job", false, []bool{false}, ""},
		"local commits":              {commits, commits, "job", true, []bool{false, true}, ""},
		"files since":                {nil, files, "job", true, nil, ""},
		"commits since":              {files, commits, "job", true, nil, ""},
		"another item's bay":         {files, files, "other", true, nil, ""},
		"same counts, other content": {files, files, "job", true, nil, "other"},
		"commits, other content":     {commits, commits, "job", true, nil, "other"},
		"ignored files":              {ignored, ignored, "job", false, []bool{false}, ""},
		"ignored, refused":           {ignored, ignored, "job", true, []bool{false}, ""},
		"ignored and commits":        {both, both, "job", true, []bool{false, true}, ""},
		"ignored, other content":     {ignored, ignored, "job", true, nil, "other"},
		"unchecked":                  {failed, failed, "job", true, nil, ""},
		"clean and refused":          {nil, nil, "job", true, []bool{false}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			var forced []bool
			_, err := finishWith(docket.Finish{Item: "job", Bays: []docket.FinishBay{{Ref: "bay/b5", Found: c.shown}}},
				func(string) (docket.FinishBay, string) {
					return docket.FinishBay{Found: c.now, Snapshot: c.snapshot}, c.item
				},
				func() bool { return true },
				func(b docket.BayClose) (string, error) {
					forced = append(forced, b.Force)
					if c.refuse && !b.Force {
						return "", errors.New("refused")
					}
					return "", nil
				})
			if !slices.Equal(forced, c.forced) {
				t.Errorf("forced %v, want %v", forced, c.forced)
			}
			if closed := len(forced) > 0 && (forced[len(forced)-1] || !c.refuse); closed != (err == nil) {
				t.Errorf("closed %v, error %v", closed, err)
			}
		})
	}
}

func TestFinishEndsOnlyASessionThePersonWasShown(t *testing.T) {
	for _, c := range []struct {
		shown, now string
		closes     bool
	}{{"", "", true}, {"session working", "session working", true}, {"session working", "", true},
		{"", "session working", false}, {"running vim", "session working", false}} {
		closed := false
		_, err := finishWith(docket.Finish{Item: "job", Bays: []docket.FinishBay{{Ref: "bay/b5", Session: c.shown}}},
			func(string) (docket.FinishBay, string) { return docket.FinishBay{Session: c.now}, "job" },
			func() bool { return true }, func(docket.BayClose) (string, error) { closed = true; return "", nil })
		if closed != c.closes || (err == nil) != c.closes {
			t.Errorf("%+v: closed %v, %v", c, closed, err)
		}
	}
}

func TestFinishLeavesAReopenedItemAndAWindowThatIsNotTheBays(t *testing.T) {
	for name, c := range map[string]struct {
		closed  bool
		foreign string
	}{"reopened": {false, ""}, "foreign": {true, "window @3"}} {
		t.Run(name, func(t *testing.T) {
			_, err := finishWith(docket.Finish{Item: "job", Bays: []docket.FinishBay{{Ref: "bay/b5"}}},
				func(string) (docket.FinishBay, string) { return docket.FinishBay{Foreign: c.foreign}, "job" },
				func() bool { return c.closed },
				func(docket.BayClose) (string, error) { t.Error("closed"); return "", nil })
			if err == nil {
				t.Error("no error")
			}
		})
	}
}

func TestShowMessageKeepsThePanesDrawn(t *testing.T) {
	for _, old := range []bool{false, true} {
		var calls []string
		showMessageWith(func(args ...string) (string, error) {
			calls = append(calls, args[1])
			if old && args[1] == "-C" {
				return "", errors.New("unknown flag")
			}
			return "", nil
		}, 3000, "text")
		want := []string{"-C"}
		if old {
			want = []string{"-C", "-d"}
		}
		if !slices.Equal(calls, want) {
			t.Errorf("old %v: %v", old, calls)
		}
	}
}
