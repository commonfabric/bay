package monitor

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/manifest/manifesttest"
	"github.com/commonfabric/bay/internal/panes"
	"github.com/commonfabric/bay/internal/tmux"
)

// dataOf makes the data folder of a home, with a record of the dock "work"
// that has the session ID id, and returns the folder.
func dataOf(t *testing.T, home, id string) string {
	t.Helper()
	dir := filepath.Join(home, ".local", "share", "bay")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	mf := manifest.New()
	mf.Docks = []manifest.Dock{{Name: "work", SessionID: id}}
	manifesttest.Save(filepath.Join(dir, "manifest.json"), mf)
	return dir
}

// monitorIn returns a monitor of the data folder dir on mock.
func monitorIn(t *testing.T, dir string, mock tmux.Interface) *Monitor {
	t.Helper()
	patterns := filepath.Join(t.TempDir(), "waiting-patterns.txt")
	if err := os.WriteFile(patterns, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	return New(panes.Tmux(mock), filepath.Join(dir, "manifest.json"), patterns, filepath.Join(dir, "monitor.pid"), 1)
}

func TestCheckOwner(t *testing.T) {
	for _, tt := range []struct {
		name string
		// serverID is the session ID that the server's own data has for
		// the dock; "none" makes no data there.
		serverID string
		live     string // the ID of the session that runs
		own      bool   // the monitor uses the server's data
		noEnv    bool   // the server has neither variable
		want     bool   // refused
	}{
		{name: "the server's own data", serverID: "one", live: "one", own: true},
		{name: "a private home, or a copy of the data", serverID: "one", live: "one", want: true},
		{name: "a dock recorded without a session ID", serverID: "", live: "two", want: true},
		{name: "a server without the other data's sessions", serverID: "one", live: "two"},
		{name: "no data in the server's home", serverID: "none", live: "one"},
		{name: "a server without HOME", serverID: "one", live: "one", noEnv: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			setAccount(t, t.TempDir(), t.TempDir())
			serverHome := t.TempDir()
			mock := &silentTmux{Mock: tmux.NewMock()}
			if !tt.noEnv {
				mock.ServerEnv = map[string]string{"HOME": serverHome}
			}
			startSession(t, mock, tt.live)
			// The monitor's data names the same dock and session ID.
			dir := dataOf(t, t.TempDir(), "one")
			if tt.serverID != "none" {
				if server := dataOf(t, serverHome, tt.serverID); tt.own {
					dir = server
				}
			}
			err := monitorIn(t, dir, mock).CheckOwner()
			if ofOtherOwner(err) != tt.want || (!tt.want && err != nil) {
				t.Errorf("CheckOwner = %v, want refused %v", err, tt.want)
			}
		})
	}
}

func TestCheckOwner_XDGDataHomeAndLinks(t *testing.T) {
	home, link := t.TempDir(), filepath.Join(t.TempDir(), "link")
	dir := dataOf(t, home, "one")
	if err := os.Symlink(filepath.Dir(dir), link); err != nil {
		t.Fatal(err)
	}
	mock := &silentTmux{Mock: tmux.NewMock()}
	mock.ServerEnv = map[string]string{"HOME": t.TempDir(), "XDG_DATA_HOME": link}
	startSession(t, mock, "one")
	if err := monitorIn(t, dir, mock).CheckOwner(); err != nil {
		t.Errorf("the same folder by a link: %v", err)
	}
	if err := monitorIn(t, dataOf(t, t.TempDir(), "one"), mock).CheckOwner(); !ofOtherOwner(err) {
		t.Errorf("another folder: %v, want an OtherOwnerError", err)
	}
}

