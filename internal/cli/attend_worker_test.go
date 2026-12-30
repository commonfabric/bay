package cli

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/docket"
)

func TestAttendReportsTheItemsOfOneAreaAndTellsItOnce(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.Local)
	at := func(hours int) time.Time { return now.Add(-time.Duration(hours) * time.Hour) }
	items := []docket.Unattended{
		{Item: "a-late", Area: "docket", Since: at(6)},
		{Item: "b-oldest", Area: "loom", Since: at(30)},
		{Item: "c-late", Area: "loom", Since: at(5)},
		{Item: "d-recent", Area: "loom", Since: at(3)},
		{Item: "e-told", Area: "loom", Since: at(90), Told: true},
	}
	find := func(time.Time) ([]docket.Unattended, error) { return items, nil }
	var ran []string
	fail := ""
	run := func(_ time.Duration, args ...string) (string, error) {
		line := strings.Join(args[:min(len(args), 3)], " ")
		ran = append(ran, line)
		if fail != "" && strings.HasPrefix(line, fail) {
			return "refused", errors.New("exit status 2")
		}
		return "", nil
	}
	check := func(what string, wantErr bool, want ...string) {
		t.Helper()
		ran = nil
		if err := attend(now, find, run); (err != nil) != wantErr {
			t.Errorf("%s: error %v", what, err)
		}
		if !slices.Equal(ran, want) {
			t.Errorf("%s: ran %q, want %q", what, ran, want)
		}
	}
	check("two areas", false, "end-holds", "report b-oldest --unattended", "report c-late --unattended", "tell-area loom")
	fail = "report b-oldest"
	check("one report fails", true, "end-holds", "report b-oldest --unattended", "report c-late --unattended", "tell-area loom")
	fail = "report"
	check("every report fails", true, "end-holds", "report b-oldest --unattended", "report c-late --unattended")
	fail = "end-holds"
	items = items[3:]
	check("nothing is due", true, "end-holds")
	fail = ""
	find = func(time.Time) ([]docket.Unattended, error) { return nil, errors.New("no record") }
	check("the facts cannot be read", true, "end-holds")
}

func TestUnattendedTextSaysSinceWhen(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.Local)
	got := unattendedText(docket.Unattended{Since: now.Add(-16 * time.Hour)}, now)
	if !strings.HasPrefix(got, "Nobody has moved this item for 16h, since 2026-12-29 20:00: ") || strings.ContainsAny(got, "\n") {
		t.Errorf("%q", got)
	}
}
