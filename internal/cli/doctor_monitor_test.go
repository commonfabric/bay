package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/manifest/manifesttest"
	"github.com/commonfabric/bay/internal/monitor"
	"github.com/commonfabric/bay/internal/panes"
	"github.com/commonfabric/bay/internal/tmux"
)

// monitorOnOthersServer returns a monitor of an empty data folder, and the
// folder, on a mock tmux server that has a dock of the folder other.
func monitorOnOthersServer(t *testing.T) (mon *monitor.Monitor, dir, other string) {
	t.Helper()
	home := t.TempDir()
	dir, other = t.TempDir(), filepath.Join(home, ".local", "share", "bay")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	mf := manifest.New()
	mf.Docks = []manifest.Dock{{Name: "work", SessionID: "one"}}
	if err := manifesttest.Save(filepath.Join(other, "manifest.json"), mf); err != nil {
		t.Fatal(err)
	}
	mock := tmux.NewMock()
	mock.ServerEnv = map[string]string{"HOME": home}
	if err := mock.NewSession("work"); err != nil {
		t.Fatal(err)
	}
	if err := mock.SetSessionOption("work", tmux.SessionIDOption, "one"); err != nil {
		t.Fatal(err)
	}
	mon = monitor.New(panes.Tmux(mock), filepath.Join(dir, "manifest.json"), "", filepath.Join(dir, "monitor.pid"), 1)
	mon.SetRuntimeStatus(filepath.Join(dir, "monitor-status.json"), cliVersion)
	return mon, dir, other
}

func TestCheckMonitor_OnTheServerOfOtherData(t *testing.T) {
	mon, _, other := monitorOnOthersServer(t)
	var out strings.Builder
	if checkMonitor(&out, mon) {
		t.Error("doctor is content")
	}
	if got := out.String(); !strings.HasPrefix(got, "[WARN] monitor not running, and bay does not start it") || !strings.Contains(got, other) {
		t.Errorf("doctor said: %s", got)
	}
}

func TestCheckMonitor_AMonitorThatChecksNothing(t *testing.T) {
	mon, dir, _ := monitorOnOthersServer(t)
	if err := mon.Lock(0); err != nil {
		t.Fatal(err)
	}
	if err := monitor.WritePIDFile(filepath.Join(dir, "monitor.pid"), os.Getpid()); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	identity, err := monitor.CurrentBinaryIdentity(exe)
	if err != nil {
		t.Fatal(err)
	}
	for _, idle := range []string{"", "no answer"} {
		if err := monitor.WriteRuntimeStatusAtomic(filepath.Join(dir, "monitor-status.json"), monitor.RuntimeStatus{
			Schema: 1, PID: os.Getpid(), Version: cliVersion, StartedAt: time.Now(), LastSeenAt: time.Now(),
			Idle: idle, BinaryIdentity: identity,
		}); err != nil {
			t.Fatal(err)
		}
		var out strings.Builder
		if ok := checkMonitor(&out, mon); ok != (idle == "") {
			t.Errorf("idle %q: doctor = %v, and said: %s", idle, ok, out.String())
		}
		if got := strings.Contains(out.String(), "it checks nothing"); got != (idle != "") {
			t.Errorf("idle %q: doctor said: %s", idle, out.String())
		}
		assessment, err := mon.StatusAssessment(cliVersion)
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(formatMonitorStatusVerbose(assessment), "checks nothing: no answer"); got != (idle != "") {
			t.Errorf("idle %q: verbose status:\n%s", idle, formatMonitorStatusVerbose(assessment))
		}
	}
}
