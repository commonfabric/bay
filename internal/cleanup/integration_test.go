//go:build integration

// These tests close bays with real git and tmux. Nothing they run can reach
// the user's tmux, bay or docket: the first tmux and gh on PATH are scripts,
// of which tmux adds a socket in the test's own folder to every command and
// gh fails; HOME and the folders bay and docket use are in that folder; and
// a test stops at once when tmux does not answer from that socket.

package cleanup

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/config"
	"github.com/commonfabric/bay/internal/docket"
	"github.com/commonfabric/bay/internal/engine"
	"github.com/commonfabric/bay/internal/git"
	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/manifest/manifesttest"
	"github.com/commonfabric/bay/internal/occupant"
	"github.com/commonfabric/bay/internal/panes"
	"github.com/commonfabric/bay/internal/tmux"
)

type world struct {
	t        *testing.T
	dir      string
	manifest string
	eng      *engine.Engine
	c        *Cleaner
	item     docket.Item
	bay      *manifest.Bay
}

func (w *world) run(dir, name string, args ...string) string {
	w.t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		w.t.Fatalf("%s %v: %v\n%s", name, args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (w *world) write(path, text string) {
	w.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o755); err != nil {
		w.t.Fatal(err)
	}
}

// useSocket makes every tmux command use one of the test's own sockets.
func (w *world) useSocket(name string) { w.t.Setenv("BAY_TEST_SOCKET", filepath.Join(w.dir, name)) }

func realWorld(t *testing.T) *world {
	git.RemoteAnswerFor = 0
	t.Helper()
	program, err := exec.LookPath("tmux")
	if err != nil {
		t.Skip("no tmux")
	}
	// A socket's path must be short, so the folder is not t.TempDir().
	dir, err := os.MkdirTemp("/tmp", "baycl-")
	if err != nil {
		t.Fatal(err)
	}
	if dir, err = filepath.EvalSymlinks(dir); err != nil {
		t.Fatal(err)
	}
	w := &world{t: t, dir: dir, manifest: filepath.Join(dir, "state", "manifest.json")}
	bin := filepath.Join(dir, "bin")
	w.write(filepath.Join(bin, "tmux"), fmt.Sprintf(
		"#!/bin/sh\ncase \"$BAY_TEST_SOCKET\" in %s/*) ;; *) echo 'no test socket' >&2; exit 9;; esac\nexec %s -f /dev/null -S \"$BAY_TEST_SOCKET\" \"$@\"\n", dir, program))
	w.write(filepath.Join(bin, "gh"), "#!/bin/sh\nexit 1\n")
	w.write(filepath.Join(bin, "docket"), "#!/bin/sh\nexit 1\n")
	home := filepath.Join(dir, "home")
	w.write(filepath.Join(home, ".gitconfig"), "[user]\nname = t\nemail = t@example.com\n[init]\ndefaultBranch = main\n")
	for k, v := range map[string]string{
		"PATH": bin + ":" + os.Getenv("PATH"), "HOME": home, "SHELL": "/bin/sh", "ENV": "", "TMUX": "", "TMUX_PANE": "",
		"XDG_DATA_HOME": filepath.Join(dir, "data"), "XDG_CONFIG_HOME": filepath.Join(dir, "config"),
		"DOCKET_STATE": filepath.Join(dir, "docket"), "TMUX_TMPDIR": dir, "GIT_CONFIG_NOSYSTEM": "1", "CODEX_HOME": "",
	} {
		t.Setenv(k, v)
	}
	w.useSocket("s")
	if found, _ := exec.LookPath("tmux"); found != filepath.Join(bin, "tmux") {
		t.Fatalf("tmux is %s", found)
	}
	t.Cleanup(func() {
		for _, s := range []string{"s", "other"} {
			_ = exec.Command(program, "-S", filepath.Join(dir, s), "kill-server").Run()
		}
		_ = os.RemoveAll(dir)
	})
	w.run(dir, "git", "init", "-q", "--bare", "remote.git")
	w.run(dir, "git", "clone", "-q", "remote.git", "repo")
	repo := filepath.Join(dir, "repo")
	w.write(filepath.Join(repo, ".gitignore"), ".env\nnode_modules\nCLAUDE.local.md\n")
	w.run(repo, "git", "checkout", "-q", "-B", "main")
	w.run(repo, "git", "add", ".")
	w.run(repo, "git", "commit", "-q", "-m", "a")
	w.run(repo, "git", "push", "-q", "origin", "main")
	w.run(repo, "git", "remote", "set-head", "origin", "main")
	w.write(w.manifest, "")
	_ = os.Remove(w.manifest)
	manifesttest.Save(w.manifest, &manifest.Manifest{Version: manifest.CurrentVersion,
		Docks: []manifest.Dock{{Name: "lab", Path: repo, Bays: []manifest.Bay{}}}})
	cfg := &config.Config{Agents: map[string]config.AgentConfig{}, Docks: map[string]config.DockConfig{"lab": {}}}
	w.eng = engine.New(cfg, filepath.Join(dir, "config.toml"), w.manifest, filepath.Join(dir, "state", "archive.json"), panes.Tmux(tmux.NewReal()), git.NewReal())
	w.bay = w.newBay("job")
	if got := w.run(dir, "tmux", "display-message", "-p", "#{socket_path}"); got != filepath.Join(dir, "s") {
		t.Fatalf("tmux answers from %s", got)
	}
	finished := "finished"
	w.item = docket.Item{Name: "job", Status: "closed", Outcome: &finished, Cleanup: "wanted",
		ClosedAt: time.Now().Add(-time.Hour).Format(time.RFC3339)}
	w.c = w.cleaner()
	w.eng.ItemCleanup = func(string) (bool, error) { return w.item.Status == "closed" && w.item.Cleanup != "", nil }
	return w
}

func (w *world) cleaner() *Cleaner {
	return &Cleaner{Engine: w.eng, System: occupant.RealSystem{}, Now: time.Now,
		Items: func() (map[string]docket.Item, error) { return map[string]docket.Item{"job": w.item}, nil }}
}

func (w *world) newBay(item string) *manifest.Bay {
	w.t.Helper()
	bay, err := w.eng.BayNew(engine.BayNewOptions{Dock: "lab", Shell: true, Item: item})
	if err != nil {
		panes, listErr := exec.Command("tmux", "list-panes", "-a", "-F", "#{session_name} #{window_id} #{pane_pid} dead=#{pane_dead} #{pane_dead_status}").CombinedOutput()
		w.t.Fatalf("%v; tmux has (%v):\n%s", err, listErr, panes)
	}
	w.edit(bay.ID, func(b *manifest.Bay) { b.ItemSince -= 3600 })
	bay, _ = w.eng.BayShow("lab", bay.ID)
	if !strings.HasPrefix(bay.Path, w.dir+"/") {
		w.t.Fatalf("the bay is at %s", bay.Path)
	}
	// The pane's shell has started when it has a process.
	time.Sleep(500 * time.Millisecond)
	return bay
}

func (w *world) edit(id string, do func(*manifest.Bay)) {
	w.t.Helper()
	if err := manifest.LockedUpdate(w.manifest, func(m *manifest.Manifest) error {
		do(m.FindDock("lab").FindBayByID(id))
		return nil
	}); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) now() *manifest.Bay {
	m, err := w.eng.LoadManifest()
	if err != nil {
		w.t.Fatal(err)
	}
	return m.FindDock("lab").FindBayByID(w.bay.ID)
}

func (w *world) window() string { return w.bay.Surfaces[0].Tmux.WindowID }

func (w *world) windows() string {
	return w.run(w.dir, "tmux", "list-windows", "-a", "-F", "#{window_id}")
}

func (w *world) gone() {
	w.t.Helper()
	w.c.Run()
	if b := w.now(); b != nil {
		w.t.Fatalf("the bay stays: %+v", b.CloseBlocked)
	}
	if _, err := os.Stat(w.bay.Path); err == nil {
		w.t.Error("the worktree stays")
	}
	for _, id := range strings.Fields(w.windows()) {
		if id == w.window() {
			w.t.Error("the bay's window stays")
		}
	}
}

func (w *world) kept(short string) {
	w.t.Helper()
	w.c = w.cleaner() // without what an earlier pass remembers
	w.c.Run()
	b := w.now()
	if b == nil {
		w.t.Fatal("the bay was removed")
	}
	if _, err := os.Stat(b.Path); err != nil {
		w.t.Error("the worktree was removed")
	}
	if b.CloseBlocked == nil || b.CloseBlocked.Short() != short {
		w.t.Errorf("blocked %+v, want %q", b.CloseBlocked, short)
	}
}

func TestIntegration_ACleanMergedBayIsRemoved(t *testing.T) {
	w := realWorld(t)
	w.write(filepath.Join(w.bay.Path, "node_modules", "x", "y.js"), "1")
	w.gone()
}

func TestIntegration_WhatWouldBeLostKeepsTheBay(t *testing.T) {
	w := realWorld(t)
	w.write(filepath.Join(w.bay.Path, ".env"), "secret")
	w.write(filepath.Join(w.bay.Path, "node_modules", "y.js"), "1")
	w.kept("1 ignored file")
	_ = os.Remove(filepath.Join(w.bay.Path, ".env"))
	w.write(filepath.Join(w.bay.Path, "new"), "1")
	w.kept("1 file")
	w.run(w.bay.Path, "git", "add", "new")
	w.run(w.bay.Path, "git", "commit", "-q", "-m", "b")
	w.kept("1 commit")
	w.run(w.bay.Path, "git", "push", "-q", "origin", "HEAD:main")
	w.c = w.cleaner() // without the wait before a kept bay is checked again
	w.gone()
}

func TestIntegration_ARunningProgramKeepsTheBay(t *testing.T) {
	w := realWorld(t)
	w.run(w.dir, "tmux", "send-keys", "-t", w.bay.Surfaces[0].Tmux.PaneID, "sleep 300", "Enter")
	time.Sleep(time.Second)
	w.kept("running sleep")
	w.run(w.dir, "tmux", "send-keys", "-t", w.bay.Surfaces[0].Tmux.PaneID, "C-c")
	time.Sleep(time.Second)
	// A pane bay has no record of.
	w.run(w.dir, "tmux", "split-window", "-d", "-t", w.window(), "-c", w.bay.Path, "sleep 300")
	time.Sleep(time.Second)
	w.kept("running sleep")
}

// emptied ends the bay's last window and the wait after it.
func (w *world) emptied(t *testing.T) {
	t.Helper()
	w.run(w.dir, "tmux", "kill-window", "-t", w.window())
	w.eng.SyncAll()
	w.edit(w.bay.ID, func(b *manifest.Bay) {
		if b.PendingCloseAt == 0 || len(b.Surfaces) > 0 {
			t.Fatalf("the bay is not emptied: %+v", b)
		}
		b.PendingCloseAt = 1
	})
	w.eng.SyncAll()
}

// The last window of a bay goes away. Cleanup alone decides about the bays
// of an item that docket marked. Another bay is closed, unless it holds
// ignored files.
func TestIntegration_AnEmptiedBay(t *testing.T) {
	for _, c := range []struct {
		name, status, mark string
		file               string // an ignored file in the bay
		stays              bool
		reason             string // what is recorded when the bay was emptied
	}{
		{"wanted", "closed", "wanted", "", true, ""},
		{"kept", "closed", "kept", "", true, ""},
		{"open", "open", "", "", false, ""},
		{"old", "closed", "", "", false, ""},
		{"wanted, ignored", "closed", "wanted", ".env", true, ""},
		{"kept, ignored", "closed", "kept", ".env", true, ""},
		{"open, ignored", "open", "", ".env", true, "1 ignored file"},
		{"old, ignored", "closed", "", ".env", true, "1 ignored file"},
		{"open, rebuildable", "open", "", "node_modules/x", false, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := realWorld(t)
			w.newBay("other") // keeps the dock's session
			if c.file != "" {
				w.write(filepath.Join(w.bay.Path, c.file), "secret")
			}
			w.item.Status, w.item.Cleanup = c.status, c.mark
			w.emptied(t)
			_, err := os.Stat(w.bay.Path)
			b := w.now()
			if (err == nil) != c.stays || (b != nil) != c.stays {
				t.Fatalf("stays: folder %v, bay %v", err == nil, b != nil)
			}
			if b != nil && c.mark == "" {
				w.c.Run()
				b = w.now()
			}
			if b != nil {
				got := ""
				if b.CloseBlocked != nil {
					got = b.CloseBlocked.Short()
				}
				if got != c.reason {
					t.Errorf("reason %q, want %q", got, c.reason)
				}
			}
			if c.mark == "wanted" && c.file != "" {
				w.kept("1 ignored file")
			}
		})
	}
}

