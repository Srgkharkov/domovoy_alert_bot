package schedule

import (
	"path/filepath"
	"testing"
	"time"
)

func TestParseTime(t *testing.T) {
	for in, want := range map[string]string{"0:00": "00:00", "00:00": "00:00", "7:55": "07:55", "7.55": "07:55", "23 59": "23:59"} {
		if got, ok := ParseTime(in); !ok || got != want {
			t.Errorf("ParseTime(%q) = %q, %v", in, got, ok)
		}
	}
	for _, bad := range []string{"24:00", "7:60", "abc", "", "7"} {
		if _, ok := ParseTime(bad); ok {
			t.Errorf("ParseTime(%q) must fail", bad)
		}
	}
}

func TestDue(t *testing.T) {
	loc, err := time.LoadLocation("Europe/Belgrade")
	if err != nil {
		t.Fatal(err)
	}
	at := func(s string) time.Time {
		tm, err := time.ParseInLocation("2006-01-02 15:04", s, loc)
		if err != nil {
			t.Fatal(err)
		}
		return tm
	}
	sc := Scenario{Enabled: true, Time: "07:55"}
	const window = time.Hour

	for _, tt := range []struct {
		now  string
		last string
		want bool
	}{
		{"2026-11-29 07:54", "", false}, // too early
		{"2026-11-29 07:55", "", true},
		{"2026-11-29 08:30", "", true},            // late start after a restart
		{"2026-11-29 08:55", "", false},           // window passed
		{"2026-11-29 08:00", "2026-11-29", false}, // already ran today
		{"2026-11-30 07:56", "2026-11-29", true},  // next day
	} {
		sc.LastRun = tt.last
		key, ok := Due(sc, at(tt.now), loc, window)
		if ok != tt.want {
			t.Errorf("Due at %s (last %q) = %v", tt.now, tt.last, ok)
		}
		if ok && key != tt.now[:10] {
			t.Errorf("dateKey = %q", key)
		}
	}

	// Midnight in the home's time zone, checked with a UTC clock.
	night := Scenario{Enabled: true, Time: "00:00"}
	if _, ok := Due(night, time.Date(2026, 11, 28, 23, 0, 30, 0, time.UTC), loc, window); !ok {
		t.Error("00:00 Belgrade = 23:00 UTC must be due")
	}
	if _, ok := Due(Scenario{Enabled: false, Time: "00:00"}, at("2026-11-29 00:00"), loc, window); ok {
		t.Error("disabled must not run")
	}
	if _, ok := Due(Scenario{Enabled: true}, at("2026-11-29 00:00"), loc, window); ok {
		t.Error("no time set must not run")
	}
}

func TestStore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "scenarios.json")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := s.Add(Scenario{HomeID: "h", Time: "07:55", Enabled: true, Action: Action{Kind: KindClimate, On: false}})
	b, _ := s.Add(Scenario{HomeID: "h", Time: "00:00", Enabled: true, Action: Action{Kind: KindClimate, On: true, Mode: "heat", Target: 30}})
	_, _ = s.Add(Scenario{HomeID: "other", Time: "12:00"})
	if a.ID == b.ID {
		t.Fatal("IDs must differ")
	}
	if _, err := s.Update(a.ID, func(sc *Scenario) { sc.Enabled = false }); err != nil {
		t.Fatal(err)
	}

	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	list := s2.List("h")
	if len(list) != 2 || list[0].ID != b.ID || list[1].Enabled || list[0].Action.Target != 30 {
		t.Fatalf("list = %+v", list)
	}
	_ = s2.Delete(b.ID)
	c, _ := s2.Add(Scenario{HomeID: "h"})
	if c.ID == a.ID || c.ID == b.ID {
		t.Errorf("IDs must not be reused: %s", c.ID)
	}
	if len(s2.List("")) != 3 {
		t.Errorf("all = %d", len(s2.List("")))
	}
}
