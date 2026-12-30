package headless

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A pane and a round are given a conversation under one lock, so that the
// checks of one are not made while the other begins.
func TestOpenAndContinueHoldOneLock(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	if err := os.WriteFile(filepath.Join(dir, "codex"), []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	s := NewStore(filepath.Join(dir, "data", "manifest.json"))
	folder := t.TempDir()
	key, err := folderKey(folder)
	if err != nil {
		t.Fatal(err)
	}
	save := func(r Record) {
		t.Helper()
		number, at, err := s.allocate()
		if err != nil {
			t.Fatal(err)
		}
		r.Number, r.Program, r.Role, r.Dock, r.BayID = number, "codex", Review, "labs", "b1"
		r.Folder, r.Worktree, r.ConversationID, r.Created = key, folder, "conv", time.Now()
		if err := writeReviewRecord(filepath.Join(at, "record.json"), &r); err != nil {
			t.Fatal(err)
		}
	}
	save(Record{State: Done})
	held := func() bool {
		locks, err := filepath.Glob(filepath.Join(s.root, "conversations", "*.lock"))
		if err != nil || len(locks) != 1 {
			t.Fatalf("locks %v, %v", locks, err)
		}
		lock, err := openLock(locks[0], os.O_RDWR, syscall.LOCK_EX, 0)
		if err == nil {
			lock.Close()
		}
		return errors.Is(err, syscall.EWOULDBLOCK)
	}
	others := func() bool {
		names, err := s.lockNames()
		if err != nil {
			return false
		}
		names.Close()
		other, err := s.lockConversation("another")
		if err != nil {
			return false
		}
		other.Close()
		return os.Remove(other.Name()) == nil
	}

	called := false
	if err := s.Open("r1", "b1", folder, func(r Record) error {
		called = r.Number == 1 && held() && others()
		return nil
	}); err != nil || !called {
		t.Fatalf("Open: %v, called under only its own lock: %v", err, called)
	}
	if held() {
		t.Error("the lock is held after Open")
	}

	next, err := s.Continuation("r1", Record{Dock: "labs", BayID: "b1", Worktree: folder})
	if err != nil {
		t.Fatal(err)
	}
	refusal, underLock := errors.New("open in a pane"), false
	if _, err := s.Start(next, []byte("go on"), "/nonexistent", func() error {
		underLock = held()
		return refusal
	}); !errors.Is(err, refusal) || !underLock {
		t.Errorf("Start: %v, checked under the lock: %v", err, underLock)
	}

	if err := s.Open("r1", "b2", t.TempDir(), nil); err == nil || !strings.Contains(err.Error(), "which is closed") {
		t.Errorf("Open for another bay: %v", err)
	}
}
