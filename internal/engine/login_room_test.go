package engine

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/config"
	"github.com/commonfabric/bay/internal/quota"
	"github.com/commonfabric/bay/internal/running"
)

func TestHasLoginWithRoom(t *testing.T) {
	eng, home, secondDir := moveTestEngine(t)
	eng.Config.Accounts["second"] = config.AccountConfig{Program: "claude", ConfigDir: secondDir}
	used := func(main, second float64) {
		reset := time.Now().Add(time.Hour)
		eng.Logins = &readingLogins{byLogin: map[string]quota.Reading{
			filepath.Join(home, ".claude"): {UsedPercent: main, ResetsAt: reset},
			secondDir:                      {UsedPercent: second, ResetsAt: reset},
		}}
	}
	for _, c := range []struct {
		main, second float64
		want         bool
	}{{50, 95, true}, {95, 50, true}, {95, 90, false}} {
		used(c.main, c.second)
		if got := eng.HasLoginWithRoom(running.Claude); got != c.want {
			t.Errorf("%v%% and %v%% used: %v, want %v", c.main, c.second, got, c.want)
		}
	}
	used(0, 0)
	if eng.HasLoginWithRoom("Claude") {
		t.Error("a program with no login has room")
	}
	eng.Logins = nil
	if eng.HasLoginWithRoom(running.Claude) {
		t.Error("logins that cannot be read have room")
	}
}
