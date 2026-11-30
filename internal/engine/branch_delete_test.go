package engine

import (
	"os"
	"testing"

	"github.com/commonfabric/bay/internal/git"
	"github.com/commonfabric/bay/internal/manifest"
)

// A branch is deleted by what the branch holds. HEAD, which is clean and
// landed in each case, says nothing about it.
func TestABranchThatHoldsOnlyLocalCommitsIsNotDeleted(t *testing.T) {
	for name, act := range map[string]func(*Engine, *git.Mock, *manifest.Bay) error{
		"detached and synced": func(e *Engine, g *git.Mock, b *manifest.Bay) error {
			g.SetBranch(b.Path, "")
			e.SyncAll()
			return nil
		},
		"closed": func(e *Engine, g *git.Mock, b *manifest.Bay) error {
			return e.BayClose("labs", b.ID, false)
		},
		"closed by force": func(e *Engine, g *git.Mock, b *manifest.Bay) error {
			return e.BayClose("labs", b.ID, true)
		},
		"tidied": func(e *Engine, g *git.Mock, b *manifest.Bay) error {
			_, err := e.BayTidy("labs", b.ID)
			return err
		},
	} {
		for _, landed := range []bool{true, false} {
			t.Run(name, func(t *testing.T) {
				eng, _ := testEngine(t)
				g := eng.Git.(*git.Mock)
				bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Branch: "feature"})
				if err != nil {
					t.Fatal(err)
				}
				if err := os.MkdirAll(bay.Path, 0o755); err != nil {
					t.Fatal(err)
				}
				g.SetBranch(bay.Path, "feature")
				eng.SyncAll()
				if !landed {
					g.SetBranchUnlanded(bay.Path, "feature")
				}
				if err := act(eng, g, bay); err != nil {
					t.Fatal(err)
				}
				if got := len(g.DeletedBranches()) > 0; got != landed {
					t.Errorf("landed %v: deleted %v", landed, got)
				}
			})
		}
	}
}

// A merged PR vouches for the branch only while the branch is what is
// checked out.
func TestAMergedPRVouchesOnlyForWhatIsCheckedOut(t *testing.T) {
	eng, _ := testEngine(t)
	g := eng.Git.(*git.Mock)
	bay := &manifest.Bay{ID: "b1", Type: manifest.BayTypeWorktree, Path: "/p",
		Worktree: &manifest.WorktreeAttrs{Branch: "feature", PR: "7"}}
	g.SetUnpushed("/p", true)
	g.SetLocalHeadInMergedPR("/p", "7", true)
	if !eng.branchSafeToDelete(bay, "feature") {
		t.Error("the checked out branch is in the merged PR")
	}
	g.SetBranchUnlanded("/p", "feature")
	if eng.branchSafeToDelete(bay, "feature") {
		t.Error("HEAD is not the branch")
	}
}
