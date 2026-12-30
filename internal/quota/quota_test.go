package quota

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

var now = time.Date(2026, 12, 13, 0, 45, 0, 0, time.UTC)

func TestParseStatusLine(t *testing.T) {
	in := `{"model":{},"rate_limits":{"seven_day":{"used_percentage":23,"resets_at":1797588000}}}`
	r, err := ParseStatusLine([]byte(in), "/l", now)
	if err != nil {
		t.Fatal(err)
	}
	if r.UsedPercent != 23 || r.ResetsAt.Unix() != 1797588000 || r.Login != "/l" || r.Source != "statusline" || !r.ReadAt.Equal(now) {
		t.Errorf("reading = %+v", r)
	}
	if _, err := ParseStatusLine([]byte(`{"model":{}}`), "/l", now); !errors.Is(err, ErrNoReading) {
		t.Errorf("no rate_limits: err = %v, want ErrNoReading", err)
	}
}

func TestParseRequestOutput(t *testing.T) {
	out := `{"type":"system","subtype":"init"}
{"type":"rate_limit_event","rate_limit_info":{"status":"allowed_warning","unifiedWindows":{"seven_day":{"utilization":0.77,"resetsAt":1797195600}}}}
{"type":"result"}
`
	r, err := ParseRequestOutput([]byte(out), "/l", now)
	if err != nil {
		t.Fatal(err)
	}
	if r.UsedPercent != 77 || r.ResetsAt.Unix() != 1797195600 || r.Source != "request" {
		t.Errorf("reading = %+v", r)
	}
	rejected := `{"type":"rate_limit_event","rate_limit_info":{"status":"rejected","unifiedWindows":{"seven_day":{"utilization":0.98,"resetsAt":1797195600}}}}`
	if r, _ := ParseRequestOutput([]byte(rejected), "/l", now); r.UsedPercent != 100 {
		t.Errorf("rejected: used = %v, want 100", r.UsedPercent)
	}
	if _, err := ParseRequestOutput([]byte(`{"type":"result"}`), "/l", now); !errors.Is(err, ErrNoReading) {
		t.Errorf("no event: err = %v", err)
	}
}

func TestStoreSaveLoad(t *testing.T) {
	s := Store{Path: filepath.Join(t.TempDir(), "quota.json")}
	a := Reading{Program: "claude", Login: "/a", UsedPercent: 10, ResetsAt: now.Add(time.Hour), ReadAt: now}
	if err := s.Save(a); err != nil {
		t.Fatal(err)
	}
	if err := s.Save(Reading{Program: "claude", Login: "/b", UsedPercent: 50, ReadAt: now}); err != nil {
		t.Fatal(err)
	}
	// The same figures within a minute are not written again.
	same := a
	same.ReadAt = now.Add(30 * time.Second)
	if err := s.Save(same); err != nil {
		t.Fatal(err)
	}
	all, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 || !all["/a"].ReadAt.Equal(now) || all["/b"].UsedPercent != 50 {
		t.Errorf("loaded %+v", all)
	}
	later := a
	later.ReadAt = now.Add(2 * time.Minute)
	_ = s.Save(later)
	if all, _ := s.Load(); !all["/a"].ReadAt.Equal(later.ReadAt) {
		t.Errorf("a reading a minute later was not saved: %+v", all["/a"])
	}
}

func TestReadingAfterReset(t *testing.T) {
	r := Reading{UsedPercent: 80, ResetsAt: now.Add(-time.Hour)}
	if r.UsedAt(now) != 0 {
		t.Errorf("used after reset = %v, want 0", r.UsedAt(now))
	}
	if want := now.Add(-time.Hour + 7*24*time.Hour); !r.NextReset(now).Equal(want) {
		t.Errorf("next reset = %v, want %v", r.NextReset(now), want)
	}
}

