package bot

import (
	"strings"
	"testing"

	"github.com/srgkharkov/domovoy_alert_bot/internal/home"
)

var testAC = home.Climate{
	ID: "2:pu000098650051000200030003000001781273a76a70", Name: "Кондиционер", Online: true,
	On: true, Mode: home.ModeHeat, Target: 30, Room: 21, HasRoom: true, Min: 16, Max: 32,
}

func TestACKeyboardFitsCallbackLimit(t *testing.T) {
	kb := acKeyboard("tuya-123456789", testAC)
	var ops []string
	for _, row := range kb.InlineKeyboard {
		for _, btn := range row {
			if len(*btn.CallbackData) > 64 {
				t.Errorf("callback data too long (%d): %s", len(*btn.CallbackData), *btn.CallbackData)
			}
			ops = append(ops, btn.Text)
		}
	}
	got := strings.Join(ops, " | ")
	// 30 °C is below the 32 °C maximum: both buttons; current mode is checked.
	if !strings.Contains(got, "+ 1° (31)") || !strings.Contains(got, "− 1° (29)") || !strings.Contains(got, "✓🔥") || !strings.Contains(got, "⏻ Выключить") {
		t.Errorf("buttons: %s", got)
	}
	ls := homeLightKeyboard("tuya-123456789", []home.Switch{{ID: testAC.ID, Label: "x"}})
	if d := *ls.InlineKeyboard[0][0].CallbackData; len(d) > 64 {
		t.Errorf("light callback too long: %s", d)
	}
}

func TestParseACOp(t *testing.T) {
	ch, ok := parseACOp("p0", testAC)
	if !ok || ch.Power == nil || *ch.Power || ch.Describe() != "выключить" {
		t.Errorf("p0: %+v", ch)
	}
	ch, ok = parseACOp("mcool", testAC)
	if !ok || ch.Mode != home.ModeCool || ch.Describe() != "режим ❄️ холод" {
		t.Errorf("mcool: %+v", ch)
	}
	ch, ok = parseACOp("t24", testAC)
	if !ok || *ch.Target != 24 || ch.Describe() != "24 °C" {
		t.Errorf("t24: %+v", ch)
	}
	if _, ok := parseACOp("t32", testAC); !ok {
		t.Error("t32 must be accepted")
	}
	for _, bad := range []string{"t33", "t15", "tx", "mhot", "zz"} {
		if _, ok := parseACOp(bad, testAC); ok {
			t.Errorf("%q must be rejected", bad)
		}
	}
	after := applyChange(testAC, ch)
	if after.Target != 24 || after.Mode != home.ModeHeat {
		t.Errorf("applyChange: %+v", after)
	}
}

func TestACText(t *testing.T) {
	off := testAC
	off.On, off.Online = false, false
	got := acText("Викендица", off, "⏳ x")
	for _, want := range []string{"🔥 Кондиционер — Викендица", "⚫ выключен", "нет связи", "🔥 тепло", "30 °C", "в комнате 21 °C", "⏳ x"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %q", want, got)
		}
	}
}
