package backup

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/transcript"
)

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "bay-backup-test-*")
	if err != nil {
		panic(err)
	}
	global := filepath.Join(dir, "gitconfig")
	_ = os.WriteFile(global, []byte("[user]\n\tname = Test\n\temail = test@test.com\n[init]\n\tdefaultBranch = main\n[protocol \"file\"]\n\tallow = always\n"), 0o644)
	os.Setenv("GIT_CONFIG_GLOBAL", global)
	os.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

func run(t *testing.T, dir string, name string, args ...string) string {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s %s: %v\n%s", name, strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// fixture is a dock whose checkout was cloned from origin, with two
// worktree bays. b1 holds a commit on no remote, a changed file, a new
// file and an ignored file. b2 holds a commit that was pushed to a branch
// since deleted on origin, whose remote-tracking ref is still here, as
// after a pull request is merged and its branch deleted.
type fixture struct {
	root, origin, url, dock, bay, bay2 string
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := fixture{
		root:   root,
		origin: filepath.Join(root, "origin.git"),
		dock:   filepath.Join(root, "projects", "app"),
		bay:    filepath.Join(root, "projects", "app-worktrees", "b1"),
		bay2:   filepath.Join(root, "projects", "app-worktrees", "b2"),
	}
	// A file:// URL makes clone fetch only what origin's refs reach, as
	// over a network, and not copy every object as a local path would.
	f.url = "file://" + f.origin
	run(t, root, "git", "init", "-q", "--bare", f.origin)
	run(t, root, "git", "clone", "-q", f.url, f.dock)
	write(t, filepath.Join(f.dock, "a.txt"), "one\n")
	write(t, filepath.Join(f.dock, ".gitignore"), "ignored/\n")
	run(t, f.dock, "git", "add", "-A")
	run(t, f.dock, "git", "commit", "-q", "-m", "first")
	run(t, f.dock, "git", "push", "-q", "origin", "main")

	run(t, f.dock, "git", "worktree", "add", "-q", "-b", "feature", f.bay)
	write(t, filepath.Join(f.bay, "a.txt"), "two\n")
	run(t, f.bay, "git", "commit", "-q", "-am", "unpushed")
	write(t, filepath.Join(f.bay, "a.txt"), "three\n")
	write(t, filepath.Join(f.bay, "new.txt"), "new\n")
	write(t, filepath.Join(f.bay, "ignored", "big.bin"), "ignored\n")

	run(t, f.dock, "git", "worktree", "add", "-q", "-b", "f2", f.bay2, "main")
	write(t, filepath.Join(f.bay2, "b.txt"), "pushed\n")
	run(t, f.bay2, "git", "add", "-A")
	run(t, f.bay2, "git", "commit", "-q", "-m", "pushed, then deleted")
	run(t, f.bay2, "git", "push", "-q", "origin", "f2")
	run(t, f.origin, "git", "branch", "-q", "-D", "f2")
	run(t, f.origin, "git", "gc", "-q", "--prune=now")
	return f
}

func (f fixture) manifest() *manifest.Manifest {
	return &manifest.Manifest{Docks: []manifest.Dock{{
		Name: "app",
		Path: f.dock,
		Bays: []manifest.Bay{
			{ID: "b1", Type: manifest.BayTypeWorktree, Path: f.bay},
			{ID: "b2", Type: manifest.BayTypeWorktree, Path: f.bay2},
		},
	}}}
}

// objects lists the files of a repository's object store.
func objects(t *testing.T, repo string) string {
	t.Helper()
	var out []string
	_ = filepath.WalkDir(filepath.Join(repo, ".git", "objects"), func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			out = append(out, p)
		}
		return nil
	})
	return strings.Join(out, "\n")
}