// A copy of the checkout's file does not keep a bay, whether its item was
// closed or it lost its last window.
func TestIntegration_ACopyOfTheCheckoutsFileDoesNotKeepTheBay(t *testing.T) {
	for _, empty := range []bool{false, true} {
		for _, edited := range []bool{false, true} {
			t.Run(fmt.Sprintf("emptied %v, edited %v", empty, edited), func(t *testing.T) {
				w := realWorld(t)
				w.newBay("other")
				m, err := w.eng.LoadManifest()
				if err != nil {
					t.Fatal(err)
				}
				checkout := m.FindDock("lab").Path
				w.write(filepath.Join(checkout, ".worktreeinclude"), ".env\n")
				w.write(filepath.Join(checkout, ".env"), "secret")
				text := "secret"
				if edited {
					text = "edited"
				}
				w.write(filepath.Join(w.bay.Path, ".env"), text)
				if !empty {
					if edited {
						w.kept("1 ignored file")
					} else {
						w.gone()
					}
					return
				}
				w.item.Status, w.item.Cleanup = "open", ""
				w.emptied(t)
				if (w.now() != nil) != edited {
					t.Errorf("the bay stays: %v", w.now() != nil)
				}
			})
		}
	}
}

func TestIntegration_AnUnreadableDocketLeavesAnEmptiedBay(t *testing.T) {
	w := realWorld(t)
	w.newBay("other")
	w.eng.ItemCleanup = func(string) (bool, error) { return false, os.ErrPermission }
	w.run(w.dir, "tmux", "kill-window", "-t", w.window())
	w.eng.SyncAll()
	w.edit(w.bay.ID, func(b *manifest.Bay) { b.PendingCloseAt = 1 })
	w.eng.SyncAll()
	if w.now() == nil || w.now().PendingCloseAt != 1 {
		t.Fatalf("%+v", w.now())
	}
	w.eng.ItemCleanup = func(string) (bool, error) { return false, nil }
	w.eng.SyncAll()
	if w.now() != nil {
		t.Error("the bay is not closed once docket can be read")
	}
}