func chooser(t *testing.T, stored []Reading, request func(context.Context, Candidate) (Reading, error)) Chooser {
	t.Helper()
	s := Store{Path: filepath.Join(t.TempDir(), "quota.json")}
	for _, r := range stored {
		if err := s.Save(r); err != nil {
			t.Fatal(err)
		}
	}
	return Chooser{Store: s, Request: request, Now: func() time.Time { return now }}
}

var mainAndSecond = []Candidate{{Account: "", Login: "/main"}, {Account: "second", Login: "/second"}}

func TestChoose(t *testing.T) {
	soon, late := now.Add(12*time.Hour), now.Add(4*24*time.Hour)
	cases := []struct {
		name         string
		main, second float64
		mainReset    time.Time
		secondReset  time.Time
		want         string
	}{
		{"soonest reset under 90%", 23, 77, late, soon, "/second"},
		{"soonest reset is nearly full", 23, 95, late, soon, "/main"},
		{"all nearly full: least used", 99, 92, late, soon, "/second"},
		{"same reset: least used", 40, 30, soon, soon, "/second"},
		{"reset passed counts as empty", 100, 50, now.Add(-time.Minute), soon, "/second"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ch := chooser(t, []Reading{
				{Login: "/main", UsedPercent: c.main, ResetsAt: c.mainReset, ReadAt: now},
				{Login: "/second", UsedPercent: c.second, ResetsAt: c.secondReset, ReadAt: now},
			}, nil)
			got, ok := ch.Choose(context.Background(), mainAndSecond)
			if !ok || got.Login != c.want {
				t.Errorf("chose %q (ok=%v), want %q", got.Login, ok, c.want)
			}
		})
	}
}

// A login whose reading is missing or more than an hour old is asked, and
// the answer is stored; a login that cannot be asked is not chosen.
func TestChooseRequestsStaleReadings(t *testing.T) {
	var asked []string
	var mu sync.Mutex
	ch := chooser(t, []Reading{
		{Login: "/main", UsedPercent: 10, ResetsAt: now.Add(24 * time.Hour), ReadAt: now.Add(-2 * time.Hour)},
	}, func(_ context.Context, cand Candidate) (Reading, error) {
		login := cand.Login
		mu.Lock()
		asked = append(asked, login)
		mu.Unlock()
		if login == "/main" {
			return Reading{Login: login, UsedPercent: 100, ResetsAt: now.Add(24 * time.Hour), ReadAt: now}, nil
		}
		return Reading{}, errors.New("signed out")
	})
	got, ok := ch.Choose(context.Background(), mainAndSecond)
	if len(asked) != 2 {
		t.Errorf("asked %v, want both logins", asked)
	}
	if !ok || got.Login != "/main" || got.Reading.UsedPercent != 100 {
		t.Errorf("chose %+v (ok=%v), want /main at 100%%", got, ok)
	}
	if got.Problems["/second"] == nil {
		t.Errorf("no problem recorded for /second: %+v", got.Problems)
	}
	if all, _ := ch.Store.Load(); all["/main"].UsedPercent != 100 {
		t.Errorf("the new reading was not stored: %+v", all)
	}
}

func TestChooseNoReadings(t *testing.T) {
	if _, ok := chooser(t, nil, nil).Choose(context.Background(), mainAndSecond); ok {
		t.Error("chose a login with no readings")
	}
}

func TestLoginEnv(t *testing.T) {
	env := loginEnv([]string{"A=1", "CLAUDE_CONFIG_DIR=/x"}, "/home/.claude", "/home/.claude")
	if strings.Join(env, " ") != "A=1" {
		t.Errorf("default login env = %v", env)
	}
	env = loginEnv([]string{"A=1"}, "/home/.claude2", "/home/.claude")
	if strings.Join(env, " ") != "A=1 CLAUDE_CONFIG_DIR=/home/.claude2" {
		t.Errorf("other login env = %v", env)
	}
}

