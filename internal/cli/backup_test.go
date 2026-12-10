package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/backup"
	"github.com/commonfabric/bay/internal/config"
)

func TestCheckBackup(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	on := config.BackupConfig{Repository: "/repo"}
	cases := []struct {
		name   string
		cfg    config.BackupConfig
		status *backup.Status
		ok     bool
		want   string
	}{
		{"not configured", config.BackupConfig{}, nil, true, ""},
		{"never made", on, nil, false, "no copy has been made yet"},
		{"failed", on, &backup.Status{LastSuccess: now.Add(-time.Hour), LastError: "restic backup: boom"}, false, "the last copy failed: restic backup: boom"},
		{"old", on, &backup.Status{LastSuccess: now.Add(-4 * time.Hour)}, false, "the last copy is 4h0m0s old"},
		{"warnings", on, &backup.Status{LastSuccess: now.Add(-20 * time.Minute), Warnings: []string{"not copied: x"}}, false, "has warnings, such as: not copied: x"},
		{"recent", on, &backup.Status{LastSuccess: now.Add(-20 * time.Minute)}, true, "[OK] backup: last copy 20m0s ago"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			if c.status != nil {
				if err := backup.WriteStatus(dir, *c.status); err != nil {
					t.Fatal(err)
				}
			}
			var out bytes.Buffer
			if ok := checkBackup(&out, c.cfg, dir, now); ok != c.ok {
				t.Errorf("ok = %v, want %v (%s)", ok, c.ok, out.String())
			}
			if !strings.Contains(out.String(), c.want) {
				t.Errorf("output %q, want it to contain %q", out.String(), c.want)
			}
		})
	}
}

func TestGate(t *testing.T) {
	ctx := context.Background()
	if err := gate(ctx, nil); err != nil {
		t.Errorf("no gate: %v, want nil", err)
	}
	if err := gate(ctx, []string{"true"}); err != nil {
		t.Errorf("gate exits 0: %v, want nil", err)
	}
	if err := gate(ctx, []string{"sh", "-c", "exit 75"}); !errors.Is(err, errHeld) {
		t.Errorf("gate exits 75: %v, want errHeld", err)
	}
	if err := gate(ctx, []string{"/no/such/gate"}); err == nil || errors.Is(err, errHeld) {
		t.Errorf("missing gate: %v, want an error other than errHeld", err)
	}
}

func TestRaiseBackupAlertRaisesAgainAfterAClearByHand(t *testing.T) {
	open := map[string]bool{}
	var raised []string
	docketRun = func(args ...string) (string, error) {
		switch args[0] {
		case "alert":
			id := fmt.Sprintf("a%d", len(raised)+1)
			raised = append(raised, args[1])
			open[id] = true
			return id, nil
		case "ids":
			var lines []string
			for id := range open {
				lines = append(lines, id+": text")
			}
			return strings.Join(lines, "\n"), nil
		}
		return "", nil
	}
	alertsOn = func() bool { return true }
	t.Cleanup(func() { docketRun, alertsOn = runDocket, usesOwnState })

	id := raiseBackupAlert("", "failed")
	if id != "a1" {
		t.Fatalf("first failure raised %q, want a1", id)
	}
	if again := raiseBackupAlert(id, "failed"); again != "a1" || len(raised) != 1 {
		t.Fatalf("second failure with a1 open: %q, %d alerts raised; want a1 and one alert", again, len(raised))
	}
	delete(open, "a1") // Cleared by hand.
	if again := raiseBackupAlert(id, "failed"); again != "a2" || len(raised) != 2 {
		t.Fatalf("failure after a1 was cleared: %q, %d alerts raised; want a new alert a2", again, len(raised))
	}
}

func TestHeldTooLong(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	hour := time.Hour
	cases := []struct {
		name string
		st   backup.Status
		want bool
	}{
		{"not held", backup.Status{LastSuccess: now.Add(-10 * hour)}, false},
		{"held briefly after a recent copy", backup.Status{LastSuccess: now.Add(-2 * hour), HeldSince: now.Add(-time.Hour)}, false},
		{"held, last copy four hours ago", backup.Status{LastSuccess: now.Add(-4 * hour), HeldSince: now.Add(-3 * hour)}, true},
		{"held four hours, never copied", backup.Status{HeldSince: now.Add(-4 * hour)}, true},
		{"held one hour, never copied", backup.Status{HeldSince: now.Add(-hour)}, false},
	}
	for _, c := range cases {
		if got := heldTooLong(c.st, hour, now); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

func TestRecordHeldRaisesAnAlertOnceCopiesAreOverdue(t *testing.T) {
	var alerts []string
	docketRun = func(args ...string) (string, error) {
		if args[0] == "alert" {
			alerts = append(alerts, args[1])
			return "a1", nil
		}
		return "a1: text", nil
	}
	alertsOn = func() bool { return true }
	t.Cleanup(func() { docketRun, alertsOn = runDocket, usesOwnState })

	dir := t.TempDir()
	cfg := config.BackupConfig{Repository: "/repo"}
	start := time.Date(2026, 12, 9, 8, 0, 0, 0, time.UTC)
	if err := backup.WriteStatus(dir, backup.Status{LastSuccess: start}); err != nil {
		t.Fatal(err)
	}
	for _, at := range []time.Duration{time.Hour, 2 * time.Hour} {
		if err := recordHeld(dir, cfg, start.Add(at)); err != nil {
			t.Fatal(err)
		}
	}
	if len(alerts) != 0 {
		t.Fatalf("alerts after two hours held: %v, want none", alerts)
	}
	if err := recordHeld(dir, cfg, start.Add(3*time.Hour+time.Minute)); err != nil {
		t.Fatal(err)
	}
	st, err := backup.ReadStatus(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(alerts) != 1 || st.AlertID != "a1" || !st.HeldSince.Equal(start.Add(time.Hour)) {
		t.Fatalf("alerts %v, status %+v; want one alert recorded, held since the first hold", alerts, st)
	}
	var out bytes.Buffer
	checkBackup(&out, cfg, dir, start.Add(3*time.Hour+time.Minute))
	if !strings.Contains(out.String(), "the gate command has held copies since") {
		t.Errorf("doctor: %q, want it to say the gate held copies", out.String())
	}
}
