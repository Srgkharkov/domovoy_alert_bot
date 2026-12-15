package bot

import (
	"strings"
	"testing"

	"github.com/srgkharkov/domovoy_alert_bot/internal/home"
)

var testAC = home.Climate{
	ID: "2:pu000098650051000200030003000001781273a76a70", Name: "Кондиционер", Online: true,
	On: true, Mode: home.ModeHeat, Target: 29, Room: 21, HasRoom: true, Min: 16, Max: 32,
}

func TestDraftEncoding(t *testing.T) {
	for _, d := range []acDraft{
		{On: true, Mode: home.ModeHeat, Target: 32},
		{On: false, Mode: home.ModeCool, Target: 16},
		{On: true, Mode: "", Target: 24},
	} {
		got, ok := decodeDraft(d.encode())
		if !ok || got != d {
			t.Errorf("round trip %+v -> %q -> %+v", d, d.encode(), got)
		}
	}
	for _, bad := range []string{"", "1h", "2h20", "1z20", "1hxx"} {
		if _, ok := decodeDraft(bad); ok {
			t.Errorf("decodeDraft(%q) must fail", bad)
		}
	}
}

func TestEditDraft(t *testing.T) {
	d := draftOf(testAC)                                  // on, heat, 29
	for _, op := range []string{"t+", "t+", "t+", "t+"} { // capped at 32
		d, _ = editDraft(d, defaultTempRange, op)
	}
	d, _ = editDraft(d, defaultTempRange, "p0")
	d, _ = editDraft(d, defaultTempRange, "mc")
	if d != (acDraft{On: false, Mode: home.ModeCool, Target: 32}) {
		t.Fatalf("draft = %+v", d)
	}
	for _, op := range []string{"s", "e", "r", "mz", "zz"} {
		if _, ok := editDraft(d, defaultTempRange, op); ok {
			t.Errorf("%q is not a draft edit", op)
		}
	}
	// Device-specific range (e.g. Bergen/Haier 16..30).
	haierLim := tempRange{min: 16, max: 30}
	d30 := acDraft{On: true, Mode: home.ModeHeat, Target: 30}
	if _, ok := editDraft(d30, haierLim, "t+"); ok {
		t.Error("t+ must be blocked at device max 30")
	}
	if got := d.describe(); got != "⚫ выключить · ❄️ холод · 32 °C" {
		t.Errorf("describe = %q", got)
	}
	ch := d.change()
	if *ch.Power || ch.Mode != home.ModeCool || *ch.Target != 32 {
		t.Errorf("change = %+v", ch)
	}
}

func TestACKeyboard(t *testing.T) {
	d := acDraft{On: true, Mode: home.ModeHeat, Target: 32}
	kb := acKeyboard("tuya-123456789", climateRef(testAC.ID), d, defaultTempRange)
	var texts []string
	for _, row := range kb.InlineKeyboard {
		for _, btn := range row {
			if len(*btn.CallbackData) > 64 {
				t.Errorf("callback data too long (%d): %s", len(*btn.CallbackData), *btn.CallbackData)
			}
			texts = append(texts, btn.Text)
		}
	}
	got := strings.Join(texts, " | ")
	for _, want := range []string{"✓🟢 Вкл", "⚫ Выкл", "✓🔥", "− 1°", "✏️ 32 °C", "✅ Отправить", "← К пульту"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %s", want, got)
		}
	}
	if strings.Contains(got, "+ 1°") {
		t.Errorf("no +1 at the maximum: %s", got)
	}

	light := homeLightKeyboard("tuya-123456789", []home.Switch{{ID: testAC.ID, Label: "🔥 Кондиционер", Settings: true}})
	btn := light.InlineKeyboard[0][0]
	if !strings.HasSuffix(btn.Text, "⚙️") || *btn.CallbackData != openACData("tuya-123456789", testAC.ID) || len(*btn.CallbackData) > 64 {
		t.Errorf("light AC button: %q %q", btn.Text, *btn.CallbackData)
	}
}

func TestACTextAndState(t *testing.T) {
	off := testAC
	off.On, off.Online = false, false
	state := acStateText("Викендица", off)
	text := acText(state, acDraft{On: true, Mode: home.ModeHeat, Target: 32}, "⏳ x")
	for _, want := range []string{"🔥 Кондиционер — Викендица", "Сейчас: ⚫ выключен · 🔥 тепло · 29 °C · в комнате 21 °C",
		"нет связи", draftHeader, "🟢 включить · 🔥 тепло · 32 °C", "⏳ x"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in %q", want, text)
		}
	}
	if stateFromText(text) != state {
		t.Errorf("stateFromText = %q", stateFromText(text))
	}
}

func TestParseTemp(t *testing.T) {
	for in, want := range map[string]int{"24": 24, " 32 ": 32, "18°": 18, "20 °C": 20, "21 С": 21} {
		if got, ok := parseTemp(in, defaultTempRange); !ok || got != want {
			t.Errorf("parseTemp(%q) = %d, %v", in, got, ok)
		}
	}
	for _, bad := range []string{"33", "15", "abc", ""} {
		if _, ok := parseTemp(bad, defaultTempRange); ok {
			t.Errorf("parseTemp(%q) must fail", bad)
		}
	}
	if _, ok := parseTemp("31", tempRange{min: 16, max: 30}); ok {
		t.Error("31 must fail for 16..30 range")
	}
}