func TestSharedMemory(t *testing.T) {
	root := t.TempDir()
	main, login, cwd := filepath.Join(root, "main"), filepath.Join(root, ".claude2"), filepath.Join(root, "proj")
	if err := os.MkdirAll(cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	name := nonAlnum.ReplaceAllString(cwd, "-")
	target := filepath.Join(main, "projects", name, "memory")
	own := filepath.Join(login, "projects", name, "memory")
	write := func(dir, file, text string) {
		t.Helper()
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, file), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(target, "MEMORY.md", "- [A](a.md) — a\n- [B](b.md) — b\n")
	write(target, "a.md", "a")
	write(target, "b.md", "b main")
	write(own, "MEMORY.md", "- [A](a.md) — a\n- [B](b.md) — b\n- [C](c.md) — c\n")
	write(own, "a.md", "a")
	write(own, "b.md", "b second")
	write(own, "c.md", "c")

	got, err := SharedMemory(login, main, cwd)
	if err != nil {
		t.Fatal(err)
	}
	if got != target {
		t.Errorf("memory folder = %s, want %s", got, target)
	}
	if _, err := os.Lstat(own); !os.IsNotExist(err) {
		t.Errorf("the login's own memory folder is still there: %v", err)
	}
	read := func(file string) string {
		data, _ := os.ReadFile(filepath.Join(target, file))
		return string(data)
	}
	if read("b.md") != "b main" || read("b-claude2.md") != "b second" || read("c.md") != "c" {
		t.Errorf("merged files: b=%q b-claude2=%q c=%q", read("b.md"), read("b-claude2.md"), read("c.md"))
	}
	want := "- [A](a.md) — a\n- [B](b.md) — b\n- [B](b-claude2.md) — b\n- [C](c.md) — c\n"
	if read("MEMORY.md") != want {
		t.Errorf("index =\n%s\nwant\n%s", read("MEMORY.md"), want)
	}

	// A second start changes nothing, and the default login uses its own.
	if got, err := SharedMemory(login, main, cwd); err != nil || got != target {
		t.Errorf("second call = %q, %v", got, err)
	}
	if got, _ := SharedMemory(main, main, cwd); got != "" {
		t.Errorf("default login = %q, want \"\"", got)
	}
}

// Every worktree of a repository uses the memories of its main checkout.
func TestMemoryProjectWorktree(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo, wt := filepath.Join(root, "repo"), filepath.Join(root, "wt")
	for _, args := range [][]string{
		{"init", "-q", repo},
		{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "--allow-empty", "-m", "x"},
		{"-C", repo, "worktree", "add", "-q", wt},
	} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	if got := memoryProject(wt); got != repo {
		t.Errorf("memoryProject(worktree) = %s, want %s", got, repo)
	}
	if got := memoryProject(root); got != root {
		t.Errorf("memoryProject(no repository) = %s, want %s", got, root)
	}
}

// A reading from a session idle since an earlier, lower figure does not
// replace a newer one, whatever its date.
func TestSaveKeepsNewerReading(t *testing.T) {
	s := Store{Path: filepath.Join(t.TempDir(), "quota.json")}
	reset := now.Add(48 * time.Hour)
	full := Reading{Login: "/a", UsedPercent: 100, ResetsAt: reset, ReadAt: now, Source: "request"}
	if err := s.Save(full); err != nil {
		t.Fatal(err)
	}
	for _, stale := range []Reading{
		{Login: "/a", UsedPercent: 79, ResetsAt: reset, ReadAt: now.Add(time.Hour), Source: "statusline"},
		{Login: "/a", UsedPercent: 5, ResetsAt: reset.Add(-7 * 24 * time.Hour), ReadAt: now.Add(time.Hour), Source: "statusline"},
	} {
		if err := s.Save(stale); err != nil {
			t.Fatal(err)
		}
		if all, _ := s.Load(); all["/a"].UsedPercent != 100 {
			t.Errorf("stale reading %+v replaced the newer one: %+v", stale, all["/a"])
		}
	}
	next := Reading{Login: "/a", UsedPercent: 3, ResetsAt: reset.Add(7 * 24 * time.Hour), ReadAt: now.Add(time.Hour), Source: "statusline"}
	if err := s.Save(next); err != nil {
		t.Fatal(err)
	}
	if all, _ := s.Load(); all["/a"].UsedPercent != 3 {
		t.Errorf("a reading for the next window was not saved: %+v", all["/a"])
	}
	// A fresh non-statusline reading (such as agy-usage switching to an active
	// 5-hour limit with an earlier reset time) replaces the stored reading.
	short := Reading{Program: "antigravity", Login: "/agy", UsedPercent: 35, ResetsAt: reset, ReadAt: now, Source: "agy-usage"}
	if err := s.Save(short); err != nil {
		t.Fatal(err)
	}
	binding := Reading{Program: "antigravity", Login: "/agy", UsedPercent: 95, ResetsAt: now.Add(2 * time.Hour), ReadAt: now.Add(time.Minute), Source: "agy-usage"}
	if err := s.Save(binding); err != nil {
		t.Fatal(err)
	}
	if all, _ := s.Load(); all["/agy"].UsedPercent != 95 {
		t.Errorf("fresh 5-hour agy-usage reading was not saved: %+v", all["/agy"])
	}
}

// A status line reading is dated by the session's last message.
func TestParseStatusLineDatedByTranscript(t *testing.T) {
	tr := filepath.Join(t.TempDir(), "t.jsonl")
	if err := os.WriteFile(tr, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	last := now.Add(-3 * time.Hour)
	if err := os.Chtimes(tr, last, last); err != nil {
		t.Fatal(err)
	}
	in := `{"transcript_path":"` + tr + `","rate_limits":{"seven_day":{"used_percentage":79,"resets_at":1797588000}}}`
	r, err := ParseStatusLine([]byte(in), "/l", now)
	if err != nil {
		t.Fatal(err)
	}
	if !r.ReadAt.Equal(last) {
		t.Errorf("read at %v, want the transcript's %v", r.ReadAt, last)
	}
}

func TestReadCodex(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "sessions", "2026", "12", "10")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	oldPath := filepath.Join(dir, "rollout-old.jsonl")
	newPath := filepath.Join(dir, "rollout-new.jsonl")
	emptyPath := filepath.Join(dir, "rollout-empty.jsonl")
	resets := now.Add(48 * time.Hour).Unix()
	lineTS := now.Add(-6 * time.Hour).UTC().Format(time.RFC3339)
	oldLine := `{"timestamp":"` + now.Add(-12*time.Hour).UTC().Format(time.RFC3339) + `","type":"event_msg","payload":{"rate_limits":{"primary":{"used_percent":12,"window_minutes":10080,"resets_at":` + itoa64(resets) + `}}}}`
	newLine := `{"timestamp":"` + lineTS + `","type":"event_msg","payload":{"rate_limits":{"primary":{"used_percent":45,"window_minutes":10080,"resets_at":` + itoa64(resets) + `}}}}`
	if err := os.WriteFile(oldPath, []byte(oldLine+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(newPath, []byte(newLine+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(emptyPath, []byte(`{"type":"session_meta"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Make emptyPath newest, newPath second, oldPath oldest so ReadCodex skips
	// emptyPath and picks newPath.
	_ = os.Chtimes(oldPath, now.Add(-3*time.Hour), now.Add(-3*time.Hour))
	_ = os.Chtimes(newPath, now.Add(-2*time.Hour), now.Add(-2*time.Hour))
	_ = os.Chtimes(emptyPath, now.Add(-time.Hour), now.Add(-time.Hour))

	r, err := ReadCodex(home, now)
	if err != nil {
		t.Fatalf("ReadCodex: %v", err)
	}
	if r.Program != "codex" || r.Login != home || r.UsedPercent != 45 || r.ResetsAt.Unix() != resets || r.Source != "session" {
		t.Errorf("reading = %+v", r)
	}
	if !r.ReadAt.Equal(now.Add(-6 * time.Hour)) {
		t.Errorf("ReadAt = %v, want rollout entry timestamp %v", r.ReadAt, now.Add(-6*time.Hour))
	}

	// Active 5-hour window at >= FullAt wins over weekly window below FullAt.
	// Without a line timestamp, ReadAt falls back to the file's mtime.
	shortResets := now.Add(2 * time.Hour).Unix()
	bothLine := `{"type":"event_msg","payload":{"rate_limits":{"primary":{"used_percent":95,"window_minutes":300,"resets_at":` + itoa64(shortResets) + `},"secondary":{"used_percent":20,"window_minutes":10080,"resets_at":` + itoa64(resets) + `}}}}`
	if err := os.WriteFile(emptyPath, []byte(bothLine+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mtime := now.Add(-45 * time.Minute)
	_ = os.Chtimes(emptyPath, mtime, mtime)
	r, err = ReadCodex(home, now)
	if err != nil {
		t.Fatalf("ReadCodex (binding 5h): %v", err)
	}
	if r.UsedPercent != 95 || r.ResetsAt.Unix() != shortResets || !r.ReadAt.Equal(mtime) {
		t.Errorf("binding 5h reading = %+v, want 95%% resets %d readAt %v", r, shortResets, mtime)
	}

	// A full 5-hour window must never hide a weekly window already at >= FullAt:
	// 40 min later the 5-hour reset passes, but weekly is still 95% full.
	soonReset := now.Add(30 * time.Minute).Unix()
	bothFullLine := `{"type":"event_msg","payload":{"rate_limits":{"primary":{"used_percent":100,"window_minutes":300,"resets_at":` + itoa64(soonReset) + `},"secondary":{"used_percent":95,"window_minutes":10080,"resets_at":` + itoa64(resets) + `},"rate_limit_reached_type":"rate_limit_reached"}}}`
	if err := os.WriteFile(emptyPath, []byte(bothFullLine+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(emptyPath, now, now)
	r, err = ReadCodex(home, now)
	if err != nil {
		t.Fatalf("ReadCodex (both full): %v", err)
	}
	if r.ResetsAt.Unix() != resets || r.UsedAt(now.Add(40*time.Minute)) != 95 {
		t.Errorf("both full reading = %+v (used after 40m = %v), want weekly 95%% resets %d", r, r.UsedAt(now.Add(40*time.Minute)), resets)
	}

	// rate_limit_reached_type with weekly < FullAt clamps the active 5-hour window,
	// not the weekly window.
	reachedShortLine := `{"type":"event_msg","payload":{"rate_limits":{"primary":{"used_percent":60,"window_minutes":300,"resets_at":` + itoa64(soonReset) + `},"secondary":{"used_percent":20,"window_minutes":10080,"resets_at":` + itoa64(resets) + `},"rate_limit_reached_type":"rate_limit_reached"}}}`
	if err := os.WriteFile(emptyPath, []byte(reachedShortLine+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(emptyPath, now, now)
	r, err = ReadCodex(home, now)
	if err != nil {
		t.Fatalf("ReadCodex (reached short): %v", err)
	}
	if r.UsedPercent != 100 || r.ResetsAt.Unix() != soonReset {
		t.Errorf("reached short reading = %+v, want 100%% until short reset %d", r, soonReset)
	}

	// Missing sessions folder returns ErrNoReading.
	if _, err := ReadCodex(t.TempDir(), now); !errors.Is(err, ErrNoReading) {
		t.Errorf("missing sessions: err = %v, want ErrNoReading", err)
	}
}

func TestParseAntigravityUsage(t *testing.T) {
	sample := `{
  "status": "SUCCESS",
  "command": {
    "name": "usage",
    "data": {
      "groups": [
        {
          "name": "Gemini Models",
          "buckets": [
            {"id": "gemini-weekly", "window": "weekly", "remaining_fraction": 0.65, "reset_time": "2026-12-20T12:00:00Z"},
            {"id": "gemini-5h", "window": "5h", "remaining_fraction": 0.9, "reset_time": "2026-12-13T05:00:00Z"}
          ]
        }
      ]
    }
  }
}`
	r, err := ParseAntigravityUsage([]byte(sample), "/agy", now)
	if err != nil {
		t.Fatalf("ParseAntigravityUsage: %v", err)
	}
	if r.Program != "antigravity" || r.Login != "/agy" || r.Source != "agy-usage" {
		t.Errorf("reading metadata = %+v", r)
	}
	if r.UsedPercent < 34.9 || r.UsedPercent > 35.1 {
		t.Errorf("UsedPercent = %v, want ~35", r.UsedPercent)
	}
	if want := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC); !r.ResetsAt.Equal(want) {
		t.Errorf("ResetsAt = %v, want %v", r.ResetsAt, want)
	}

	// Active 5-hour bucket at 95% used overrides weekly bucket at 35% used.
	shortFull := strings.Replace(sample, `"remaining_fraction": 0.9`, `"remaining_fraction": 0.05`, 1)
	r, err = ParseAntigravityUsage([]byte(shortFull), "/agy", now)
	if err != nil {
		t.Fatalf("ParseAntigravityUsage (5h full): %v", err)
	}
	if r.UsedPercent < 94.9 || r.UsedPercent > 95.1 {
		t.Errorf("5h full UsedPercent = %v, want ~95", r.UsedPercent)
	}
	if want := time.Date(2026, 12, 13, 5, 0, 0, 0, time.UTC); !r.ResetsAt.Equal(want) {
		t.Errorf("5h full ResetsAt = %v, want %v", r.ResetsAt, want)
	}
}

func itoa64(v int64) string {
	return time.Unix(v, 0).Format("") + strings.TrimSpace(string(appendInt(v)))
}

func appendInt(v int64) []byte {
	if v == 0 {
		return []byte{'0'}
	}
	var buf [20]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	return buf[i:]
}

// Once a full 5-hour window has reset, the weekly figures apply.
func TestReadingAfterShortReset(t *testing.T) {
	week := now.Add(48 * time.Hour)
	r := Reading{UsedPercent: 100, ResetsAt: now.Add(time.Hour), Weekly: &Window{UsedPercent: 70, ResetsAt: week}}
	if r.UsedAt(now) != 100 || !r.NextReset(now).Equal(now.Add(time.Hour)) {
		t.Errorf("before the short reset: %v used, resets %v", r.UsedAt(now), r.NextReset(now))
	}
	after := now.Add(2 * time.Hour)
	if r.UsedAt(after) != 70 || !r.NextReset(after).Equal(week) {
		t.Errorf("after the short reset: %v used, resets %v; want 70, %v", r.UsedAt(after), r.NextReset(after), week)
	}
	late := now.Add(72 * time.Hour)
	if r.UsedAt(late) != 0 || !r.NextReset(late).Equal(week.Add(7*24*time.Hour)) {
		t.Errorf("after the weekly reset: %v used, resets %v", r.UsedAt(late), r.NextReset(late))
	}
	// The login whose week ends first is chosen, not the one whose passed
	// 5-hour reset lies closer.
	other := Reading{UsedPercent: 10, ResetsAt: now.Add(24 * time.Hour)}
	if better(r, other, after) {
		t.Error("a login with a later weekly reset was preferred")
	}
	r.Weekly = &Window{}
	if r.UsedAt(after) != 0 || !r.NextReset(after).IsZero() {
		t.Errorf("weekly figures not known: %v used, resets %v; want 0 and no reset", r.UsedAt(after), r.NextReset(after))
	}
	s := Store{Path: filepath.Join(t.TempDir(), "quota.json")}
	r.Login, r.Weekly = "/a", &Window{UsedPercent: 70, ResetsAt: week}
	if err := s.Save(r); err != nil {
		t.Fatal(err)
	}
	if all, err := s.Load(); err != nil || all["/a"].UsedAt(after) != 70 || !all["/a"].NextReset(after).Equal(week) {
		t.Errorf("loaded %+v, %v", all["/a"], err)
	}
}

func codexRecord(limitID, reached string, short, weekly float64, shortReset, weeklyReset time.Time) string {
	null := func(s string) string {
		if s == "" {
			return "null"
		}
		return `"` + s + `"`
	}
	return fmt.Sprintf(`{"type":"event_msg","payload":{"type":"token_count","rate_limits":{"limit_id":%s,"primary":{"used_percent":%v,"window_minutes":300,"resets_at":%d},"secondary":{"used_percent":%v,"window_minutes":10080,"resets_at":%d},"rate_limit_reached_type":%s}}}`,
		null(limitID), short, shortReset.Unix(), weekly, weeklyReset.Unix(), null(reached))
}

func TestReadCodex_LimitRecords(t *testing.T) {
	soon, week := now.Add(time.Hour).Truncate(time.Second), now.Add(48*time.Hour).Truncate(time.Second)
	after := now.Add(2 * time.Hour)
	read := func(t *testing.T, at time.Time, lines ...string) Reading {
		t.Helper()
		home := t.TempDir()
		if err := os.MkdirAll(filepath.Join(home, "sessions"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(home, "sessions", "r.jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		r, err := ReadCodex(home, at)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}

	r := read(t, now, codexRecord("codex", "rate_limit_reached", 99, 70, soon, week))
	if r.UsedAt(now) != 100 || !r.NextReset(now).Equal(soon) || r.UsedAt(after) != 70 || !r.NextReset(after).Equal(week) {
		t.Errorf("5-hour window reached = %+v", r)
	}
	// Read after the 5-hour reset, the same record says nothing is full.
	r = read(t, after, codexRecord("codex", "rate_limit_reached", 99, 70, soon, week))
	if r.UsedAt(after) != 70 || !r.NextReset(after).Equal(week) {
		t.Errorf("5-hour window reached and reset = %+v", r)
	}
	for _, kind := range []string{
		"workspace_owner_credits_depleted", "workspace_member_credits_depleted",
		"workspace_owner_usage_limit_reached", "workspace_member_usage_limit_reached",
	} {
		r := read(t, now, codexRecord("codex", kind, 10, 20, soon, week))
		if r.UsedAt(after) != 100 || !r.NextReset(after).IsZero() {
			t.Errorf("%s = %+v; want full after the 5-hour reset, with no known reset", kind, r)
		}
	}
	r = read(t, now, `{"type":"event_msg","payload":{"rate_limits":{"limit_id":"codex","primary":null,"secondary":null,"rate_limit_reached_type":"workspace_member_credits_depleted"}}}`)
	if r.UsedAt(now) != 100 {
		t.Errorf("credits depleted with no window = %+v", r)
	}
	// Another limit's record does not stand for the login's.
	r = read(t, now, codexRecord("codex", "", 10, 95, soon, week), codexRecord("codex_bengalfox", "", 0, 3, soon, week))
	if r.UsedAt(now) != 95 {
		t.Errorf("reading = %+v; want that of the limit codex, 95%%", r)
	}
}

func TestParseAntigravityUsage_KeepsWeeklyFigures(t *testing.T) {
	soon, week := now.Add(time.Hour).UTC().Truncate(time.Second), now.Add(48*time.Hour).UTC().Truncate(time.Second)
	out := fmt.Sprintf(`{"command":{"data":{"groups":[{"name":"Gemini Models","buckets":[
		{"id":"g-weekly","window":"weekly","remaining_fraction":0.3,"reset_time":%q},
		{"id":"g-5h","window":"5h","remaining_fraction":0,"reset_time":%q}]}]}}}`, week.Format(time.RFC3339), soon.Format(time.RFC3339))
	r, err := ParseAntigravityUsage([]byte(out), "/agy", now)
	if err != nil {
		t.Fatal(err)
	}
	after := now.Add(2 * time.Hour)
	if r.UsedAt(now) != 100 || r.UsedAt(after) != 70 || !r.NextReset(after).Equal(week) {
		t.Errorf("reading = %+v", r)
	}
}

// A login that its workspace stops is full for a day. Then its use is not
// known: it comes after the logins with room, and before the full ones.
func TestWorkspaceStopEnds(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, "sessions"), 0o755); err != nil {
		t.Fatal(err)
	}
	line := `{"timestamp":"` + now.Format(time.RFC3339) + `",` + strings.TrimPrefix(codexRecord("codex", "workspace_member_credits_depleted", 10, 20, now.Add(time.Hour), now.Add(48*time.Hour)), "{")
	if err := os.WriteFile(filepath.Join(home, "sessions", "r.jsonl"), []byte(line+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	end := now.Add(24 * time.Hour)
	for _, at := range []time.Time{now, end.Add(-time.Second), end, end.AddDate(0, 0, 30)} {
		r, err := ReadCodex(home, at)
		if err != nil || r.Stop == nil || !r.Stop.Until.Equal(end) || !strings.Contains(r.Stop.Reason, "no credits left") {
			t.Fatalf("read at %s = %+v, %v", at, r, err)
		}
		holds := at.Before(end)
		if r.Known(at) != holds || r.HasRoom(at) || (r.UsedAt(at) == 100) != holds {
			t.Errorf("at %s: known %v, room %v, used %v", at, r.Known(at), r.HasRoom(at), r.UsedAt(at))
		}
	}

	stopped, _ := ReadCodex(home, now)
	after := end.Add(time.Hour)
	if noReset := (Reading{UsedPercent: 50}); better(stopped, noReset, after) || !better(noReset, stopped, after) {
		t.Error("a login whose use is not known came before one with room")
	}
	for _, tc := range []struct {
		used float64
		want string
	}{{95, home}, {89, "/other"}} {
		other := Reading{Program: "codex", Login: "/other", UsedPercent: tc.used, ResetsAt: after.Add(48 * time.Hour), ReadAt: after}
		c := chooser(t, []Reading{other, stopped}, nil)
		c.Now = func() time.Time { return after }
		if ch, ok := c.Choose(context.Background(), []Candidate{{Login: "/other"}, {Login: home}}); !ok || ch.Login != tc.want {
			t.Errorf("with the other login at %v%%: chose %q, want %q", tc.used, ch.Login, tc.want)
		}
		plan := BuildPlan(PlanInput{
			Panes:      []PaneInfo{{Level: "front", Program: "codex", Login: "/full", AtLimit: true}},
			Candidates: []Candidate{{Program: "codex", Login: home}},
			Readings:   map[string]Reading{home: stopped},
			Now:        after,
		})
		if plan.Actions[0].Action != "wait" || len(plan.LowLogins) != 0 {
			t.Errorf("plan = %+v; want no move to a login whose use is not known", plan)
		}
	}
}

// A file of readings written before readings had a stop is read, and the
// same record read again adds the stop to it.
func TestStoreAddsStopToEarlierReading(t *testing.T) {
	s := Store{Path: filepath.Join(t.TempDir(), "quota.json")}
	old := `{"logins":[{"program":"codex","login":"/c","used_percent":100,"resets_at":"0001-01-01T00:00:00Z","read_at":"` + now.Format(time.RFC3339) + `","source":"session"}]}`
	if err := os.WriteFile(s.Path, []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	all, err := s.Load()
	if err != nil || all["/c"].UsedAt(now) != 100 {
		t.Fatalf("old file = %+v, %v", all, err)
	}
	r := all["/c"]
	r.Stop = &Stop{Reason: "why", Until: now.Add(time.Hour)}
	if err := s.Save(r); err != nil {
		t.Fatal(err)
	}
	if all, err := s.Load(); err != nil || all["/c"].Stop == nil || !all["/c"].Stop.Until.Equal(r.Stop.Until) {
		t.Errorf("saved again = %+v, %v", all["/c"], err)
	}
}