func TestIntegration_ATmuxThatDoesNotHaveTheBayKeepsIt(t *testing.T) {
	w := realWorld(t)
	w.run(w.dir, "tmux", "send-keys", "-t", w.bay.Surfaces[0].Tmux.PaneID, "sleep 300", "Enter")
	// No server at the socket.
	w.useSocket("other")
	w.kept("session unknown")
	// Another server, without the dock's session.
	w.run(w.dir, "tmux", "new-session", "-d", "-s", "else")
	w.kept("session unknown")
	// Another server with a session of the dock's name, which does not have
	// the dock's marker: the bay's panes are not shown to be its own.
	w.run(w.dir, "tmux", "new-session", "-d", "-s", "lab")
	w.kept("panes not bay's")
	// The dock's session, marked, without the bay's window.
	m, _ := w.eng.LoadManifest()
	w.run(w.dir, "tmux", "set-option", "-t", "=lab:", tmux.SessionIDOption, m.FindDock("lab").SessionID)
	w.kept("session unknown")
}

// A restarted server gives the bay's ids to other windows.
func TestIntegration_ReusedIDs(t *testing.T) {
	w := realWorld(t)
	m, _ := w.eng.LoadManifest()
	marker := m.FindDock("lab").SessionID
	w.run(w.dir, "tmux", "kill-server")
	for end := time.Now().Add(10 * time.Second); exec.Command("tmux", "list-sessions").Run() == nil; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the tmux server still answers 10 seconds after kill-server")
		}
	}
	w.run(w.dir, "tmux", "new-session", "-d", "-s", "lab", "-c", w.dir)
	for range 6 {
		w.run(w.dir, "tmux", "new-window", "-d", "-t", "=lab:", "-c", w.dir)
	}
	before := w.windows()
	if !strings.Contains(before, w.window()) {
		t.Fatalf("%s is not given out again: %s", w.window(), before)
	}
	// The bay's panes are not shown to be its own, which is asked before
	// what runs in them.
	w.kept("panes not bay's")
	w.run(w.dir, "tmux", "set-option", "-t", "=lab:", tmux.SessionIDOption, marker)
	w.kept("session unknown")
	if after := w.windows(); after != before {
		t.Errorf("windows were %q and are %q", before, after)
	}
}

