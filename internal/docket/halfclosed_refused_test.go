package docket

import (
	"strings"
	"testing"

	"github.com/commonfabric/bay/internal/manifest"
)

// x on a bay whose close is refused says why and what to do, and does not
// name a command that is refused in the same way.
func TestXOnARefusedBaySaysWhatToDo(t *testing.T) {
	s := &Sidebar{}
	detail := "not closing the bay labs:b1, and nothing was changed: ... Run `bay recover`, or wait for the recovery to finish, and close it then"
	s.AskBayClose(BayClose{Ref: "labs/b1"}, FinishBay{Ref: "labs/b1", Refused: true,
		Found: &manifest.CloseBlock{Kind: manifest.BlockError, Detail: detail}})
	if !strings.Contains(s.notice, "`bay recover`") || strings.Contains(s.notice, "bay close b1") || s.pending != "" {
		t.Errorf("notice %q, pending %q", s.notice, s.pending)
	}
}
