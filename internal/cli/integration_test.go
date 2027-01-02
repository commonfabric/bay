//go:build integration

// This test shows status pages in a real tmux. Nothing it runs can reach the
// user's tmux, bay or docket: the first tmux and docket on PATH are scripts,
// of which tmux adds a socket in the test's own folder to every command; and
// HOME and the folders bay and docket use are in that folder. The pages are
// this test program, which init turns into one, so no monitor starts.

package cli

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func init() {
	if name := os.Getenv("BAY_TEST_PAGE"); name != "" {
		if err := runStatus(name, false, time.Time{}); err != nil {
			fmt.Println(err)
			os.Exit(1)
		}
		os.Exit(0)
	}
}

// TestIntegration_AReplacedPageFinishesTelling replaces a page while the
// docket follows of its tell runs. The command finishes, and the next page
// shows what came of the tell, once.
func TestIntegration_AReplacedPageFinishesTelling(t *testing.T) {
	program, err := exec.LookPath("tmux")
	if err != nil {
		t.Skip("no tmux")
	}
	// A socket's path must be short, so the folder is not t.TempDir().
	dir, err := os.MkdirTemp("/tmp", "baypg-")
	if err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(dir, "s")
	t.Cleanup(func() {
		_ = exec.Command(program, "-S", socket, "kill-server").Run()
		_ = os.RemoveAll(dir)
	})
	write := func(name, text string) {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	has := func(name string) func() bool {
		return func() bool {
			_, err := os.Stat(filepath.Join(dir, name))
			return err == nil
		}
	}
	write("bin/tmux", fmt.Sprintf("#!/bin/sh\nexec %s -f /dev/null -S %s \"$@\"\n", program, socket))
	// follows runs until the file go exists, and says that nobody follows.
	write("bin/docket", "#!/bin/sh\n[ \"$1\" = follows ] || exit 0\ncd "+dir+"\necho > began\n"+
		"n=0; while [ ! -e go ] && [ $n -lt 80 ]; do sleep 0.1; n=$((n+1)); done\necho > ended\necho '[]'\n")
	write("docket/items/restart/item.json", `{"name":"restart","title":"Restart","kind":"goal","status":"open","level":"front",`+
		`"created":"2026-12-01T10:00:00","questions":[{"id":"q1","kind":"question","text":"one","bay":"lab/b1","added":"2026-12-01T10:00:00"}]}`)
	for k, v := range map[string]string{
		"PATH": filepath.Join(dir, "bin") + ":" + os.Getenv("PATH"), "HOME": filepath.Join(dir, "home"), "SHELL": "/bin/sh", "ENV": "",
		"TMUX": "", "TMUX_PANE": "", "TMUX_TMPDIR": dir, "XDG_DATA_HOME": filepath.Join(dir, "data"),
		"XDG_CONFIG_HOME": filepath.Join(dir, "config"), "DOCKET_STATE": filepath.Join(dir, "docket"),
	} {
		t.Setenv(k, v)
	}
	tmux := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("tmux", args...).CombinedOutput()
		if err != nil {
			t.Fatalf("tmux %v: %v\n%s", args, err, out)
		}
		return string(out)
	}
	screen := func() string { return tmux("capture-pane", "-p", "-t", "t:page") }
	wait := func(what string, ok func() bool) {
		t.Helper()
		for end := time.Now().Add(20 * time.Second); !ok(); time.Sleep(50 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("%s did not happen; the page shows:\n%s", what, screen())
			}
		}
	}
	shows := func(text string) func() bool { return func() bool { return strings.Contains(screen(), text) } }
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// The shell stays above the page. When tmux closes the terminal the
	// shell ends, and the terminal's foreground group then gets SIGHUP.
	page := "BAY_TEST_PAGE=restart " + shellQuote(self) + "; true"
	tmux("new-session", "-d", "-s", "t", "-n", "page", "-x", "160", "-y", "30", page)
	if got := strings.TrimSpace(tmux("display-message", "-p", "#{socket_path}")); filepath.Base(filepath.Dir(got)) != filepath.Base(dir) {
		t.Fatalf("tmux answers from %s", got)
	}
	wait("the page", shows("answer"))
	tmux("send-keys", "-t", "t:page", "a", "y", "Enter")
	wait("docket follows", has("began"))
	tmux("respawn-window", "-k", "-t", "t:page", page)
	wait("the next page", shows("answer"))
	write("go", "")
	wait("the end of docket follows", has("ended"))
	const outcome = "no session in lab/b1 was told"
	wait("the outcome", shows(outcome))
	tmux("respawn-window", "-k", "-t", "t:page", page)
	wait("the third page", shows("answer"))
	if shows(outcome)() {
		t.Errorf("the outcome is shown again:\n%s", screen())
	}
}