func (w *world) approve() engine.ItemClose {
	m, _ := w.eng.LoadManifest()
	d := m.FindDock("lab")
	b := d.FindBayByID(w.bay.ID)
	look, err := w.eng.LookAt(d, b)
	if err != nil {
		w.t.Fatal(err)
	}
	found := w.eng.InspectClose(d, b)
	return engine.ItemClose{Dock: "lab", Bay: b.ID, Item: "job", Path: b.Path,
		Approved: &engine.Approved{Content: look.Content, LosesFiles: found != nil && found.Files > 0},
		Still:    func(*manifest.Dock, *manifest.Bay) error { return nil }}
}

func TestIntegration_AFinishLosesOnlyWhatWasShown(t *testing.T) {
	for name, change := range map[string]func(w *world){
		"nothing": func(w *world) {},
		"commits": func(w *world) { w.run(w.bay.Path, "git", "commit", "-q", "--allow-empty", "-m", "local") },
		"files":   func(w *world) { w.write(filepath.Join(w.bay.Path, "f"), "1") },
		"ignored": func(w *world) { w.write(filepath.Join(w.bay.Path, ".env"), "1") },
		"ignored file": func(w *world) {
			w.write(filepath.Join(w.bay.Path, ".env"), "1")
			w.write(filepath.Join(w.bay.Path, "f"), "1")
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := realWorld(t)
			change(w)
			it := w.approve()
			// Written after the first look, while the bay is claimed.
			looks := 0
			it.Still = func(*manifest.Dock, *manifest.Bay) error {
				if looks++; looks == 2 {
					w.write(filepath.Join(w.bay.Path, "late"), "unnamed")
				}
				return nil
			}
			if err := w.eng.CloseForItem(it); err == nil {
				t.Fatal("closed with a file that was not shown")
			}
			if _, err := os.Stat(filepath.Join(w.bay.Path, "late")); err != nil || w.now() == nil || w.now().ClosingSince != 0 || w.now().RemovingSince != 0 {
				t.Errorf("%v %+v", err, w.now())
			}
			_ = os.Remove(filepath.Join(w.bay.Path, "late"))
			if err := w.eng.CloseForItem(w.approve()); err != nil || w.now() != nil {
				t.Errorf("not closed: %v", err)
			}
		})
	}
}

func TestIntegration_ARemovalThatWasNotFinishedIsFinished(t *testing.T) {
	w := realWorld(t)
	w.run(filepath.Join(w.dir, "repo"), "git", "worktree", "remove", w.bay.Path)
	// Without the mark, a folder that is gone says nothing.
	w.c.Run()
	if b := w.now(); b == nil || b.CloseBlocked == nil || b.CloseBlocked.Kind != manifest.BlockError {
		t.Fatalf("%+v", b)
	}
	w.edit(w.bay.ID, func(b *manifest.Bay) { b.RemovingSince = time.Now().Unix() - 1000 })
	// A kept bay is looked at again a minute later; a new cleaner looks now.
	w.c = w.cleaner()
	w.gone()
}

