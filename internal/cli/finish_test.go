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
	commits := &manifest.CloseBlock{Kind: manifest.BlockCommits, Commits: 2}
	for name, c := range map[string]struct {
		shown, now *manifest.CloseBlock
		item       string
		refuse     bool // an unforced close is refused
		forced     []bool
	}{
		"clean":              {nil, nil, "job", false, []bool{false}},
		"files":              {files, files, "job", true, []bool{true}},
		"pushed commits":     {commits, commits, "job", false, []bool{false}},
		"local commits":      {commits, commits, "job", true, []bool{false, true}},
		"files since":        {nil, files, "job", true, nil},
		"commits since":      {files, commits, "job", true, nil},
		"another item's bay": {files, files, "other", true, nil},
		"clean and refused":  {nil, nil, "job", true, []bool{false}},
	} {
		t.Run(name, func(t *testing.T) {
			var forced []bool
			_, err := finishWith(docket.Finish{Item: "job", Bays: []docket.FinishBay{{Ref: "bay/b5", Found: c.shown}}},
				func(string) (*manifest.CloseBlock, string) { return c.now, c.item },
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
