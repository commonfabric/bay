package cli

import (
	"errors"
	"strings"
	"testing"

	"github.com/commonfabric/bay/internal/engine"
)

func TestCarryOnLine(t *testing.T) {
	a := engine.AutoCarryOn{
		StoppedPane: engine.StoppedPane{Dock: "labs", Bay: "b1", Surface: "agent", Limit: "weekly"},
		Result:      &engine.CarryOnResult{Account: "second", Surface: "agent"},
	}
	if got := carryOnLine("labs/b1", a); !strings.Contains(got, "labs/b1 stopped at its login's weekly limit") ||
		!strings.Contains(got, "under login second, in the pane agent") || !strings.Contains(got, "question") {
		t.Errorf("carried on: %s", got)
	}
	a.Result, a.Err = nil, errors.New("Claude did not start")
	if got := carryOnLine("labs/b1", a); !strings.Contains(got, "could not: Claude did not start") {
		t.Errorf("not started: %s", got)
	}
}