// The branch's commit is in no remote, and HEAD was moved off it. bay's
// sync clears the recorded branch.
func TestIntegration_ABranchThatHEADLeftKeepsTheBay(t *testing.T) {
	w := realWorld(t)
	w.run(w.bay.Path, "git", "checkout", "-q", "-b", "feature")
	w.eng.SyncAll()
	w.write(filepath.Join(w.bay.Path, "only-here"), "1")
	w.run(w.bay.Path, "git", "add", ".")
	w.run(w.bay.Path, "git", "commit", "-q", "-m", "only here")
	commit := w.run(w.bay.Path, "git", "rev-parse", "HEAD")
	w.run(w.bay.Path, "git", "checkout", "-q", "--detach", "origin/main")
	w.eng.SyncAll()
	repo := filepath.Join(w.dir, "repo")
	if got := w.run(repo, "git", "rev-parse", "feature"); got != commit {
		t.Fatalf("feature is at %s", got)
	}
	w.c.Run()
	if b := w.now(); b == nil || b.CloseBlocked == nil || b.CloseBlocked.Kind != manifest.BlockLeft || b.CloseBlocked.Left != 2 {
		t.Fatalf("%+v", b)
	}
	// The branch was deleted: only the HEAD log names the commit.
	w.run(repo, "git", "branch", "-D", "feature")
	w.c = w.cleaner()
	w.c.Run()
	if b := w.now(); b == nil || b.CloseBlocked.Left != 1 || b.CloseBlocked.LeftNames != commit[:9] {
		t.Fatalf("%+v", b)
	}
	// On the remote, it is not lost.
	w.run(repo, "git", "push", "-q", "origin", commit+":refs/heads/kept")
	w.run(repo, "git", "fetch", "-q")
	w.c = w.cleaner()
	w.gone()
}

// A folder that is missing while git has the worktree is what an unmounted
// volume looks like.
func TestIntegration_AMissingFolderWithAWorktreeRecordIsKept(t *testing.T) {
	w := realWorld(t)
	w.edit(w.bay.ID, func(b *manifest.Bay) { b.RemovingSince = time.Now().Unix() - 1000 })
	if err := os.Rename(w.bay.Path, w.bay.Path+"-away"); err != nil {
		t.Fatal(err)
	}
	w.c.Run()
	if b := w.now(); b == nil || b.CloseBlocked == nil || b.CloseBlocked.Kind != manifest.BlockError {
		t.Fatalf("%+v", b)
	}
	if err := os.Rename(w.bay.Path+"-away", w.bay.Path); err != nil {
		t.Fatal(err)
	}
	w.c = w.cleaner()
	w.gone()
}

// Commits that a rewrite of the branch dropped, with nothing else left.
func TestIntegration_DroppedCommitsKeepTheBay(t *testing.T) {
	for _, how := range []string{"checkout -B", "reset", "detached, reset, back", "amend", "rebase"} {
		t.Run(how, func(t *testing.T) {
			w := realWorld(t)
			git := func(args ...string) string { return w.run(w.bay.Path, "git", args...) }
			const branch = "work"
			git("checkout", "-q", "-b", branch)
			commit := func() string {
				w.write(filepath.Join(w.bay.Path, "work.txt"), "work")
				git("add", "work.txt")
				git("commit", "-q", "-m", "work")
				return git("rev-parse", "HEAD")
			}
			var sha string
			switch how {
			case "checkout -B":
				sha = commit()
				git("checkout", "-q", "-B", branch, "origin/main")
			case "reset":
				sha = commit()
				git("reset", "-q", "--hard", "origin/main")
			case "amend":
				sha = commit()
				w.write(filepath.Join(w.bay.Path, "work.txt"), "less")
				git("commit", "-q", "-a", "--amend", "-m", "other")
				git("push", "-q", "origin", "HEAD:main")
			case "rebase":
				sha = commit()
				git("commit", "-q", "--allow-empty", "-m", "second")
				git("-c", "sequence.editor=sed -i.bak 1d", "rebase", "-q", "-i", "origin/main")
				git("push", "-q", "origin", "HEAD:main")
			default:
				git("checkout", "-q", "--detach")
				sha = commit()
				git("reset", "-q", "--hard", branch)
				git("checkout", "-q", branch)
			}
			w.c.Run()
			b := w.now()
			if b == nil || b.CloseBlocked == nil || b.CloseBlocked.Kind != manifest.BlockLeft {
				t.Fatalf("%+v", b)
			}
			git("tag", "kept", sha)
			git("push", "-q", "origin", "kept")
			if how == "reset" {
				w.c = w.cleaner()
				w.gone()
			}
		})
	}
}

func TestIntegration_AWorktreeWithoutALogIsKept(t *testing.T) {
	w := realWorld(t)
	log := w.run(w.bay.Path, "git", "rev-parse", "--path-format=absolute", "--git-path", "logs/HEAD")
	if err := os.Truncate(log, 0); err != nil {
		t.Fatal(err)
	}
	w.kept("no log")
}

