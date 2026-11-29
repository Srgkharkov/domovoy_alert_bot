package energy

import (
	"math"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func near(t *testing.T, name string, got, want, tol float64) {
	t.Helper()
	if math.Abs(got-want) > tol {
		t.Errorf("%s = %.2f, want %.2f ± %.2f", name, got, want, tol)
	}
}

// The October 2026 bill: 31 days, VT 209 kWh, NT 229 kWh.
// Green: VT 173 × 9.6136 + NT 189 × 2.4034; blue: VT 36 × 14.4203 + NT 40 × 3.6051.
// Energy (line 3) = 2780.72 RSD; EPS rounds the zone split to whole kWh.
func TestBillMatchesOctober(t *testing.T) {
	tr := EPS
	tr.BillingPowerKW = 11.04
	g, b := tr.Limits(31)
	near(t, "green limit", g, 361.67, 0.01) // the bill puts 362 kWh in green
	near(t, "blue limit", b, 1240, 0.01)

	bill := tr.Bill(209, 229, 31)
	near(t, "energy", bill.Energy, 2780.72, 3)
	if bill.Zone != Blue {
		t.Errorf("zone = %v", bill.Zone)
	}
	near(t, "fixed", bill.Fixed, 672.28+160.67, 0.01)
	near(t, "fees", bill.Fees, 350.84+6.57, 0.05)
	// Bill without the 7 % payment discount: base 3971.08, excise 7.5 %, VAT 20 %, TV 349.
	base := 2780.72 + 672.28 + 160.67 + 350.84 + 6.57
	near(t, "total", bill.Total, base*1.075*1.2+349, 5)
}

func TestRedZoneAndNT(t *testing.T) {
	// 30 days, 1500 kWh all VT: 350 green + 850 blue + 300 red.
	want := 350*9.6136 + 850*14.4203 + 300*28.8407
	near(t, "red energy", EPS.EnergyCost(1500, 0, 30), want, 0.01)
	if EPS.ZoneOf(1500, 30) != Red || EPS.ZoneOf(350, 30) != Green || EPS.ZoneOf(351, 30) != Blue {
		t.Error("zones")
	}
	loc, _ := time.LoadLocation("Europe/Belgrade")
	for h, nt := range map[int]bool{0: true, 7: true, 8: false, 23: false} {
		if EPS.IsNT(time.Date(2026, 11, 29, h, 30, 0, 0, loc)) != nt {
			t.Errorf("IsNT(%02d:30) != %v", h, nt)
		}
	}
}

func TestLogUsageAndEstimate(t *testing.T) {
	loc, _ := time.LoadLocation("Europe/Belgrade")
	path := filepath.Join(t.TempDir(), "energy.csv")
	l, err := OpenLog(path)
	if err != nil {
		t.Fatal(err)
	}
	at := func(d, h int) time.Time { return time.Date(2026, 11, d, h, 0, 0, 0, loc) }
	// 1 kWh per hour from 28 Nov 00:00 to 30 Nov 00:00, with a gap.
	for _, s := range []Sample{{at(28, 0), 100}, {at(28, 6), 106}, {at(28, 12), 112}, {at(29, 12), 136}, {at(30, 0), 148}} {
		if err := l.Add(s); err != nil {
			t.Fatal(err)
		}
	}
	if err := l.Add(Sample{at(30, 1), 140}); err == nil {
		t.Error("a counter going backwards must be rejected")
	}

	l2, err := OpenLog(path) // reload from disk
	if err != nil {
		t.Fatal(err)
	}
	vt, nt := l2.Usage(at(29, 0), at(30, 0), loc, EPS)
	near(t, "nt (00-08)", nt, 8, 1e-9)
	near(t, "vt", vt, 16, 1e-9)

	// Hours outside the recorded range count as zero.
	vt, nt = l2.Usage(at(27, 0), at(28, 0), loc, EPS)
	if vt+nt != 0 {
		t.Errorf("before data: %v", vt+nt)
	}

	tr := EPS
	tr.BillingPowerKW = 11.04
	day := Estimate(l2, tr, at(29, 0), at(30, 0), loc)
	near(t, "day kWh", day.KWh(), 24, 1e-9)
	near(t, "day energy", day.Energy, 16*9.6136+8*2.4034, 0.01) // still green
	near(t, "day fixed", day.Fixed, (672.28+160.67)/30, 0.01)
	if day.Total <= day.Energy || day.MonthKWh != 48 {
		t.Errorf("day = %+v", day)
	}

	// Estimate across a month boundary splits by month.
	span := Estimate(l2, tr, at(29, 0), at(30, 0).AddDate(0, 0, 3), loc)
	near(t, "span kWh", span.KWh(), 24, 1e-9)

	csv := string(MonthCSV(l2, tr, MonthStart(at(29, 0), loc), loc))
	if !strings.Contains(csv, "29.11.2026;00:00;1,000;НТ;зелёная;2,40") || !strings.Contains(csv, "29.11.2026;08:00;1,000;ВТ") {
		t.Errorf("csv:\n%s", csv[:400])
	}
	if lines := strings.Count(csv, "\n"); lines != 30*24+1 {
		t.Errorf("csv lines = %d", lines)
	}

	f, ok := Forecast(l2, tr, at(30, 0), loc)
	if !ok || math.Abs(f.KWh()-720) > 1 { // 24 kWh/day × 30 days
		t.Errorf("forecast = %.1f kWh, %v", f.KWh(), ok)
	}
}
