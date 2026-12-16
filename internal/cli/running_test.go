package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/running"
)

func TestCheckRunning(t *testing.T) {
	home, data := t.TempDir(), t.TempDir()
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	write := func(path, s string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	check := func() (string, bool) {
		var b strings.Builder
		ok := checkRunning(&b, running.RealSystem{}, home, data, now)
		return b.String(), ok
	}

	write(filepath.Join(home, ".claude", "sessions", "1.json"), `{"pid":1,"sessionId":"a"}`)
	write(filepath.Join(home, ".claude2", "sessions", "2.json"), `{"pid":2,"sessionId":"b"}`)
	if out, ok := check(); !ok || !strings.Contains(out, "[OK] running: Claude's per-process files can be read (2)") || !strings.Contains(out, "[INFO] running: no list") {
		t.Errorf("readable files, no list: ok=%v\n%s", ok, out)
	}

	if _, err := running.Save(data, &running.List{Version: running.Version, Made: now.Add(-20 * time.Minute).Format(time.RFC3339)}, running.Keep); err != nil {
		t.Fatal(err)
	}
	if out, ok := check(); ok || !strings.Contains(out, "[WARN] running: the newest list of what runs in each pane is 20m0s old") {
		t.Errorf("an old list: ok=%v\n%s", ok, out)
	}

	if _, err := running.Save(data, &running.List{Version: running.Version, Made: now.Add(-2 * time.Minute).Format(time.RFC3339)}, running.Keep); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(home, ".claude2", "sessions", "3.json"), `{"pid":3}`)
	out, ok := check()
	if ok || !strings.Contains(out, "[WARN] running: 1 of 3 of Claude's per-process files cannot be read") || !strings.Contains(out, "[OK] running: list of what runs saved 2m0s ago") {
		t.Errorf("an unreadable file, a new list: ok=%v\n%s", ok, out)
	}
}