// The bay loses its last window, and what it dropped is nowhere else.
func TestIntegration_AnEmptiedBayWithADroppedCommitStays(t *testing.T) {
	for _, status := range []string{"open", "closed"} {
		t.Run(status, func(t *testing.T) {
			w := realWorld(t)
			w.newBay("other")
			git := func(args ...string) { w.run(w.bay.Path, "git", args...) }
			git("commit", "-q", "--allow-empty", "-m", "work")
			git("reset", "-q", "--hard", "origin/main")
			w.item.Status, w.item.Cleanup = status, ""
			w.emptied(t)
			w.c.Run()
			b := w.now()
			if b == nil || b.CloseBlocked == nil || b.CloseBlocked.Short() != "1 old commit" {
				t.Errorf("%s: %+v", status, b)
			}
		})
	}
}

func TestIntegration_ACommitOnABranchTheRemoteDeletedKeepsTheBay(t *testing.T) {
	for _, drop := range []bool{true, false} {
		t.Run(fmt.Sprint("dropped ", drop), func(t *testing.T) {
			w := realWorld(t)
			w.newBay("other")
			w.write(filepath.Join(w.bay.Path, "work.txt"), "work")
			w.run(w.bay.Path, "git", "add", "work.txt")
			w.run(w.bay.Path, "git", "commit", "-q", "-m", "work")
			w.run(w.bay.Path, "git", "push", "-q", "origin", "HEAD:refs/heads/topic")
			remote := w.run(w.bay.Path, "git", "remote", "get-url", "origin")
			w.run(remote, "git", "update-ref", "-d", "refs/heads/topic")
			if drop {
				w.run(w.bay.Path, "git", "reset", "-q", "--hard", "origin/main")
				w.kept("1 old commit")
				return
			}
			w.item.Status, w.item.Cleanup = "open", ""
			w.emptied(t)
			if b := w.now(); b == nil || b.CloseBlocked == nil || b.CloseBlocked.Kind != manifest.BlockCommits {
				t.Errorf("%+v", b)
			}
		})
	}
}

func (w *world) commit(name, text string) string {
	w.write(filepath.Join(w.bay.Path, name), text)
	w.run(w.bay.Path, "git", "add", name)
	w.run(w.bay.Path, "git", "commit", "-q", "-m", name)
	return w.run(w.bay.Path, "git", "rev-parse", "HEAD")
}

func (w *world) branch(name string) {
	w.run(w.bay.Path, "git", "checkout", "-q", "-b", name)
	w.edit(w.bay.ID, func(b *manifest.Bay) { b.Worktree.Branch = name })
}

// holders are the refs that hold a commit, without the local copies of the
// remote's branches.
func (w *world) holders(sha string) string {
	return w.run(filepath.Join(w.dir, "repo"), "git", "for-each-ref", "--format=%(refname)", "--contains", sha, "refs/heads", "refs/tags")
}

func TestIntegration_AWhitespaceDifferenceKeepsTheBay(t *testing.T) {
	for _, how := range []string{"cleanup", "emptied", "bay close"} {
		t.Run(how, func(t *testing.T) {
			w := realWorld(t)
			w.newBay("other")
			w.branch("work")
			w.commit("f.py", "if x:\n    a()\nb()\n")
			repo := filepath.Join(w.dir, "repo")
			w.write(filepath.Join(repo, "f.py"), "if x:\n    a()\n    b()\n")
			w.run(repo, "git", "add", "f.py")
			w.run(repo, "git", "commit", "-q", "-m", "f")
			w.run(repo, "git", "push", "-q", "origin", "main")
			w.run(repo, "git", "fetch", "-q")
			switch how {
			case "cleanup":
				w.c.Run()
			case "emptied":
				w.item.Status, w.item.Cleanup = "open", ""
				w.emptied(t)
			default:
				if err := w.eng.BayClose("lab", w.bay.ID, false); err == nil {
					t.Error("closed")
				}
			}
			if w.now() == nil {
				t.Error("the bay is gone")
			}
		})
	}
}

// The remote deleted the branch, and only the local copy of it is left: a
// close that was agreed to keeps the branch it said would stay.
func TestIntegration_AnAgreedCloseKeepsTheOnlyBranch(t *testing.T) {
	for _, how := range []string{"agreed", "forced", "tidy"} {
		t.Run(how, func(t *testing.T) {
			w := realWorld(t)
			w.newBay("other")
			w.item.Status, w.item.Cleanup = "open", ""
			w.branch("work")
			sha := w.commit("work.txt", "a day of work")
			w.run(w.bay.Path, "git", "push", "-q", "-u", "origin", "work")
			w.run(w.run(w.bay.Path, "git", "remote", "get-url", "origin"), "git", "update-ref", "-d", "refs/heads/work")
			switch how {
			case "tidy":
				_, _ = w.eng.BayTidy("lab", w.bay.ID)
			case "forced":
				if err := w.eng.BayClose("lab", w.bay.ID, true); err != nil {
					t.Fatal(err)
				}
			default:
				m, _ := w.eng.LoadManifest()
				d := m.FindDock("lab")
				look, err := w.eng.LookAt(d, d.FindBayByID(w.bay.ID))
				if err != nil {
					t.Fatal(err)
				}
				if text := strings.Join(look.Block.Losses(), "; "); !strings.Contains(text, "only the local branch work has") {
					t.Error(text)
				}
				if err := w.eng.BayCloseApproved("lab", w.bay.ID, look.Content); err != nil {
					t.Fatal(err)
				}
			}
			if got := w.holders(sha); got != "refs/heads/work" {
				t.Errorf("held by %q", got)
			}
		})
	}
}

