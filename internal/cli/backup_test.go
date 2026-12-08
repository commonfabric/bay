package cli

import (
	"bytes"
	"context"
	"errors"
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
