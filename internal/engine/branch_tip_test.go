package engine

import (
	"os"
	"testing"

	"github.com/commonfabric/bay/internal/config"
	"github.com/commonfabric/bay/internal/git"
)

// tipMovingGit moves a branch while its worktree is being removed, as a
// commit made after close's checks would.
type tipMovingGit struct {
	*git.Mock
	repo, branch string
}

func (g tipMovingGit) RemoveWorktree(repoPath, worktreePath string, force bool) error {
	g.SetBranchTip(g.repo, g.branch, "later")
	return g.Mock.RemoveWorktree(repoPath, worktreePath, force)
}

func TestCloseKeepsABranchThatMovedAfterItsChecks(t *testing.T) {
	for _, force := range []bool{false, true} {
		eng, _ := testEngine(t)
		mock := eng.Git.(*git.Mock)
		bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Branch: "fix/late"})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(bay.Path, 0o755); err != nil {
			t.Fatal(err)
		}
		m, err := eng.LoadManifest()
		if err != nil {
			t.Fatal(err)
		}
		repo := config.ExpandPath(m.FindDock("labs").Path)
		eng.Git = tipMovingGit{Mock: mock, repo: repo, branch: "fix/late"}
		if err := eng.BayClose("labs", bay.ID, force); err != nil {
			t.Fatalf("force %v: %v", force, err)
		}
		if deleted := mock.DeletedBranches(); len(deleted) != 0 {
			t.Errorf("force %v: deleted %v after the branch moved", force, deleted)
		}
		if refused := mock.Calls("DeleteBranchAtRefused"); len(refused) != 1 {
			t.Errorf("force %v: refused deletes = %v, want one", force, refused)
		}
	}
}
