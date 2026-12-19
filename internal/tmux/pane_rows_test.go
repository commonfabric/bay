package tmux

import "testing"

func TestParsePaneRows(t *testing.T) {
	out := "loom\t@1\tb1 agent\tc6f2,80x24,0,0,1\t%1\t100\t0\tid-1\t/w/b1\n" +
		"loom\t@1\tb1 agent\tc6f2,80x24,0,0,1\t%2\t101\t1\t\t/w/a folder\twith a tab\n"
	rows, err := parsePaneRows(out)
	if err != nil {
		t.Fatal(err)
	}
	want := []PaneRow{
		{Session: "loom", WindowID: "@1", WindowName: "b1 agent", Layout: "c6f2,80x24,0,0,1", PaneID: "%1", PID: 100, SessionID: "id-1", Folder: "/w/b1"},
		{Session: "loom", WindowID: "@1", WindowName: "b1 agent", Layout: "c6f2,80x24,0,0,1", PaneID: "%2", PID: 101, Dead: true, Folder: "/w/a folder\twith a tab"},
	}
	if len(rows) != len(want) {
		t.Fatalf("rows: %+v", rows)
	}
	for i := range want {
		if rows[i] != want[i] {
			t.Errorf("row %d:\n got %+v\nwant %+v", i, rows[i], want[i])
		}
	}
}

func TestParsePaneRows_Unexpected(t *testing.T) {
	for _, out := range []string{"loom\t@1\t%1", "loom\t@1\tw\tL\t%1\t1\t0\t/w", "loom\t@1\tw\tL\tnot-a-pane\t1\t0\t\t/w", "loom\t@1\tw\tL\t%1\tpid\t0\t\t/w"} {
		if _, err := parsePaneRows(out); err == nil {
			t.Errorf("%q: want an error", out)
		}
	}
}

func TestMockListPaneRows(t *testing.T) {
	m := NewMock()
	if _, err := m.ListPaneRows(); err == nil {
		t.Error("a mock with no session: want an error")
	}
	if err := m.NewSession("s"); err != nil {
		t.Fatal(err)
	}
	win, err := m.NewWindow("s", "w", "/w")
	if err != nil {
		t.Fatal(err)
	}
	rows, err := m.ListPaneRows()
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, r := range rows {
		if r.WindowID == win {
			found = true
			if r.Session != "s" || r.WindowName != "w" || r.Folder != "/w" {
				t.Errorf("row: %+v", r)
			}
		}
	}
	if !found {
		t.Errorf("no row for window %s: %+v", win, rows)
	}
}
