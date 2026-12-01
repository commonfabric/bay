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

	"golang.org/x/sys/unix"
)

func main() {
	dir := os.Getenv("BAY_HEADLESS_TEST_DIR")
	var err error
	switch filepath.Base(os.Args[0]) {
	case "ps":
		err = fixturePS(dir, os.Args[1:])
	case "git":
		args := os.Args[1:]
		if len(args) >= 4 && slices.Equal(args[2:4], []string{"worktree", "remove"}) {
			if err = fixtureWrite(dir, "git-removing", strconv.Itoa(os.Getpid())); err == nil {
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
		case "register":
			var pid, ppid int
			pid, _ = strconv.Atoi(os.Args[2])
			ppid, _ = strconv.Atoi(os.Args[3])
			err = fixtureProcess(dir, "runner", pid, ppid)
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

func fixtureProcess(dir, name string, pid, ppid int) error {
	path := fmt.Sprintf("process-%d", pid)
	pgid, err := unix.Getpgid(pid)
	if err != nil {
		return err
	}
	start := time.Now().UTC().Format("Mon Jan 2 15:04:05 2006")
	if old, err := os.ReadFile(filepath.Join(dir, path)); err == nil {
		fields := strings.Fields(string(old))
		start = strings.Join(fields[4:9], " ")
	}
	row := fmt.Sprintf("%d %d %d S %s %s\n", pid, ppid, pgid, start, name)
	return fixtureWrite(dir, path, row)
}

func fixturePS(dir string, args []string) error {
	parent := os.Getppid()
	if !slices.Equal(args, []string{"-A", "-o", "pid=,ppid=,pgid=,stat=,lstart=,comm="}) {
		return fmt.Errorf("unexpected ps args %q", args)
	}
	if _, err := os.Stat(filepath.Join(dir, "hold-starter-ps")); err == nil {
		if err := fixtureWrite(dir, "starter-ps", ""); err != nil {
			return err
		}
		if err := fixtureWait(dir, "release-ps"); err != nil {
			return err
		}
	}
	var listing strings.Builder
	fmt.Fprintln(&listing, "1 0 1 S Fri Jan 2 00:00:00 2026 init")
	if os.Getenv("BAY_TEST_FAKE_CLOSE") == "1" {
		fmt.Fprintf(&listing, "%d 1 %d S Fri Jan 2 00:00:00 2026 closer\n", parent, parent)
	}
	paths, err := filepath.Glob(filepath.Join(dir, "process-*"))
	if err != nil {
		return err
	}
	for _, path := range paths {
		pid, err := strconv.Atoi(strings.TrimPrefix(filepath.Base(path), "process-"))
		if err == nil {
			row, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if syscall.Kill(pid, 0) == nil || (os.Getenv("BAY_HEADLESS_TEST_MODE") == "stubborn" && strings.HasSuffix(string(row), " codex\n")) {
				listing.Write(row)
			}
		}
	}
	if err := fixtureWrite(dir, fmt.Sprintf("ps-%d-%d", parent, os.Getpid()), ""); err != nil {
		return err
	}
	_, err = io.WriteString(os.Stdout, listing.String())
	return err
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
	path, _ := filepath.EvalSymlinks(filepath.Join(dir, "worktree"))
	want := []string{"exec", "--json", "-s", "read-only", "-C", path, "-c", "approval_policy=never", "-o"}
	if len(args) < len(want)+1 || !slices.Equal(args[:len(want)], want) {
		return fmt.Errorf("unexpected Codex args %q", args)
	}
	suffix := []string{"-"}
	if os.Getenv("BAY_HEADLESS_TEST_MODE") == "done" {
		suffix = append([]string{"--model", "model-test"}, suffix...)
	}
	if !slices.Equal(args[len(want)+1:], suffix) {
		return fmt.Errorf("unexpected model or prompt %q", args[len(want)+1:])
	}
	for _, key := range []string{"TMUX", "TMUX_PANE"} {
		if _, ok := os.LookupEnv(key); ok {
			return fmt.Errorf("%s was inherited", key)
		}
	}
	brief, err := io.ReadAll(os.Stdin)
	if err != nil {
		return err
	}
	expected, err := os.ReadFile(filepath.Join(dir, "brief"))
	if err != nil || string(brief) != string(expected) {
		return fmt.Errorf("stdin did not contain the review brief")
	}
	if err := fixtureProcess(dir, "codex", os.Getpid(), os.Getppid()); err != nil {
		return err
	}
	fmt.Println(`{"type":"thread.started","thread_id":"review-thread"}`)
	fmt.Fprint(os.Stderr, "codex stderr\n")
	result := args[len(want)]
	switch os.Getenv("BAY_HEADLESS_TEST_MODE") {
	case "empty":
		return os.WriteFile(result, nil, 0o600)
	case "failed":
		if err := os.WriteFile(result, []byte("partial result\n"), 0o600); err != nil {
			return err
		}
		return fmt.Errorf("fake Codex failed")
	case "linger":
		child := exec.Command(os.Getenv("BAY_HEADLESS_TEST_HELPER"), "child")
		child.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		if err := child.Start(); err != nil {
			return err
		}
	case "child", "ignore", "stubborn":
		intr := make(chan os.Signal, 1)
		signal.Notify(intr, syscall.SIGINT)
		defer signal.Stop(intr)
		if os.Getenv("BAY_HEADLESS_TEST_MODE") == "child" {
			if err := fixtureWait(dir, "spawn-child"); err != nil {
				return err
			}
		}
		child := exec.Command(os.Getenv("BAY_HEADLESS_TEST_HELPER"), "child")
		child.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		if err := child.Start(); err != nil {
			return err
		}
		select {
		case <-intr:
			if err := fixtureWrite(dir, "interrupted", "codex"); err != nil {
				return err
			}
			if os.Getenv("BAY_HEADLESS_TEST_MODE") == "ignore" {
				return fixtureWait(dir, "cleanup")
			}
			return nil
		case <-time.After(30 * time.Second):
			return fmt.Errorf("codex did not get SIGINT")
		}
	}
	if err := fixtureWait(dir, "release"); err != nil {
		return err
	}
	fmt.Println(`{"type":"turn.completed"}`)
	text := "review result\n"
	if os.Getenv("BAY_HEADLESS_TEST_MODE") == "no-newline" {
		text = "review result"
	}
	return os.WriteFile(result, []byte(text), 0o600)
}

func fixtureChild(dir string) error {
	signal.Ignore(syscall.SIGHUP, syscall.SIGINT)
	if err := fixtureProcess(dir, "child", os.Getpid(), os.Getppid()); err != nil {
		return err
	}
	pgid, err := unix.Getpgid(0)
	if err != nil {
		return err
	}
	if err := fixtureWrite(dir, "child", fmt.Sprintf("%d %d", os.Getpid(), pgid)); err != nil {
		return err
	}
	return fixtureWait(dir, "cleanup")
}

func fixtureGate(dir string, args []string) error {
	if len(args) < 4 || !slices.Equal(args[:3], []string{"--label", "b1001: review", "--"}) {
		return fmt.Errorf("unexpected load-gate args %q", args)
	}
	intr := make(chan os.Signal, 1)
	signal.Notify(intr, syscall.SIGINT)
	defer signal.Stop(intr)
	if err := fixtureProcess(dir, "gate", os.Getpid(), os.Getppid()); err != nil {
		return err
	}
	if err := fixtureWrite(dir, "at-gate", "waiting"); err != nil {
		return err
	}
	ticker := time.NewTicker(15 * time.Millisecond)
	defer ticker.Stop()
	timeout := time.After(30 * time.Second)
	for {
		select {
		case <-intr:
			return fixtureWrite(dir, "interrupted", "gate")
		case <-timeout:
			return fmt.Errorf("gate was never released")
		case <-ticker.C:
			if _, err := os.Stat(filepath.Join(dir, "admit")); err == nil {
				return syscall.Exec(args[3], args[3:], os.Environ())
			}
		}
	}
}