func TestCheckOwner_NotKnown(t *testing.T) {
	home := t.TempDir()
	other := dataOf(t, home, "one")
	mock := &silentTmux{Mock: tmux.NewMock()}
	mock.ServerEnv = map[string]string{"HOME": home}
	startSession(t, mock, "one")
	m := monitorIn(t, dataOf(t, t.TempDir(), "one"), mock)

	mock.silent = true
	if err := m.CheckOwner(); err == nil || ofOtherOwner(err) {
		t.Errorf("tmux does not answer: %v, want another error", err)
	}
	mock.silent = false
	if err := os.WriteFile(filepath.Join(other, "manifest.json"), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := m.CheckOwner(); err == nil || ofOtherOwner(err) {
		t.Errorf("the other record cannot be read: %v, want another error", err)
	}
}

func TestStart_RefusesTheServerOfOtherData(t *testing.T) {
	home := t.TempDir()
	dataOf(t, home, "one")
	mock := &silentTmux{Mock: tmux.NewMock()}
	mock.ServerEnv = map[string]string{"HOME": home}
	startSession(t, mock, "one")
	old := executable
	executable = func() (string, error) {
		t.Error("Start went on to start a program")
		return "", errors.New("not in this test")
	}
	t.Cleanup(func() { executable = old })
	m := monitorIn(t, dataOf(t, t.TempDir(), "one"), mock)
	if err := m.Start(); !ofOtherOwner(err) {
		t.Errorf("Start = %v, want an OtherOwnerError", err)
	}
	if err := m.Run(context.Background()); !ofOtherOwner(err) || !EndedItself(err) {
		t.Errorf("Run = %v, want an OtherOwnerError", err)
	}
}

// TestRun_EndsWhenTheServerGetsOtherBays starts a monitor before the other
// data has a record of the session. The mock is not changed while Run reads
// it.
func TestRun_EndsWhenTheServerGetsOtherBays(t *testing.T) {
	home := t.TempDir()
	mock := &silentTmux{Mock: tmux.NewMock()}
	mock.ServerEnv = map[string]string{"HOME": home}
	startSession(t, mock, "one")
	m := monitorIn(t, dataOf(t, t.TempDir(), "one"), mock)
	if err := runUntil(t, m, func() { dataOf(t, home, "one") }); !ofOtherOwner(err) {
		t.Fatalf("Run = %v, want an OtherOwnerError", err)
	}
}

// setAccount sets the account's home directory, and HOME.
func setAccount(t *testing.T, account, home string) {
	t.Helper()
	old := accountHome
	accountHome = func() string { return account }
	t.Cleanup(func() { accountHome = old })
	t.Setenv("HOME", home)
}

// TestCheckOwner_AServerThatATestStarted has the account's docks on a tmux
// server that was started with a test's home, which holds a copy of the
// account's record.
func TestCheckOwner_AServerThatATestStarted(t *testing.T) {
	account, scratch := t.TempDir(), t.TempDir()
	real, copied := dataOf(t, account, "one"), dataOf(t, scratch, "one")
	mock := &silentTmux{Mock: tmux.NewMock()}
	mock.ServerEnv = map[string]string{"HOME": scratch}
	startSession(t, mock, "one")

	setAccount(t, account, account)
	if err := monitorIn(t, real, mock).CheckOwner(); err != nil {
		t.Errorf("the account's monitor: %v", err)
	}
	// It needs no answer from tmux.
	mock.unreachable = true
	if err := monitorIn(t, real, mock).CheckOwner(); err != nil {
		t.Errorf("the account's monitor when tmux does not answer: %v", err)
	}
	mock.unreachable = false

	setAccount(t, account, scratch)
	var other *OtherOwnerError
	if err := monitorIn(t, copied, mock).CheckOwner(); !errors.As(err, &other) || other.Other != real {
		t.Errorf("the test's monitor: %v, want refused for %s", err, real)
	}
	// The test's bay gives the sessions it makes IDs of its own.
	if err := mock.SetSessionOption("work", "@bay-session-id", "two"); err != nil {
		t.Fatal(err)
	}
	if err := monitorIn(t, copied, mock).CheckOwner(); err != nil {
		t.Errorf("the test's monitor on a server with its own docks: %v", err)
	}
	// A dock's name alone does not show it to be the account's.
	dataOf(t, account, "")
	if err := monitorIn(t, copied, mock).CheckOwner(); err != nil {
		t.Errorf("the account's record has a dock of that name without an ID: %v", err)
	}
}

// TestCheckOwner_AnAccountThatSetsXDGDataHome has the monitor of a data
// folder outside the home directory, with HOME the account's, and another
// record in the home directory.
func TestCheckOwner_AnAccountThatSetsXDGDataHome(t *testing.T) {
	for _, tt := range []struct {
		name     string
		inHome   string // the session ID that the home directory's record has
		inServer bool   // the server was started with XDG_DATA_HOME set
		want     bool   // refused
	}{
		{name: "an old record", inHome: ""},
		{name: "an old record, and the server has XDG_DATA_HOME", inHome: "", inServer: true},
		{name: "a copy, and the server has XDG_DATA_HOME", inHome: "one", inServer: true},
		// A trial that sets only XDG_DATA_HOME is refused on the server
		// of the account's bays.
		{name: "a copy", inHome: "one", want: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			account, xdg := t.TempDir(), t.TempDir()
			setAccount(t, account, account)
			dataOf(t, account, tt.inHome)
			dir := filepath.Join(xdg, "bay")
			if err := os.Rename(dataOf(t, t.TempDir(), "one"), dir); err != nil {
				t.Fatal(err)
			}
			mock := &silentTmux{Mock: tmux.NewMock()}
			mock.ServerEnv = map[string]string{"HOME": account}
			if tt.inServer {
				mock.ServerEnv["XDG_DATA_HOME"] = xdg
			}
			startSession(t, mock, "one")
			if err := monitorIn(t, dir, mock).CheckOwner(); ofOtherOwner(err) != tt.want || (!tt.want && err != nil) {
				t.Errorf("CheckOwner = %v, want refused %v", err, tt.want)
			}
		})
	}
}

