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
	"github.com/srgkharkov/domovoy_alert_bot/internal/temps"
	"github.com/srgkharkov/domovoy_alert_bot/internal/weather"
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

func TestEnergyTemperatures(t *testing.T) {
	loc, _ := time.LoadLocation("Europe/Belgrade")
	dir := t.TempDir()
	l, _ := energy.OpenLog(filepath.Join(dir, "e.csv"))
	at := func(d, h int) time.Time { return time.Date(2026, 12, d, h, 0, 0, 0, loc) }
	_ = l.Add(energy.Sample{T: at(1, 0), KWh: 3390})
	_ = l.Add(energy.Sample{T: at(2, 0), KWh: 3422})
	_ = l.Add(energy.Sample{T: at(2, 12), KWh: 3434})
	tl, _ := temps.Open(filepath.Join(dir, "t.csv"))
	_ = tl.SetDay(at(1, 0), loc, "Улица", -4.9)
	_ = tl.SetDay(at(1, 0), loc, "Кухня", 9.2)
	_ = tl.Add(at(2, 6), "Улица", -6)
	_ = tl.Add(at(2, 9), "Улица", -7)

	wl, _ := weather.OpenLog(filepath.Join(dir, "w.csv"))
	var hours []weather.Hour
	for h := 0; h < 12; h++ { // 2 Dec 00:00–11:00: -10 … +1 °C
		hours = append(hours, weather.Hour{T: at(2, h), Temp: float64(h - 10), Humidity: 80, Wind: 2, Radiation: 100, Cloud: 50})
	}
	_, _ = wl.Add(hours)

	b := newBot(nil, []home.Home{fakeHome{"tuya-1", "Викендица"}}, nil, slog.Default())
	b.EnableEnergy(EnergyConfig{HomeID: "tuya-1", Log: l, Tariff: energy.EPS, Loc: loc,
		Temps: tl, TempLabels: []string{"Улица", "Кухня"}, Weather: wl})

	if text := b.energyText("today", at(2, 12)); !strings.Contains(text, "🌤 Погода: −4,5 °C (−10,0…1,0), ветер 2,0 м/с, солнце 1,2 кВт·ч/м²") {
		t.Errorf("weather:\n%s", text)
	}

	if text := b.energyText("today", at(2, 12)); !strings.Contains(text, "🌡 Средняя температура: Улица −6,5 °C\n") {
		t.Errorf("today:\n%s", text)
	}
	week := b.energyText("week", at(2, 12))
	for _, want := range []string{"Улица −5,7 °C · Кухня 9,2 °C", "01.12  32,0 кВт·ч · −4,9 °C · 9,2 °C", "02.12  12,0 кВт·ч · −6,5 °C",
		"26.11  0,0 кВт·ч\n", "(температура: Улица / Кухня)"} {
		if !strings.Contains(week, want) {
			t.Errorf("missing %q in:\n%s", want, week)
		}
	}

	csv := string(b.daysCSV(at(1, 0)))
	for _, want := range []string{"Дата;кВт·ч;ВТ;НТ;Улица, °C;Кухня, °C;Погода, °C;", ";-4,9;9,2;;;;;;;\n", "02.12.2026;12,00;",
		";-6,5;;-4,5;-10,0;1,0;2,0;1,20;50;80\n", "31.12.2026;0,00;0,00;0,00;;;;;;;;;\n"} {
		if !strings.Contains(csv, want) {
			t.Errorf("missing %q in csv:\n%s", want, csv)
		}
	}
}
