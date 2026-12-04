package headless

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func testCopyLimit(t *testing.T) *copyLimit {
	t.Helper()
	dir := t.TempDir()
	limit, err := newCopyLimit(dir, dir)
	if err != nil {
		t.Fatal(err)
	}
	return limit
}

func TestCopyLimitRefusesSparseAndLargeFiles(t *testing.T) {
	dir := t.TempDir()
	for _, size := range []int64{sparseMinBlocks, 64 << 20} {
		sparse := filepath.Join(dir, "sparse")
		file, err := os.Create(sparse)
		if err != nil {
			t.Fatal(err)
		}
		if err := file.Truncate(size); err != nil {
			t.Fatal(err)
		}
		file.Close()
		if _, err := testCopyLimit(t).open(sparse, snapshotMax); err == nil || !strings.Contains(err.Error(), "on disk") {
			t.Fatalf("sparse file of %d bytes: err = %v", size, err)
		}
	}

	small := filepath.Join(dir, "small")
	if err := os.WriteFile(small, []byte("0123456789"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := testCopyLimit(t).open(small, 5); err == nil || !strings.Contains(err.Error(), "more than bay copies") {
		t.Fatalf("file over the limit: err = %v", err)
	}
	limit := testCopyLimit(t)
	limit.left = 4
	if err := limit.copy(small, filepath.Join(dir, "copy")); err == nil {
		t.Fatal("copy over the total succeeded")
	}
	if err := syscall.Mkfifo(filepath.Join(dir, "fifo"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := testCopyLimit(t).read(filepath.Join(dir, "fifo")); err == nil {
		t.Fatal("read a pipe")
	}
}

func TestCopyLimitFollowsTheRepositorysSize(t *testing.T) {
	objects := t.TempDir()
	if limit := testCopyLimit(t); limit.left > snapshotMin {
		t.Fatalf("limit for an empty repository = %d, want at most %d", limit.left, snapshotMin)
	}
	file, err := os.Create(filepath.Join(objects, "pack"))
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Truncate(100 << 20); err != nil {
		t.Fatal(err)
	}
	file.Close()
	limit, err := newCopyLimit(t.TempDir(), objects)
	if err != nil {
		t.Fatal(err)
	}
	if limit.left > 200<<20 || limit.left <= snapshotMin {
		t.Fatalf("limit for 100 MiB of objects = %d", limit.left)
	}
}

func TestTidySnapshotsRestoresAnEarlierSnapshot(t *testing.T) {
	round := t.TempDir()
	r := Record{Implementation: &Implementation{Clone: filepath.Join(round, "clone")}}
	for _, name := range []string{"snapshot.git.old", "snapshot-123.git"} {
		if err := os.Mkdir(filepath.Join(round, name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if got := r.snapshotPath(); got != r.SnapshotDir()+".old" {
		t.Fatalf("snapshot path = %s", got)
	}
	if err := r.tidySnapshots(); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(round)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "snapshot.git" {
		t.Fatalf("round folder holds %v", entries)
	}
}

func TestTidySnapshotsReadsTheRoundsFolderLiterally(t *testing.T) {
	root := t.TempDir()
	victim := filepath.Join(root, "a1", "reviews", "r1", "snapshot-victim.git")
	if err := os.MkdirAll(victim, 0o700); err != nil {
		t.Fatal(err)
	}
	round := filepath.Join(root, "a[1]", "reviews", "r1")
	if err := os.MkdirAll(filepath.Join(round, "snapshot-own.git"), 0o700); err != nil {
		t.Fatal(err)
	}
	r := Record{Implementation: &Implementation{Clone: filepath.Join(round, "clone")}}
	if err := r.tidySnapshots(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(victim); err != nil {
		t.Fatalf("another folder's snapshot was removed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(round, "snapshot-own.git")); !os.IsNotExist(err) {
		t.Fatalf("the round's own leftover snapshot stayed: %v", err)
	}
}
