package cli

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/docket"
)

func TestOneSummaryIsAskedForInARun(t *testing.T) {
	full := errors.New("no room")
	for _, c := range []struct {
		name    string
		live    []string
		liveErr string
		room    error
		dueErr  error
		askErr  error
		want    []string
		started []string
		wantErr string
	}{
		{name: "the first is started", want: []string{"low"}, started: []string{"low"}},
		{name: "a running session is told", live: []string{"low"}, room: full, want: []string{"low"}},
		{name: "no room: the next running one is told", live: []string{"high"}, room: full, want: []string{"high"}, wantErr: "no room"},
		{name: "no room and none runs", room: full, wantErr: "no room"},
		{name: "a session that cannot be looked up is passed over", liveErr: "low", want: []string{"mid"}, started: []string{"mid"}, wantErr: "lookup"},
		{name: "a message that is not given ends the run", askErr: full, want: []string{"low"}, started: []string{"low"}, wantErr: "the summary of low"},
		{name: "one area's facts cannot be read: the others go on", dueErr: errors.New("unreadable"), want: []string{"low"}, started: []string{"low"}, wantErr: "unreadable"},
	} {
		var got, started []string
		err := summarizer{
			due: func() ([]docket.SummaryDue, error) {
				return []docket.SummaryDue{{Area: "low", Why: "x closed"}, {Area: "mid"}, {Area: "high"}}, c.dueErr
			},
			live: func(area string) (bool, error) {
				if area == c.liveErr {
					return false, errors.New("lookup failed")
				}
				return slices.Contains(c.live, area), nil
			},
			room:    func() error { return c.room },
			started: func(area string) error { started = append(started, area); return nil },
			ask: func(area, text string) error {
				got = append(got, area)
				if !strings.Contains(text, "docket summary "+area) {
					t.Errorf("%s: the message is %q", c.name, text)
				}
				return c.askErr
			},
		}.run()
		if (err != nil) != (c.wantErr != "") || err != nil && !strings.Contains(err.Error(), c.wantErr) {
			t.Errorf("%s: error %v, want one with %q", c.name, err, c.wantErr)
		}
		if !slices.Equal(got, c.want) || !slices.Equal(started, c.started) {
			t.Errorf("%s: asked %q, started %q; want %q, %q", c.name, got, started, c.want, c.started)
		}
	}
}

func TestTheLogOfMessagesSaysWhenASummaryWasAskedFor(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	if at := summaryAsked("works"); !at.IsZero() {
		t.Errorf("nothing was asked: %v", at)
	}
	for _, st := range []tellStatus{
		{ID: summaryTellPrefix + "a", Area: "works", At: 1000},
		{ID: summaryTellPrefix + "b", Area: "works", At: 2000, Done: true, Note: "not told"},
		{ID: "c", Area: "works", At: 3000, Done: true, OK: true},
	} {
		if err := writeTellStatus(st); err != nil {
			t.Fatal(err)
		}
	}
	if at := summaryAsked("works"); !at.Equal(time.Unix(2000, 0)) {
		t.Errorf("asked at %v", at)
	}
	if err := checkMessage(summaryText("works", "roof asks q1; leak closed", false)); err != nil {
		t.Error(err)
	}
}

func TestUTellsNoSessionFromACopyOfTheData(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_DATA_HOME", dir)
	t.Setenv("DOCKET_STATE", dir)
	if r := askSummary("works"); r.OK || !strings.Contains(r.Note, "a copy of your data") {
		t.Errorf("%+v", r)
	}
	if got := readTellLog("works"); len(got) > 0 {
		t.Errorf("a message was logged: %+v", got)
	}
}
