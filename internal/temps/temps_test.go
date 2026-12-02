package temps

import (
	"math"
	"path/filepath"
	"testing"
	"time"
)

func TestDaysAndManual(t *testing.T) {
	loc, _ := time.LoadLocation("Europe/Belgrade")
	path := filepath.Join(t.TempDir(), "t.csv")
	l, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	at := func(d, h int) time.Time { return time.Date(2026, 12, d, h, 0, 0, 0, loc) }
	for _, s := range []struct {
		t time.Time
		c float64
	}{{at(3, 0), -6}, {at(3, 12), -2}, {at(4, 6), -8}, {at(4, 23), -4}} {
		if err := l.Add(s.t, "Улица", s.c); err != nil {
			t.Fatal(err)
		}
	}
	if err := l.Add(at(3, 6), "Кухня", 9); err != nil {
		t.Fatal(err)
	}
	if err := l.SetDay(at(1, 12), loc, "Улица", -4.9); err != nil {
		t.Fatal(err)
	}
	if err := l.SetDay(at(4, 12), loc, "Кухня", 6.7); err != nil { // wins over samples
		t.Fatal(err)
	}
	if err := l.Add(at(4, 8), "Кухня", 20); err != nil {
		t.Fatal(err)
	}
	if l.Add(at(4, 8), "a,b", 1) == nil {
		t.Error("a label with a comma must be rejected")
	}

	l2, err := Open(path) // reload from disk
	if err != nil {
		t.Fatal(err)
	}
	labels := []string{"Улица", "Кухня"}
	days := l2.Days(at(1, 0), at(5, 0), loc, labels)
	if len(days) != 4 {
		t.Fatalf("days = %d", len(days))
	}
	want := []map[string]float64{
		{"Улица": -4.9},
		{},
		{"Улица": -4, "Кухня": 9},
		{"Улица": -6, "Кухня": 6.7},
	}
	for i, d := range days {
		if len(d.Avg) != len(want[i]) {
			t.Errorf("%s: %v, want %v", d.Start.Format("02.01"), d.Avg, want[i])
			continue
		}
		for k, v := range want[i] {
			if math.Abs(d.Avg[k]-v) > 1e-9 {
				t.Errorf("%s %s = %v, want %v", d.Start.Format("02.01"), k, d.Avg[k], v)
			}
		}
	}
	if avg, ok := Average(days, "Улица"); !ok || avg != -5 { // (-4.9 - 4 - 6) / 3
		t.Errorf("average = %v %v", avg, ok)
	}

	// A partial range averages only the samples inside it.
	part := l2.Days(at(3, 10), at(3, 23), loc, labels)
	if len(part) != 1 || part[0].Avg["Улица"] != -2 {
		t.Errorf("partial = %+v", part)
	}
}
