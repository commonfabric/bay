package cli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/commonfabric/bay/internal/engine"
	"github.com/commonfabric/bay/internal/manifest"
)

func TestItemAllSaysWhyABayCouldNotBeClosed(t *testing.T) {
	eng, _, _, _ := testNavEngine(t)
	bay, err := eng.BayNew(engine.BayNewOptions{Dock: "labs"})
	if err != nil {
		t.Fatal(err)
	}
	if err := eng.BaySetItem("labs", bay.ID, "job", nil, false); err != nil {
		t.Fatal(err)
	}
	list := func() string {
		var out bytes.Buffer
		if err := runItemAll(eng, &out, true); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	if strings.Contains(list(), "close_blocked") {
		t.Error("a bay that nothing blocks has a reason")
	}
	_ = eng.SetCloseBlock("labs", bay.ID, "job", &manifest.CloseBlock{Kind: manifest.BlockFiles, Files: 3})
	if out := list(); !strings.Contains(out, `"close_blocked": "3 files"`) {
		t.Error(out)
	}
}

// A test binary never gets a cleanup, whatever data it uses.
func TestNoCleanupInATest(t *testing.T) {
	if itemCleanup("", nil) != nil {
		t.Error("the cleanup runs in a test")
	}
}