func TestIntegration_APausedRebaseKeepsTheBay(t *testing.T) {
	for _, stale := range []bool{false, true} {
		for _, how := range []string{"bay close", "emptied", "cleanup"} {
			t.Run(fmt.Sprintf("%s, stale %v", how, stale), func(t *testing.T) {
				w := realWorld(t)
				w.newBay("other")
				w.branch("work")
				sha := w.commit("work.txt", "a day of work")
				if stale {
					w.run(w.bay.Path, "git", "push", "-q", "-u", "origin", "work")
					w.run(w.run(w.bay.Path, "git", "remote", "get-url", "origin"), "git", "update-ref", "-d", "refs/heads/work")
				}
				editor := filepath.Join(w.dir, "editor.sh")
				w.write(editor, "#!/bin/sh\n{ echo break; cat \"$1\"; } > \"$1.n\" && mv \"$1.n\" \"$1\"\n")
				if err := os.Chmod(editor, 0o755); err != nil {
					t.Fatal(err)
				}
				w.run(w.bay.Path, "git", "-c", "sequence.editor="+editor, "rebase", "-q", "-i", "origin/main")
				switch how {
				case "cleanup":
					w.c.Run()
				case "emptied":
					w.item.Status, w.item.Cleanup = "open", ""
					w.emptied(t)
				default:
					if err := w.eng.BayClose("lab", w.bay.ID, false); err == nil {
						t.Error("closed")
					}
				}
				if w.now() == nil || w.holders(sha) != "refs/heads/work" {
					t.Errorf("bay %v, held by %q", w.now() != nil, w.holders(sha))
				}
			})
		}
	}
}

// The remote loses the branch between the question and the removal, within
// the time its answer serves other questions.
func TestIntegration_ARemovalAsksTheRemoteAnew(t *testing.T) {
	for _, how := range []string{"agreed", "agreed, item", "bay close", "cleanup"} {
		t.Run(how, func(t *testing.T) {
			w := realWorld(t)
			w.newBay("other")
			git.RemoteAnswerFor = time.Minute
			t.Cleanup(func() { git.RemoteAnswerFor = 0 })
			w.branch("work")
			w.commit("work.txt", "a day of work")
			w.run(w.bay.Path, "git", "push", "-q", "-u", "origin", "work")
			m, _ := w.eng.LoadManifest()
			d := m.FindDock("lab")
			look, err := w.eng.LookAt(d, d.FindBayByID(w.bay.ID))
			if err != nil || look.Block.Unheld {
				t.Fatalf("%+v %v", look.Block, err)
			}
			agreed := w.approve()
			w.run(w.run(w.bay.Path, "git", "remote", "get-url", "origin"), "git", "update-ref", "-d", "refs/heads/work")
			switch how {
			case "agreed":
				err = w.eng.BayCloseApproved("lab", w.bay.ID, look.Content)
			case "agreed, item":
				err = w.eng.CloseForItem(agreed)
			case "bay close":
				err = w.eng.BayClose("lab", w.bay.ID, false)
			default:
				w.c.Run()
				err = errors.New("kept")
			}
			if err == nil || w.now() == nil {
				t.Errorf("removed by an old answer: %v", err)
			}
		})
	}
}

// No way of closing a bay removes what git status does not list.
func TestIntegration_WhatGitStatusHidesKeepsTheBay(t *testing.T) {
	for _, hide := range []string{"skip-worktree", "assume-unchanged", "untracked"} {
		for _, how := range []string{"cleanup", "bay close", "done"} {
			t.Run(hide+" "+how, func(t *testing.T) {
				w := realWorld(t)
				w.newBay("other")
				if hide == "untracked" {
					w.run(w.bay.Path, "git", "config", "status.showUntrackedFiles", "no")
					w.write(filepath.Join(w.bay.Path, "new.txt"), "work")
				} else {
					w.run(w.bay.Path, "git", "update-index", "--"+hide, ".gitignore")
					w.write(filepath.Join(w.bay.Path, ".gitignore"), ".env\nnode_modules\nCLAUDE.local.md\nwork\n")
				}
				switch how {
				case "cleanup":
					w.c.Run()
				case "bay close":
					if err := w.eng.BayClose("lab", w.bay.ID, false); err == nil || !strings.Contains(err.Error(), "1 uncommitted file") {
						t.Errorf("%v", err)
					}
				default:
					_, _, _ = w.eng.BayCloseDone("lab", false, false)
				}
				if w.now() == nil {
					t.Error("removed")
				}
			})
		}
	}
}

