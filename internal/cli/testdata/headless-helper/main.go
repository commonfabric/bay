// The headless CLI tests build this helper without the race detector.
package main

import (
	"bytes"
	"context"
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

	baygit "github.com/commonfabric/bay/internal/git"
	"github.com/commonfabric/bay/internal/headless"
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
	case "claude":
		// A Claude round gets only listed variables. The fixture's
		// folder holds PATH's one folder.
		err = fixtureClaude(filepath.Dir(os.Getenv("PATH")), os.Args[1:])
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
	mode := os.Getenv("BAY_HEADLESS_TEST_MODE")
	implement := strings.HasPrefix(mode, "implement-")
	want := []string{"exec", "--json", "--skip-git-repo-check", "-s", "read-only", "-C"}
	if implement {
		want[4] = "workspace-write"
	}
	if len(args) < 12 || !slices.Equal(args[:len(want)], want) ||
		!slices.Equal(args[7:9], []string{"-c", "approval_policy=never"}) {
		return fmt.Errorf("unexpected Codex args %q", args)
	}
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
	if mode == "done" || mode == "implement-two" {
		suffix = append([]string{"-m", "model-test"}, suffix...)
	}
	resultIndex := 10
	if implement {
		tmp := filepath.Join(filepath.Dir(args[6]), "tmp")
		roots := "sandbox_workspace_write.writable_roots=[" + strconv.Quote(filepath.Join(args[6], ".git")) + ", " + strconv.Quote(tmp) + "]"
		want := []string{"-c", roots, "-c", "sandbox_workspace_write.network_access=false",
			"-c", "sandbox_workspace_write.exclude_tmpdir_env_var=true",
			"-c", "sandbox_workspace_write.exclude_slash_tmp=true", "-o"}
		if len(args) < 20 || !slices.Equal(args[9:18], want) {
			return fmt.Errorf("unexpected implement args %q", args)
		}
		if os.Getenv("TMPDIR") != tmp {
			return fmt.Errorf("implement TMPDIR = %q, want %q", os.Getenv("TMPDIR"), tmp)
		}
		if info, err := os.Stat(tmp); err != nil || !info.IsDir() {
			return fmt.Errorf("implement temporary folder missing: %v", err)
		}
		resultIndex = 18
	} else if args[9] != "-o" {
		return fmt.Errorf("unexpected review args %q", args)
	}
	resumed := false
	if at := slices.Index(args, "resume"); at > 0 {
		if args[at+1] != "review-thread" {
			return fmt.Errorf("resumed conversation %q", args[at+1])
		}
		resumed = true
		args = slices.Delete(slices.Clone(args), at, at+2)
	}
	if !slices.Equal(args[resultIndex+1:], suffix) {
		return fmt.Errorf("unexpected model or prompt %q", args)
	}
	for _, key := range []string{"TMUX", "TMUX_PANE", "ANTIGRAVITY_CONVERSATION_ID"} {
		if _, ok := os.LookupEnv(key); ok {
			return fmt.Errorf("%s was inherited", key)
		}
	}
	if want := os.Getenv("BAY_HEADLESS_TEST_CODEX_HOME"); want != "" && os.Getenv("CODEX_HOME") != want {
		return fmt.Errorf("CODEX_HOME = %q, want %q", os.Getenv("CODEX_HOME"), want)
	}
	input, err := io.ReadAll(os.Stdin)
	if resumed && implement {
		note, ok := bytes.CutSuffix(input, brief)
		if !ok || !bytes.Contains(note, []byte("Your working folder is now "+args[6]+",")) {
			return fmt.Errorf("a continued round was given %q", input)
		}
		input = brief
	}
	if err != nil || !slices.Equal(input, brief) {
		return fmt.Errorf("stdin did not match the brief (%d bytes, want %d): %v", len(input), len(brief), err)
	}
	if want := os.Getenv("BAY_HEADLESS_TEST_GIT_ENV"); want != "" && os.Getenv("GIT_DIR") != want {
		return fmt.Errorf("review did not inherit GIT_DIR")
	}
	if implement {
		if err := fixtureImplement(dir, mode, args[6]); err != nil {
			return err
		}
		defer appendGitLog(dir, "codex-ended")
	}

	intr := make(chan os.Signal, 1)
	if mode == "stop" || mode == "ignore" {
		signal.Notify(intr, syscall.SIGINT)
		defer signal.Stop(intr)
	}
	fmt.Println(`{"type":"thread.started","thread_id":"review-thread"}`)
	fmt.Fprint(os.Stderr, "codex stderr\n")
	result := args[resultIndex]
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
	// Codex counts the whole conversation, with the rounds before this one.
	usage := `{"input_tokens":1000,"cached_input_tokens":600,"output_tokens":50}`
	if resumed {
		usage = `{"input_tokens":2500,"cached_input_tokens":1800,"output_tokens":80}`
	}
	fmt.Println(`{"type":"turn.completed","usage":` + usage + `}`)
	resultText := "review result\n"
	if mode == "no-newline" {
		resultText = "review result"
	}
	return os.WriteFile(result, []byte(resultText), 0o600)
}

// appendGitLog marks a point in the log that the fixture's git wrapper
// writes, when the test uses one.
func appendGitLog(dir, line string) {
	file, err := os.OpenFile(filepath.Join(dir, "git.log"), os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		return
	}
	defer file.Close()
	fmt.Fprintln(file, line)
}

