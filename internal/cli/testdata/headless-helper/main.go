// The headless CLI tests build this helper without the race detector.
package main

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func main() {
	dir := os.Getenv("BAY_HEADLESS_TEST_DIR")
	var err error
	switch filepath.Base(os.Args[0]) {
	case "git":
		args := os.Args[1:]
		if len(args) >= 5 && slices.Equal(args[2:4], []string{"worktree", "remove"}) {
			err = fixtureWrite(dir, "git-path", args[4])
			if err == nil {
				err = fixtureWrite(dir, "git-removing", strconv.Itoa(os.Getpid()))
			}
			if err == nil {
				err = fixtureWait(dir, "release-git")
			}
		} else {
			os.Exit(1)
		}
	case "codex":
		err = fixtureCodex(dir, os.Args[1:])
	case "load-gate":
		err = fixtureGate(dir, os.Args[1:])
	default:
		switch os.Args[1] {
		case "child":
			err = fixtureChild(dir)
		case "wait":
			err = fixtureWait(dir, os.Args[2])
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func fixtureWrite(dir, name, value string) error {
	file, err := os.CreateTemp(dir, ".fixture-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, writeErr := io.WriteString(file, value)
	if err := file.Close(); err != nil {
		return err
	}
	if writeErr != nil {
		return writeErr
	}
	return os.Rename(file.Name(), filepath.Join(dir, name))
}

func fixtureWait(dir, file string) error {
	deadline := time.Now().Add(45 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(dir); os.IsNotExist(err) {
			return err
		}
		if _, err := os.Stat(filepath.Join(dir, file)); err == nil {
			return nil
		}
		time.Sleep(15 * time.Millisecond)
	}
	return fmt.Errorf("timed out waiting for %s", file)
}

func fixtureCodex(dir string, args []string) error {
	implement := os.Getenv("BAY_TEST_EXPECT_IMPLEMENT") == "1"
	sandbox := "read-only"
	if implement {
		sandbox = "workspace-write"
	}
	want := []string{"exec", "--json", "--skip-git-repo-check", "-s", sandbox, "-C"}
	if len(args) < 12 || !slices.Equal(args[:len(want)], want) ||
		!slices.Equal(args[7:9], []string{"-c", "approval_policy=never"}) {
		return fmt.Errorf("unexpected Codex args %q", args)
	}
	resultFlag := 9
	if implement {
		const key = "sandbox_workspace_write.writable_roots="
		roots, ok := strings.CutPrefix(args[10], key)
		if len(args) < 14 || args[9] != "-c" || !ok {
			return fmt.Errorf("unexpected writable roots args %q", args)
		}
		if err := fixtureWrite(dir, "writable-roots", roots); err != nil {
			return err
		}
		resultFlag += 2
	}
	if args[resultFlag] != "-o" {
		return fmt.Errorf("unexpected result flag in %q", args)
	}
	result := args[resultFlag+1]
	worktree, err := os.Stat(args[6])
	if err != nil {
		return err
	}
	cwd, err := os.Stat(".")
	if err != nil || !os.SameFile(worktree, cwd) {
		return fmt.Errorf("Codex started outside its worktree %q", args[6])
	}
	brief, err := os.ReadFile(filepath.Join(dir, "brief"))
	if err != nil {
		return err
	}
	suffix := []string{"-"}
	mode := os.Getenv("BAY_HEADLESS_TEST_MODE")
	if mode == "done" || mode == "commit" && implement {
		suffix = append([]string{"-m", "model-test"}, suffix...)
	}
	if !slices.Equal(args[resultFlag+2:], suffix) {
		return fmt.Errorf("unexpected model or prompt %q", args[resultFlag+2:])
	}
	for _, key := range []string{"TMUX", "TMUX_PANE"} {
		if _, ok := os.LookupEnv(key); ok {
			return fmt.Errorf("%s was inherited", key)
		}
	}
	if input, err := io.ReadAll(os.Stdin); err != nil || !slices.Equal(input, brief) {
		return fmt.Errorf("stdin did not match the brief (%d bytes, want %d): %v", len(input), len(brief), err)
	}

	intr := make(chan os.Signal, 1)
	if mode == "stop" || mode == "ignore" {
		signal.Notify(intr, syscall.SIGINT)
		defer signal.Stop(intr)
	}
	fmt.Println(`{"type":"thread.started","thread_id":"review-thread"}`)
	fmt.Fprint(os.Stderr, "codex stderr\n")
	switch mode {
	case "empty":
		return os.WriteFile(result, nil, 0o600)
	case "missing":
		return nil
	case "failed":
		if err := os.WriteFile(result, []byte("partial result\n"), 0o600); err != nil {
			return err
		}
		return fmt.Errorf("fake Codex failed")
	case "stop", "ignore":
		if mode == "stop" {
			child := exec.Command(os.Getenv("BAY_HEADLESS_TEST_HELPER"), "child")
			if err := child.Start(); err != nil {
				return err
			}
		}
		select {
		case <-intr:
			if err := fixtureWrite(dir, "interrupted", "codex"); err != nil {
				return err
			}
			if mode == "ignore" {
				return fixtureWait(dir, "cleanup")
			}
			return nil
		case <-time.After(45 * time.Second):
			return fmt.Errorf("codex did not get SIGINT")
		}
	}
	if err := fixtureWait(dir, "release"); err != nil {
		return err
	}
	if implement && mode == "commit" {
		if err := os.WriteFile("implemented.txt", []byte("implemented\n"), 0o600); err != nil {
			return err
		}
		for _, args := range [][]string{{"add", "implemented.txt"}, {"-c", "core.hooksPath=/dev/null", "commit", "-m", "implement the brief"}} {
			if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
				return fmt.Errorf("git %q: %w\n%s", args, err, out)
			}
		}
	}
	fmt.Println(`{"type":"turn.completed"}`)
	resultText := "review result\n"
	if mode == "no-newline" {
		resultText = "review result"
	}
	return os.WriteFile(result, []byte(resultText), 0o600)
}

func fixtureChild(dir string) error {
	if err := fixtureWrite(dir, "child-started", ""); err != nil {
		return err
	}
	if err := fixtureWait(dir, "release-child"); err != nil {
		return err
	}
	return fixtureWrite(dir, "child-ended", "")
}

func fixtureGate(dir string, args []string) error {
	if !slices.Equal(args, []string{"--check", "--label", "labs/b1001: r1"}) {
		return fmt.Errorf("unexpected load-gate args %q", args)
	}
	if _, err := os.Stat(filepath.Join(dir, "admit")); err == nil {
		return fixtureWrite(dir, "admitted", "")
	}
	if os.Getenv("BAY_HEADLESS_TEST_MODE") == "gate-error" {
		return fmt.Errorf("fake gate failed")
	}
	if err := fixtureWrite(dir, "at-gate", "waiting"); err != nil {
		return err
	}
	os.Exit(75)
	return nil
}
