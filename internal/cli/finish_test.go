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
	want := []string{"close", "job", "dropped", "why", "--in-list", "--keep-bays", "--ignore-questions", "q1,t2"}
	if !slices.Equal(got, want) {
		t.Error(got)
	}
	if got := closeArgs("job", "finished", "", false, nil); !slices.Equal(got, []string{"close", "job", "finished", "--in-list"}) {
		t.Error(got)
	}
}

func TestFinishLeavesWhatCouldNotBeCheckedAndGoesOn(t *testing.T) {
	failed := &manifest.CloseBlock{Kind: manifest.BlockError, Detail: "no"}
	var asked []string
	_, err := finishWith(docket.Finish{Item: "job", Bays: []docket.FinishBay{{Ref: "bay/b5", Found: failed}, {Ref: "bay/b6"}, {Ref: "bay/b7"}}},
		func(item string, b docket.FinishBay) error {
			asked = append(asked, b.Ref)
			if b.Ref == "bay/b6" {
				return errors.New("no")
			}
			return nil
		})
	if err == nil || !slices.Equal(asked, []string{"bay/b6", "bay/b7"}) {
		t.Error(asked, err)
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
