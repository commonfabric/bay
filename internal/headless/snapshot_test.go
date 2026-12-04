package headless

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestCopyLimitRefusesSparseAndLargeFiles(t *testing.T) {
	dir := t.TempDir()
	sparse := filepath.Join(dir, "sparse")
	file, err := os.Create(sparse)
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Truncate(64 << 20); err != nil {
		t.Fatal(err)
	}
	file.Close()
	if _, err := newCopyLimit().open(sparse, snapshotBytes); err == nil || !strings.Contains(err.Error(), "on disk") {
		t.Fatalf("sparse file: err = %v", err)
	}

	small := filepath.Join(dir, "small")
	if err := os.WriteFile(small, []byte("0123456789"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := newCopyLimit().open(small, 5); err == nil || !strings.Contains(err.Error(), "more than bay copies") {
		t.Fatalf("file over the limit: err = %v", err)
	}
	limit := newCopyLimit()
	limit.left = 4
	if err := limit.copy(small, filepath.Join(dir, "copy")); err == nil {
		t.Fatal("copy over the total succeeded")
	}
	if err := syscall.Mkfifo(filepath.Join(dir, "fifo"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := newCopyLimit().read(filepath.Join(dir, "fifo")); err == nil {
		t.Fatal("read a pipe")
	}
}
