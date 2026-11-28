package bot

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/srgkharkov/domovoy_alert_bot/internal/home"
	"github.com/srgkharkov/domovoy_alert_bot/internal/schedule"
)

// fakeDevices is a home with one AC and one plug.
type fakeDevices struct {
	fakeHome
	climateSet []home.ClimateChange
	switchSet  []bool
	offline    bool
}

func (f *fakeDevices) Climates(context.Context) ([]home.Climate, error) {
	if f.offline {
		return nil, nil
	}
	return []home.Climate{testAC}, nil
}

func (f *fakeDevices) SetClimate(_ context.Context, id string, ch home.ClimateChange) error {
	if id != testAC.ID {
		return errors.New("wrong id")
	}
	f.climateSet = append(f.climateSet, ch)
	return nil
}

func (f *fakeDevices) Switches(context.Context) ([]home.Switch, error) {
	return []home.Switch{{ID: "plug", Label: "Розетка"}, {ID: testAC.ID, Label: "AC", Settings: true}}, nil
}

func (f *fakeDevices) SetSwitch(_ context.Context, id string, on bool) error {
	if id != "plug" {
		return errors.New("wrong id")
	}
	f.switchSet = append(f.switchSet, on)
	return nil
}

func TestApplyAction(t *testing.T) {
	h := &fakeDevices{fakeHome: fakeHome{"tuya-1", "Викендица"}}
	b := newBot(nil, []home.Home{h}, nil, slog.Default())

	heat := schedule.Action{Kind: schedule.KindClimate, Ref: climateRef(testAC.ID), On: true, Mode: home.ModeHeat, Target: 30}
	if err := b.applyAction(context.Background(), h, heat); err != nil {
		t.Fatal(err)
	}
	ch := h.climateSet[0]
	if !*ch.Power || ch.Mode != home.ModeHeat || *ch.Target != 30 {
		t.Errorf("climate change = %+v", ch)
	}

	plugOff := schedule.Action{Kind: schedule.KindSwitch, Ref: climateRef("plug"), On: false}
	if err := b.applyAction(context.Background(), h, plugOff); err != nil || len(h.switchSet) != 1 || h.switchSet[0] {
		t.Errorf("switch: %v %v", err, h.switchSet)
	}

	// Device missing from the list (flaky cloud): retryable.
	h.offline = true
	if err := b.applyAction(context.Background(), h, heat); !home.Unreachable(err) {
		t.Errorf("missing device must be retryable, got %v", err)
	}

	devs, err := b.schedDevices(context.Background(), &fakeDevices{fakeHome: fakeHome{"tuya-1", "x"}})
	if err != nil || len(devs) != 2 || devs[0].kind != schedule.KindClimate || devs[1].name != "Розетка" {
		t.Errorf("schedDevices = %+v, %v (the AC must not be listed twice)", devs, err)
	}
}

func TestScenarioTexts(t *testing.T) {
	sc := schedule.Scenario{ID: "zz", HomeID: "tuya-123456789", Time: "00:00", Enabled: true,
		Action: schedule.Action{Kind: schedule.KindClimate, Device: "🔥 Кондиционер", On: true, Mode: home.ModeHeat, Target: 30}}
	if got := scenarioLine(sc); got != "✅ 00:00 🔥 Кондиционер: 🟢 включить · 🔥 тепло · 30 °C" {
		t.Errorf("line = %q", got)
	}
	sc.Enabled = false
	if !strings.HasPrefix(scenarioLine(sc), "⏸ 00:00") {
		t.Errorf("paused line = %q", scenarioLine(sc))
	}
	sc.Time = ""
	if !strings.HasPrefix(scenarioLine(sc), "⚠️ --:--") {
		t.Errorf("no time line = %q", scenarioLine(sc))
	}
	off := schedule.Action{Kind: schedule.KindSwitch, On: false}
	if describeAction(off) != "⚫ выключить" {
		t.Errorf("switch off = %q", describeAction(off))
	}

	b := newBot(nil, []home.Home{fakeHome{"tuya-123456789", "Викендица"}}, nil, slog.Default())
	b.EnableSchedule(nil, nil, time.UTC)
	text, kb := b.scenarioCard(sc)
	if !strings.Contains(text, "Время: не задано") {
		t.Errorf("card = %q", text)
	}
	for _, row := range kb.InlineKeyboard {
		for _, btn := range row {
			if len(*btn.CallbackData) > 64 {
				t.Errorf("callback too long: %s", *btn.CallbackData)
			}
		}
	}
}