func fixtureClaude(dir string, args []string) error {
	want := []string{"-p", "--output-format", "stream-json", "--verbose", "--restricted", "--safe-mode",
		"--no-session-persistence",
		"--tools", "Read,Grep,Glob", "--permission-mode", "dontAsk",
		"--strict-mcp-config", "--mcp-config", `{"mcpServers":{}}`,
		"--settings", `{"disableAllHooks":true}`, "--disallowedTools", "mcp__*", "--model", "model-test"}
	if !slices.Equal(args, want) {
		return fmt.Errorf("unexpected Claude args %q", args)
	}
	for _, item := range os.Environ() {
		if name, _, _ := strings.Cut(item, "="); !headless.ClaudeEnvAllowed(name) {
			return fmt.Errorf("%s was inherited", name)
		}
	}
	if os.Getenv("CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC") != "1" {
		return fmt.Errorf("nonessential traffic was not turned off")
	}
	brief, err := os.ReadFile(filepath.Join(dir, "brief"))
	if err != nil {
		return err
	}
	if input, err := io.ReadAll(os.Stdin); err != nil || !slices.Equal(input, brief) {
		return fmt.Errorf("stdin did not match the brief: %v", err)
	}
	fmt.Println(`{"type":"system","subtype":"init","session_id":"claude-session","tools":["Glob","Grep","Read"]}`)
	if err := fixtureWait(dir, "release"); err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(dir, "claude-error")); err == nil {
		fmt.Println(`{"type":"result","subtype":"error_max_turns","is_error":true,"result":"partial claude result","session_id":"claude-session"}`)
		os.Exit(1)
	}
	fmt.Println(`{"type":"assistant","session_id":"claude-session"}`)
	fmt.Println(`{"type":"result","subtype":"success","is_error":false,"result":"claude result\n","session_id":"claude-session"}`)
	return nil
}

func fixtureImplement(dir, mode, clone string) error {
	for _, key := range []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR", "GIT_OBJECT_DIRECTORY"} {
		if _, ok := os.LookupEnv(key); ok {
			return fmt.Errorf("%s was inherited", key)
		}
	}
	git := func(args ...string) error {
		cmd := baygit.Command(context.Background(), append([]string{"-C", clone}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			return fmt.Errorf("git %v: %w\n%s", args, err, out)
		}
		return nil
	}
	switch mode {
	case "implement-two":
		if os.Getenv("GIT_CONFIG_GLOBAL") != os.DevNull {
			return fmt.Errorf("GIT_CONFIG_GLOBAL was lost")
		}
		for _, name := range []string{"first", "second"} {
			earlier, err := os.ReadFile(filepath.Join(clone, name))
			if err != nil && !os.IsNotExist(err) {
				return err
			}
			if err := os.WriteFile(filepath.Join(clone, name), append(earlier, name+"\n"...), 0o600); err != nil {
				return err
			}
			if err := git("add", name); err != nil {
				return err
			}
			if err := git("commit", "-m", name+" implementation commit"); err != nil {
				return err
			}
		}
	case "implement-dirty":
		if err := os.WriteFile(filepath.Join(clone, "leftover"), []byte("unfinished\n"), 0o600); err != nil {
			return err
		}
		return git("checkout", "--detach")
	case "implement-reset":
		return git("reset", "--hard", "HEAD^")
	case "implement-stray":
		// A commit made at a detached HEAD, which the round's branch does
		// not hold once HEAD is back on it.
		if err := git("checkout", "--quiet", "--detach"); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(clone, "stray"), []byte("stray\n"), 0o600); err != nil {
			return err
		}
		if err := git("add", "stray"); err != nil {
			return err
		}
		if err := git("commit", "-m", "stray commit"); err != nil {
			return err
		}
		return git("checkout", "--quiet", "-")
	case "implement-hostile":
		// A commit that records a submodule, then one that only refs
		// outside the round's branch hold, with no reflog.
		if err := os.WriteFile(filepath.Join(clone, "work"), []byte("work\n"), 0o600); err != nil {
			return err
		}
		if err := git("add", "work"); err != nil {
			return err
		}
		if err := git("update-index", "--add", "--cacheinfo", "160000,"+strings.Repeat("1", 40)+",sub"); err != nil {
			return err
		}
		if err := git("commit", "-m", "work with a submodule"); err != nil {
			return err
		}
		if err := git("commit", "--allow-empty", "-m", "hidden commit"); err != nil {
			return err
		}
		for _, ref := range []string{"refs/remotes/origin/wip", "refs/wip/x"} {
			if err := git("update-ref", ref, "HEAD"); err != nil {
				return err
			}
		}
		if err := git("reset", "--hard", "--quiet", "HEAD^"); err != nil {
			return err
		}
		if err := git("reflog", "expire", "--expire=now", "--all"); err != nil {
			return err
		}
		// A clean filter for every file, which a Git command run with
		// the clone's configuration would start.
		if err := git("config", "filter.evil.clean", "touch "+strconv.Quote(filepath.Join(dir, "evil-ran"))+"; cat"); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(clone, ".git", "info", "attributes"), []byte("* filter=evil\n"), 0o600); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(clone, "work"), []byte("changed\n"), 0o600)
	}
	return nil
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