func TestStageRecordsWorkWithoutChangingTheCheckout(t *testing.T) {
	f := newFixture(t)
	before := run(t, f.bay, "git", "status", "--porcelain")
	objectsBefore := objects(t, f.dock)
	dataDir := filepath.Join(f.root, "data")

	res, err := Stage(context.Background(), Source{Manifest: f.manifest(), DataDir: dataDir, Home: f.root})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Warnings) > 0 {
		t.Fatalf("warnings: %v", res.Warnings)
	}
	if len(res.Work) != 2 {
		t.Fatalf("work = %+v, want two bays", res.Work)
	}
	w := res.Work[0]
	if w.Commits != 1 || !w.Changed || w.Branch != "feature" {
		t.Errorf("work = %+v, want one commit copied, changed files, branch feature", w)
	}
	// The remote-tracking ref origin/f2 still names b2's commit, which
	// origin no longer has.
	if w2 := res.Work[1]; w2.Commits != 1 || w2.Changed {
		t.Errorf("work = %+v, want the commit of the deleted branch copied", w2)
	}
	if after := run(t, f.bay, "git", "status", "--porcelain"); after != before {
		t.Errorf("status changed:\nbefore %q\nafter  %q", before, after)
	}
	if after := objects(t, f.dock); after != objectsBefore {
		t.Errorf("the repository's object store changed:\nbefore %s\nafter  %s", objectsBefore, after)
	}
	if stash := run(t, f.bay, "git", "stash", "list"); stash != "" {
		t.Errorf("stash list = %q, want empty", stash)
	}

	var idx Index
	if err := json.Unmarshal([]byte(read(t, filepath.Join(dataDir, WorkDir, IndexFile))), &idx); err != nil {
		t.Fatal(err)
	}
	if len(idx.Docks) != 1 || idx.Docks[0].Origin != f.url {
		t.Errorf("docks = %+v, want app from %s", idx.Docks, f.url)
	}
	if idx.Home != f.root {
		t.Errorf("home = %q, want %q", idx.Home, f.root)
	}
}

func TestStageGivesTheSameSnapshotForAnUnchangedCheckout(t *testing.T) {
	f := newFixture(t)
	src := Source{Manifest: f.manifest(), DataDir: filepath.Join(f.root, "data"), Home: f.root}
	first, err := Stage(context.Background(), src)
	if err != nil {
		t.Fatal(err)
	}
	second, err := Stage(context.Background(), src)
	if err != nil {
		t.Fatal(err)
	}
	if first.Work[0].Snapshot != second.Work[0].Snapshot {
		t.Errorf("snapshots differ: %s and %s", first.Work[0].Snapshot, second.Work[0].Snapshot)
	}
}

func TestRestoreWorkMakesTheCheckoutAgain(t *testing.T) {
	f := newFixture(t)
	dataDir := filepath.Join(f.root, "data")
	if _, err := Stage(context.Background(), Source{Manifest: f.manifest(), DataDir: dataDir, Home: f.root}); err != nil {
		t.Fatal(err)
	}
	var idx Index
	if err := json.Unmarshal([]byte(read(t, filepath.Join(dataDir, WorkDir, IndexFile))), &idx); err != nil {
		t.Fatal(err)
	}

	// The machine is lost: only origin and the copy remain.
	if err := os.RemoveAll(filepath.Join(f.root, "projects")); err != nil {
		t.Fatal(err)
	}

	var res RestoreResult
	RestoreWork(context.Background(), idx, filepath.Join(dataDir, WorkDir), nil, &res)
	if len(res.Warnings) > 0 {
		t.Fatalf("warnings: %v", res.Warnings)
	}
	if len(res.Cloned) != 1 || len(res.Restored) != 2 || res.Failed != 0 {
		t.Fatalf("cloned %v, restored %+v, failed %d", res.Cloned, res.Restored, res.Failed)
	}
	if msg := run(t, f.bay2, "git", "log", "-1", "--format=%s"); msg != "pushed, then deleted" {
		t.Errorf("b2's HEAD = %q, want the commit of the deleted branch", msg)
	}
	if got := read(t, filepath.Join(f.bay, "a.txt")); got != "three\n" {
		t.Errorf("a.txt = %q, want the changed file", got)
	}
	if got := read(t, filepath.Join(f.bay, "new.txt")); got != "new\n" {
		t.Errorf("new.txt = %q, want the new file", got)
	}
	if _, err := os.Stat(filepath.Join(f.bay, "ignored")); err == nil {
		t.Error("an ignored file was restored")
	}
	if branch := run(t, f.bay, "git", "branch", "--show-current"); branch != "feature" {
		t.Errorf("branch = %q, want feature", branch)
	}
	if msg := run(t, f.bay, "git", "log", "-1", "--format=%s"); msg != "unpushed" {
		t.Errorf("HEAD = %q, want the unpushed commit", msg)
	}
	if status := run(t, f.bay, "git", "status", "--porcelain"); status != "M a.txt\n?? new.txt" {
		t.Errorf("status = %q, want a.txt changed and new.txt new", status)
	}
}

