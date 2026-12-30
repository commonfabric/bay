package tmux

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestAQuestionThatHangsIsAnError(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "tmux"), []byte("#!/bin/sh\nsleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	defer func(d time.Duration) { timeout = d }(timeout)
	timeout = 100 * time.Millisecond
	r := NewReal()
	start := time.Now()
	if _, err := r.ListAllPanes(); err == nil {
		t.Error("ListAllPanes")
	}
	if _, err := r.HasSession("x"); err == nil {
		t.Error("HasSession: a hang reads as absent")
	}
	if _, err := r.WindowExists("@1"); err == nil {
		t.Error("WindowExists: a hang reads as absent")
	}
	if err := r.NewSession("x"); err == nil {
		t.Error("NewSession")
	}
	if err := r.SetSessionOption("x", "@o", "1"); err == nil {
		t.Error("SetSessionOption")
	}
	if err := r.RenameWindow("@1", "y"); err == nil {
		t.Error("RenameWindow")
	}
	if time.Since(start) > 15*time.Second {
		t.Error("not bounded")
	}
}
