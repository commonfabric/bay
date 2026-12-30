package engine

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/commonfabric/bay/internal/git"
	"github.com/commonfabric/bay/internal/manifest"
)

// folderFor reserves a bay for the item and returns its folder's name.
func folderFor(t *testing.T, eng *Engine, dir, item string) string {
	t.Helper()
	repo := filepath.Join(filepath.Dir(eng.manifestPath), "repos", "labs")
	named, taken := eng.folderNamesOf(repo, item)
	id, folder, err := eng.reserveBay(dir, named, taken)
	if err != nil {
		t.Fatal(err)
	}
	if !manifest.IsBayID(id) {
		t.Fatalf("id %q", id)
	}
	if folder == id {
		return "its number"
	}
	return folder
}

func TestAWorktreesFolderIsNamedAfterItsItem(t *testing.T) {
	eng, dir := testEngine(t)
	eng.Git.(*git.Mock).SetTopLevelNames(filepath.Join(dir, "repos", "labs"), []string{"src", "Docs", "docs-2", "README.md"}, nil)
	dir = filepath.Join(dir, "wt")
	write(t, filepath.Join(dir, "taken", "file"), "")
	for _, c := range [][2]string{
		{"search", "search"}, {"search", "search-2"}, {"search", "search-3"}, {"search-2", "search-2-2"},
		{"taken", "taken-2"}, {"home", "home-2"}, {"b1500", "b1500-2"},
		{"labs", "labs-2"}, {"src", "src-2"}, {"docs", "docs-3"},
		{"fix.login", "its number"}, {"fix_login", "its number"}, {"fix--login", "its number"},
		{strings.Repeat("a", 101), "its number"},
		{"", "its number"}, {"../up", "its number"}, {"Upper", "its number"},
	} {
		if got := folderFor(t, eng, dir, c[0]); got != c[1] {
			t.Errorf("item %q: folder %q, want %q", c[0], got, c[1])
		}
	}
	if got := folderFor(t, eng, dir+"2", "search"); got != "search" {
		t.Errorf("in another repository's folder: %q", got)
	}
}

func TestAWorktreesFolderIsNotGivenOutAgain(t *testing.T) {
	eng, dir := testEngine(t)
	wt := filepath.Join(dir, "wt")
	bay := func(name string) string {
		return `{"version":7,"docks":[{"name":"labs","path":"` + dir + `/repos/labs","bays":[{"id":"b1001","type":"worktree","path":"` + wt + `/` + name + `","surfaces":[]}]}]}`
	}
	write(t, eng.manifestPath, bay("open"))
	write(t, eng.archivePath, bay("closed"))
	if a, b := folderFor(t, eng, wt, "open"), folderFor(t, eng, wt, "closed"); a != "open-2" || b != "closed-2" {
		t.Errorf("got %s, %s", a, b)
	}
	// The list of folders alone also keeps a name.
	write(t, eng.manifestPath, `{"version":7,"docks":[]}`)
	if err := os.Remove(eng.archivePath); err != nil {
		t.Fatal(err)
	}
	if got := folderFor(t, eng, wt, "open"); got != "open" {
		t.Errorf("a name in no record: %s", got)
	}
	if got := folderFor(t, eng, wt, "open"); got != "open-3" {
		t.Errorf("got %s", got)
	}
}

func TestAWorktreesFolderIsItsNumberWhenUseIsNotKnown(t *testing.T) {
	eng, dir := testEngine(t)
	reserve(t, eng)
	write(t, eng.archivePath, "not json")
	if got := folderFor(t, eng, dir, "search"); got != "its number" {
		t.Errorf("with an archive that cannot be read: %s", got)
	}
	if err := os.Remove(eng.archivePath); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(filepath.Dir(eng.manifestPath), worktreeFoldersFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := folderFor(t, eng, dir, "search"); got != "its number" {
		t.Errorf("with a list that cannot be read: %s", got)
	}
	eng, dir = testEngine(t)
	eng.Git.(*git.Mock).SetTopLevelNames(filepath.Join(dir, "repos", "labs"), nil, errors.New("no HEAD"))
	if got := folderFor(t, eng, dir, "search"); got != "its number" {
		t.Errorf("with a repository that cannot be read: %s", got)
	}
}

func TestABayInAFolderNamedAfterItsItemKeepsItsNumberInItsLabel(t *testing.T) {
	bay := &manifest.Bay{ID: "b1001", Type: manifest.BayTypeWorktree, Path: "/w/labs-worktrees/search"}
	if got := BayCompactLabel(bay); got != "b1001" {
		t.Errorf("label %q", got)
	}
	bay.Name = "fix"
	if got := BayCompactLabel(bay); got != "b1001.fix" {
		t.Errorf("label %q", got)
	}
	bay.Type = manifest.BayTypeExternal
	if got := BayCompactLabel(bay); got != "search.fix" {
		t.Errorf("label of an external bay %q", got)
	}
}

func TestAWorktreesFolderIsFoundThroughALink(t *testing.T) {
	eng, dir := testEngine(t)
	wt, link := filepath.Join(dir, "wt"), filepath.Join(dir, "link")
	if err := os.Mkdir(wt, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(wt, link); err != nil {
		t.Fatal(err)
	}
	if a, b := folderFor(t, eng, link, "search"), folderFor(t, eng, wt, "search"); a != "search" || b != "search-2" {
		t.Errorf("got %s, %s", a, b)
	}
}

func TestTheListOfFoldersGoesOnAfterALineWithNoEnd(t *testing.T) {
	eng, dir := testEngine(t)
	wt := filepath.Join(dir, "wt")
	write(t, filepath.Join(dir, worktreeFoldersFile), filepath.Join(wt, "one")+"\n"+filepath.Join(wt, "tw"))
	for _, want := range []string{"search", "search-2"} {
		if got := folderFor(t, eng, wt, "search"); got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	}
	if got := folderFor(t, eng, wt, "one"); got != "one-2" {
		t.Errorf("got %s", got)
	}
}
