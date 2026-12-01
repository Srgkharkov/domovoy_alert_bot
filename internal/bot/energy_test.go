package bot

import (
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/srgkharkov/domovoy_alert_bot/internal/energy"
	"github.com/srgkharkov/domovoy_alert_bot/internal/home"
)

func TestMoney(t *testing.T) {
	for v, want := range map[float64]string{0: "0,00 дин", 5297.934: "5 297,93 дин", 123456.7: "123 456,70 дин", -134.7: "−134,70 дин"} {
		if got := money(v); got != want {
			t.Errorf("money(%v) = %q, want %q", v, got, want)
		}
	}
}

func TestPeriodRange(t *testing.T) {
	loc, _ := time.LoadLocation("Europe/Belgrade")
	now := time.Date(2026, 12, 1, 10, 30, 0, 0, loc)
	for id, want := range map[string][2]string{
		"today":     {"2026-12-01 00:00", "2026-12-01 10:30"},
		"yesterday": {"2026-11-30 00:00", "2026-12-01 00:00"},
		"week":      {"2026-11-25 00:00", "2026-12-01 10:30"},
		"month":     {"2026-12-01 00:00", "2026-12-01 10:30"},
		"prev":      {"2026-11-01 00:00", "2026-12-01 00:00"},
	} {
		from, to, caption := periodRange(id, now, loc)
		if got := [2]string{from.Format("2006-01-02 15:04"), to.Format("2006-01-02 15:04")}; got != want || caption == "" {
			t.Errorf("%s: %v %q", id, got, caption)
		}
	}
}

func TestEnergyText(t *testing.T) {
	loc, _ := time.LoadLocation("Europe/Belgrade")
	l, _ := energy.OpenLog(filepath.Join(t.TempDir(), "e.csv"))
	at := func(h int) time.Time { return time.Date(2026, 11, 29, h, 0, 0, 0, loc) }
	_ = l.Add(energy.Sample{T: at(0), KWh: 1000})
	_ = l.Add(energy.Sample{T: at(12), KWh: 1012})

	b := newBot(nil, []home.Home{fakeHome{"tuya-1", "Викендица"}}, nil, slog.Default())
	tr := energy.EPS
	tr.BillingPowerKW = 11.04
	b.EnableEnergy(EnergyConfig{HomeID: "tuya-1", Log: l, Tariff: tr, Loc: loc})

	text := b.energyText("today", at(12))
	for _, want := range []string{"⚡ Викендица — сегодня", "Потребление: 12,00 кВт·ч (ВТ 4,00 · НТ 8,00)",
		"зона 🟢 зелёная", "≈ Итого:", "без скидки"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in:\n%s", want, text)
		}
	}
	if !strings.Contains(b.energyText("yesterday", at(12)), "раньше данных нет") {
		t.Error("periods before the first sample must be flagged")
	}
}

func TestMonthlyReportSkippedWithoutData(t *testing.T) {
	loc, _ := time.LoadLocation("Europe/Belgrade")
	dir := t.TempDir()
	l, _ := energy.OpenLog(filepath.Join(dir, "e.csv"))
	// Recording starts on 1 December: November has no data.
	_ = l.Add(energy.Sample{T: time.Date(2026, 12, 1, 8, 0, 0, 0, loc), KWh: 3200})
	b := newBot(nil, []home.Home{fakeHome{"tuya-1", "Викендица"}}, nil, slog.Default())
	statePath := filepath.Join(dir, "state.json")
	b.EnableEnergy(EnergyConfig{HomeID: "tuya-1", Log: l, Tariff: energy.EPS, Loc: loc, StatePath: statePath})

	// b.api is nil: any attempt to send would panic.
	b.maybeSendMonthlyReport(time.Date(2026, 12, 1, 7, 0, 0, 0, loc)) // before 09:00
	b.maybeSendMonthlyReport(time.Date(2026, 12, 1, 9, 30, 0, 0, loc))
	raw, err := os.ReadFile(statePath)
	if err != nil || !strings.Contains(string(raw), "2026-11") {
		t.Fatalf("state = %s, %v (November must be marked as handled)", raw, err)
	}
}