// TestCheckOwner_BaysInDocketItems has the other record in the form that
// keeps the bays' files in docket's items.
func TestCheckOwner_BaysInDocketItems(t *testing.T) {
	home := t.TempDir()
	dir := dataOf(t, home, "one")
	path := filepath.Join(dir, "manifest.json")
	mf := manifest.New()
	mf.Docks = []manifest.Dock{{Name: "work", SessionID: "one", Bays: []manifest.Bay{
		{ID: "b1", Name: "first", Type: manifest.BayTypeWorktree, Item: "auth"},
	}}}
	if err := manifesttest.Save(path, mf); err != nil {
		t.Fatal(err)
	}
	docket := filepath.Join(filepath.Dir(dir), "docket")
	item := filepath.Join(docket, "items", "aaa1")
	if err := os.MkdirAll(item, 0o755); err != nil {
		t.Fatal(err)
	}
	for file, text := range map[string]string{
		filepath.Join(item, "item.json"):     `{"id":"aaa1","name":"auth"}`,
		filepath.Join(docket, "layout.json"): `{"items":"id"}`,
	} {
		if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	none := func() ([]string, error) { return nil, nil }
	if !manifest.HasRecord(path) {
		if moved, err := manifest.Migrate(path, none); err != nil || !moved {
			t.Fatalf("Migrate: %v, %v", moved, err)
		}
	}
	if moved, err := manifest.MoveTabs(path, docket, none); err != nil || !moved {
		t.Fatalf("MoveTabs: %v, %v", moved, err)
	}

	mock := &silentTmux{Mock: tmux.NewMock()}
	mock.ServerEnv = map[string]string{"HOME": home}
	startSession(t, mock, "one")
	m := monitorIn(t, dataOf(t, t.TempDir(), "two"), mock)
	if err := m.CheckOwner(); !ofOtherOwner(err) {
		t.Errorf("CheckOwner = %v, want an OtherOwnerError", err)
	}
	// A copy without docket's items cannot be read.
	if err := os.Rename(docket, docket+"-gone"); err != nil {
		t.Fatal(err)
	}
	if err := m.CheckOwner(); !errors.Is(err, manifest.ErrNoItems) {
		t.Errorf("without docket's items: %v, want ErrNoItems", err)
	}
}

// TestRun_ChecksNothingWhileTheOwnerIsNotKnown also covers that the status
// file says so, and that the checks go on once the owner is known.
func TestRun_ChecksNothingWhileTheOwnerIsNotKnown(t *testing.T) {
	home := t.TempDir()
	other := filepath.Join(dataOf(t, home, "two"), "manifest.json")
	readable, err := os.ReadFile(other)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(other, []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	mock := &silentTmux{Mock: tmux.NewMock()}
	mock.ServerEnv = map[string]string{"HOME": home}
	startSession(t, mock, "one")
	m := monitorIn(t, dataOf(t, t.TempDir(), "one"), mock)
	m.log = io.Discard
	status := filepath.Join(t.TempDir(), "monitor-status.json")
	m.SetRuntimeStatus(status, "v1")
	checks := make(chan struct{}, 100)
	m.SetCleanup(func() { checks <- struct{}{} }) // every check starts it

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- m.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	idle := func(want bool) {
		t.Helper()
		for end := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			if s, err := ReadRuntimeStatus(status); err == nil && (s.Idle != "") == want {
				return
			}
			if time.Now().After(end) {
				t.Fatalf("the status file did not come to say idle %v", want)
			}
		}
	}
	idle(true)
	select {
	case <-checks:
		t.Fatal("a check ran while the owner was not known")
	case <-time.After(1500 * time.Millisecond):
	}
	if err := os.WriteFile(other, readable, 0o644); err != nil {
		t.Fatal(err)
	}
	idle(false)
	select {
	case <-checks:
	case <-time.After(5 * time.Second):
		t.Fatal("no check ran once the owner was known")
	}
}

func TestAccountFolderElsewhere(t *testing.T) {
	account := t.TempDir()
	for _, tt := range []struct{ name, account, home, want string }{
		{"the account's home", account, account, ""},
		{"another home", account, t.TempDir(), filepath.Join(account, ".local", "share", "bay")},
		{"no home", account, "", ""},
		{"an account that is not known", "", t.TempDir(), ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			old := accountHome
			accountHome = func() string { return tt.account }
			t.Cleanup(func() { accountHome = old })
			t.Setenv("HOME", tt.home)
			if got := AccountFolderElsewhere(); got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}