// What is written during an automatic close is seen before the removal, also
// where git's own check does not see it.
func TestIntegration_AHiddenFileWrittenDuringACloseKeepsTheBay(t *testing.T) {
	for _, hide := range []string{"skip-worktree", "assume-unchanged", "untracked"} {
		t.Run(hide, func(t *testing.T) {
			w := realWorld(t)
			file := filepath.Join(w.bay.Path, "new.txt")
			if hide == "untracked" {
				w.run(w.bay.Path, "git", "config", "status.showUntrackedFiles", "no")
			} else {
				w.run(w.bay.Path, "git", "update-index", "--"+hide, ".gitignore")
				file = filepath.Join(w.bay.Path, ".gitignore")
			}
			it := w.approve()
			it.Approved, it.Head = nil, w.run(w.bay.Path, "git", "rev-parse", "HEAD")
			looks := 0
			it.Still = func(*manifest.Dock, *manifest.Bay) error {
				if looks++; looks == 2 {
					w.write(file, ".env\nnode_modules\nCLAUDE.local.md\nwork\n")
				}
				return nil
			}
			if err := w.eng.CloseForItem(it); err == nil || !strings.Contains(err.Error(), "files were changed") || w.now() == nil {
				t.Errorf("%v", err)
			}
			if text, err := os.ReadFile(file); err != nil || !strings.Contains(string(text), "work") {
				t.Errorf("%q %v", text, err)
			}
		})
	}
}

// A commit on a detached HEAD outlives the folder it was made in.
func TestIntegration_AMissingFolderKeepsTheBay(t *testing.T) {
	w := realWorld(t)
	w.newBay("other")
	w.item.Status, w.item.Cleanup = "open", ""
	w.run(w.bay.Path, "git", "checkout", "-q", "--detach")
	w.commit("work.txt", "work")
	sha := w.run(w.bay.Path, "git", "rev-parse", "HEAD")
	if err := os.Rename(w.bay.Path, w.bay.Path+"-away"); err != nil {
		t.Fatal(err)
	}
	if err := w.eng.BayClose("lab", w.bay.ID, false); err == nil || w.now() == nil {
		t.Fatalf("closed: %v", err)
	}
	repo := filepath.Join(w.dir, "repo")
	if out := w.run(repo, "git", "fsck", "--unreachable"); strings.Contains(out, sha) {
		t.Errorf("the commit is unreachable: %s", out)
	}
}

// An operation stopped on a conflict is named and can be agreed to.
func TestIntegration_AConflictIsNamed(t *testing.T) {
	for _, op := range []string{"rebase", "merge", "cherry-pick", "revert"} {
		t.Run(op, func(t *testing.T) {
			w := realWorld(t)
			w.newBay("other")
			w.branch("side")
			w.commit("f", "one")
			w.run(w.bay.Path, "git", "checkout", "-q", "-B", "work", "origin/main")
			w.commit("f", "two")
			args := []string{op, "side"}
			if op == "revert" {
				first := w.run(w.bay.Path, "git", "rev-parse", "HEAD")
				w.commit("f", "three")
				args = []string{op, "--no-edit", first}
			}
			cmd := exec.Command("git", args...)
			cmd.Dir = w.bay.Path
			if out, err := cmd.CombinedOutput(); err == nil {
				t.Fatalf("no conflict: %s", out)
			}
			m, _ := w.eng.LoadManifest()
			d := m.FindDock("lab")
			look, err := w.eng.LookAt(d, d.FindBayByID(w.bay.ID))
			if err != nil || look.Block == nil || look.Block.Files == 0 || look.Block.Doing == "" {
				t.Fatalf("%+v %v", look.Block, err)
			}
			if err := w.eng.BayClose("lab", w.bay.ID, false); err == nil || !strings.Contains(err.Error(), op) {
				t.Errorf("not named: %v", err)
			}
			if err := w.eng.BayCloseApproved("lab", w.bay.ID, look.Content); err != nil || w.now() != nil {
				t.Errorf("agreed to and not closed: %v", err)
			}
		})
	}
}

// Work squashed into the default branch does not keep a bay from a close by
// hand.
func TestIntegration_BayCloseAcceptsASquash(t *testing.T) {
	w := realWorld(t)
	w.newBay("other")
	w.branch("work")
	w.commit("f1", "1")
	w.commit("f2", "2")
	repo := filepath.Join(w.dir, "repo")
	w.run(repo, "git", "merge", "-q", "--squash", "work")
	w.run(repo, "git", "commit", "-q", "-m", "both")
	w.run(repo, "git", "push", "-q", "origin", "main")
	if err := w.eng.BayClose("lab", w.bay.ID, false); err != nil || w.now() != nil {
		t.Errorf("%v", err)
	}
}