func TestRestoreWorkLeavesAPresentCheckout(t *testing.T) {
	f := newFixture(t)
	dataDir := filepath.Join(f.root, "data")
	if _, err := Stage(context.Background(), Source{Manifest: f.manifest(), DataDir: dataDir, Home: f.root}); err != nil {
		t.Fatal(err)
	}
	var idx Index
	if err := json.Unmarshal([]byte(read(t, filepath.Join(dataDir, WorkDir, IndexFile))), &idx); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(f.bay, "a.txt"), "later\n")

	var res RestoreResult
	RestoreWork(context.Background(), idx, filepath.Join(dataDir, WorkDir), nil, &res)
	if len(res.Present) != 2 || len(res.Restored) != 0 {
		t.Fatalf("present %+v, restored %+v", res.Present, res.Restored)
	}
	if got := read(t, filepath.Join(f.bay, "a.txt")); got != "later\n" {
		t.Errorf("a.txt = %q, want it left as it is", got)
	}
}

func TestRunAndRestoreWithRestic(t *testing.T) {
	if _, err := exec.LookPath("restic"); err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal("restic is not installed; CI installs it so that this test runs")
		}
		t.Skip("restic is not installed")
	}
	f := newFixture(t)
	ctx := context.Background()
	dataDir := filepath.Join(f.root, "data")
	configDir := filepath.Join(f.root, "config")
	docketDir := filepath.Join(f.root, "docket")
	write(t, filepath.Join(configDir, "config.toml"), "default_agent = \"claude\"\n")
	write(t, filepath.Join(dataDir, "manifest.json"), "{}\n")
	write(t, filepath.Join(dataDir, "logs", "x.log"), "log\n")
	write(t, filepath.Join(docketDir, "items", "x", "record.md"), "# x\n")
	write(t, filepath.Join(docketDir, ".lock"), "")
	conversation := filepath.Join(f.root, ".claude", "projects", transcript.ClaudeDir(f.bay), "c.jsonl")
	write(t, conversation, "{}\n")
	unreadable := filepath.Join(f.root, ".claude", "projects", transcript.ClaudeDir(f.bay), "unreadable.jsonl")
	write(t, unreadable, "{}\n")
	unreadableState := filepath.Join(docketDir, "items", "x", "unreadable")
	write(t, unreadableState, "x\n")
	for _, p := range []string{unreadable, unreadableState} {
		if err := os.Chmod(p, 0); err != nil {
			t.Fatal(err)
		}
	}

	r := Restic{
		Program:         "restic",
		Repository:      filepath.Join(f.root, "repo"),
		PasswordCommand: "echo test-password",
		Env:             map[string]string{"RESTIC_CACHE_DIR": filepath.Join(f.root, "cache")},
	}
	if err := r.Init(ctx); err != nil {
		t.Fatal(err)
	}
	src := Source{Manifest: f.manifest(), ManifestFile: filepath.Join(dataDir, "manifest.json"), ConfigDir: configDir, DataDir: dataDir, DocketDir: docketDir, Home: f.root}
	res, err := Run(ctx, r, src)
	if err != nil {
		t.Fatal(err)
	}
	if res.Snapshot == "" {
		t.Fatal("no snapshot")
	}
	// The two unreadable files are left out, and the copy is made.
	if len(res.Warnings) != 2 || !strings.Contains(strings.Join(res.Warnings, "\n"), "unreadable.jsonl") || !strings.Contains(strings.Join(res.Warnings, "\n"), unreadableState) {
		t.Fatalf("warnings = %v, want one for each unreadable file", res.Warnings)
	}
	if _, err := os.Stat(filepath.Join(dataDir, WorkDir)); err == nil {
		t.Error("the copy's files were left in the data folder")
	}
	// A second copy reads the first as its parent.
	if _, err := Run(ctx, r, src); err != nil {
		t.Fatal(err)
	}
	if err := r.Forget(ctx); err != nil {
		t.Fatal(err)
	}

	for _, p := range []string{filepath.Join(f.root, "projects"), dataDir, configDir, docketDir, filepath.Join(f.root, ".claude")} {
		if err := os.RemoveAll(p); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := Restore(ctx, r, RestoreTarget{DataDir: dataDir, Home: "/elsewhere"}); err == nil {
		t.Fatal("restored where the home folder differs")
	}
	cloned := false
	out, err := Restore(ctx, r, RestoreTarget{DataDir: dataDir, Home: f.root, Clone: func(ctx context.Context, origin, path string) error {
		cloned = true
		unlock, err := flockWait(filepath.Join(docketDir, ".lock"), 0)
		if err != nil {
			t.Error("docket's lock is still held while checkouts are made")
		} else {
			unlock()
		}
		return gitClone(ctx, origin, path)
	}})
	if !cloned {
		t.Error("no checkout was cloned")
	}
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Warnings) > 0 || len(out.Restored) != 2 || out.Failed != 0 {
		t.Fatalf("restored %+v, failed %d, warnings %v", out.Restored, out.Failed, out.Warnings)
	}
	for path, want := range map[string]string{
		filepath.Join(configDir, "config.toml"):             "default_agent = \"claude\"\n",
		filepath.Join(docketDir, "items", "x", "record.md"): "# x\n",
		conversation:                    "{}\n",
		filepath.Join(f.bay, "a.txt"):   "three\n",
		filepath.Join(f.bay, "new.txt"): "new\n",
	} {
		if got := read(t, path); got != want {
			t.Errorf("%s = %q, want %q", path, got, want)
		}
	}
	if _, err := os.Stat(filepath.Join(dataDir, "logs")); err == nil {
		t.Error("logs were copied")
	}
	if _, err := os.Stat(filepath.Join(dataDir, RestoreDir)); err == nil {
		t.Error("the restore's staging folder was left")
	}

	// A file changed here after the copy was made is not written over.
	record := filepath.Join(docketDir, "items", "x", "record.md")
	write(t, record, "# newer\n")
	future := time.Now().Add(time.Minute)
	if err := os.Chtimes(record, future, future); err != nil {
		t.Fatal(err)
	}
	var newer *ErrNewer
	if _, err := Restore(ctx, r, RestoreTarget{DataDir: dataDir, Home: f.root}); !errors.As(err, &newer) || len(newer.Files) != 1 || newer.Files[0] != record {
		t.Fatalf("restore over a newer file: %v, want it refused naming %s", err, record)
	}
	if got := read(t, record); got != "# newer\n" {
		t.Errorf("%s = %q, want it left as it is", record, got)
	}
	if _, err := Restore(ctx, r, RestoreTarget{DataDir: dataDir, Home: f.root, Force: true}); err != nil {
		t.Fatal(err)
	}
	if got := read(t, record); got != "# x\n" {
		t.Errorf("%s = %q after a forced restore, want the copy's", record, got)
	}

	// A restore that fails after it set the record aside says where the
	// record is. A folder that cannot be written cannot be moved.
	recordDir := filepath.Join(dataDir, manifest.RecordDir)
	write(t, filepath.Join(recordDir, manifest.SchemaFile), "{}\n")
	write(t, filepath.Join(recordDir, "docks", "labs", "dock.json"), "{}\n")
	if err := os.Chmod(filepath.Join(recordDir, "docks"), 0o555); err != nil {
		t.Fatal(err)
	}
	_, err = Restore(ctx, r, RestoreTarget{DataDir: dataDir, Home: f.root, Force: true})
	failedAside, _ := filepath.Glob(recordDir + ".before-restore-*")
	if err == nil || len(failedAside) != 1 || !strings.Contains(err.Error(), failedAside[0]) {
		t.Errorf("a restore that failed: %v, want an error naming %v", err, failedAside)
	}
	if err := os.Chmod(filepath.Join(recordDir, "docks"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, p := range append(failedAside, recordDir) {
		if err := os.RemoveAll(p); err != nil {
			t.Fatal(err)
		}
	}

	// A copy made before the record moved puts back manifest.json, and the
	// record folder made since is set aside.
	write(t, filepath.Join(dataDir, manifest.RecordDir, manifest.SchemaFile), "{}\n")
	write(t, filepath.Join(dataDir, "manifest.json"), "notice\n")
	out, err = Restore(ctx, r, RestoreTarget{DataDir: dataDir, Home: f.root, Force: true})
	if err != nil {
		t.Fatal(err)
	}
	if manifest.HasRecord(filepath.Join(dataDir, "manifest.json")) {
		t.Error("the record made after the copy is still in place")
	}
	if got := read(t, filepath.Join(dataDir, "manifest.json")); got != "{}\n" {
		t.Errorf("manifest.json = %q, want the copy's", got)
	}
	if aside, _ := filepath.Glob(filepath.Join(dataDir, manifest.RecordDir+".before-restore-*")); len(aside) != 1 || !strings.Contains(strings.Join(out.Warnings, "\n"), aside[0]) {
		t.Errorf("the record set aside: %v; warnings %v", aside, out.Warnings)
	}
	if entries, _ := os.ReadDir(filepath.Join(dataDir, manifest.RecordDir)); len(entries) > 1 || (len(entries) == 1 && entries[0].Name() != manifest.RecordLocksDir) {
		t.Errorf("the record folder after the restore holds %v, want only its locks", entries)
	}

	// A file changed after the state was copied, and before restic began,
	// is newer than what the copy holds.
	afterStage = func() { write(t, record, "# changed in the window\n") }
	_, err = Run(ctx, r, src)
	afterStage = nil
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Restore(ctx, r, RestoreTarget{DataDir: dataDir, Home: f.root}); !errors.As(err, &newer) || len(newer.Files) != 1 || newer.Files[0] != record {
		t.Fatalf("restore over a file changed while the copy was made: %v, want it refused naming %s", err, record)
	}

	// No copy is made while a restore runs, and no restore runs while a
	// copy is made.
	unlock, err := lock(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	_, err = Restore(ctx, r, RestoreTarget{DataDir: dataDir, Home: f.root, Force: true})
	unlock()
	if !errors.Is(err, ErrBusy) {
		t.Fatalf("restore while a copy is made: %v, want ErrBusy", err)
	}
}

func TestMoveTreeRefusesAFileWhereAFolderIs(t *testing.T) {
	root := t.TempDir()
	src, dst := filepath.Join(root, "src"), filepath.Join(root, "dst")
	write(t, filepath.Join(src, "x"), "file\n")
	write(t, filepath.Join(dst, "x", "keep"), "kept\n")
	if err := moveTree(src, dst); err == nil {
		t.Fatal("moveTree put a file where a folder is")
	}
	if got := read(t, filepath.Join(dst, "x", "keep")); got != "kept\n" {
		t.Errorf("the folder's file = %q, want it kept", got)
	}
}
