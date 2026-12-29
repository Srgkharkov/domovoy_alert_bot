package bot

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"

	"github.com/srgkharkov/domovoy_alert_bot/internal/home"
)

// Air conditioner settings, opened from the /control panel (the AC button
// replaces the panel in the same message; "← К пульту" brings it back).
//
// The connection to the AC is poor, so the user first sets power, mode and
// temperature (no cloud calls), then sends everything as one command.
// The draft lives in the callback data, so the panel survives restarts:
//
//	ac:<homeID>|<ref>|<draft>|<op>
//
// ref is a short hash of the device ID (callback data is limited to 64 bytes;
// ConnectLife IDs alone are 44). draft is "<power><mode><temp>", e.g. "1h32":
// power 0/1, mode letter (see modeCodes, "-" unknown), set point in °C.
// op: o open (draft empty), p0/p1 power, m<letter> mode, t-/t+ set point ±1,
// e type the set point, s send, x reset the draft to the current state,
// r re-read the state.
const callbackACPrefix = "ac:"

// draftHeader separates the current state from the draft in the panel text.
const draftHeader = "Настройка (уйдёт одной командой):"

var modeCodes = map[string]string{
	home.ModeCool: "c", home.ModeHeat: "h", home.ModeDry: "d", home.ModeFan: "f", home.ModeAuto: "a",
}

// tempRange is the allowed set point range of an air conditioner (°C).
type tempRange struct{ min, max int }

// defaultTempRange is used before a device's limits have been observed.
var defaultTempRange = tempRange{min: 16, max: 32}

func rangeOf(c home.Climate) tempRange {
	r := defaultTempRange
	if c.Min > 0 && c.Max >= c.Min {
		r = tempRange{min: int(c.Min), max: int(c.Max)}
	}
	return r
}

func (b *Bot) rememberACRange(homeID, ref string, c home.Climate) {
	b.acRange.Store(homeID+"|"+ref, rangeOf(c))
}

func (b *Bot) tempRangeOf(homeID, ref string) tempRange {
	if v, ok := b.acRange.Load(homeID + "|" + ref); ok {
		return v.(tempRange)
	}
	return defaultTempRange
}

// climateRef is a short stable reference to a device ID for callback data.
func climateRef(id string) string {
	sum := sha256.Sum256([]byte(id))
	return hex.EncodeToString(sum[:4])
}

// acDraft is the settings to send.
type acDraft struct {
	On     bool
	Mode   string // "" = leave as is
	Target int
}

func draftOf(c home.Climate) acDraft {
	return acDraft{On: c.On, Mode: c.Mode, Target: int(c.Target)}
}

func (d acDraft) encode() string {
	p := "0"
	if d.On {
		p = "1"
	}
	m, ok := modeCodes[d.Mode]
	if !ok {
		m = "-"
	}
	return p + m + strconv.Itoa(d.Target)
}

func decodeDraft(s string) (acDraft, bool) {
	if len(s) < 3 || (s[0] != '0' && s[0] != '1') {
		return acDraft{}, false
	}
	d := acDraft{On: s[0] == '1'}
	if s[1] != '-' {
		for mode, code := range modeCodes {
			if code == s[1:2] {
				d.Mode = mode
			}
		}
		if d.Mode == "" {
			return acDraft{}, false
		}
	}
	t, err := strconv.Atoi(s[2:])
	if err != nil {
		return acDraft{}, false
	}
	d.Target = t
	return d, true
}

// change is the single command that applies the whole draft.
func (d acDraft) change() home.ClimateChange {
	on, t := d.On, float64(d.Target)
	return home.ClimateChange{Power: &on, Mode: d.Mode, Target: &t}
}

func (d acDraft) describe() string {
	power := "⚫ выключить"
	if d.On {
		power = "🟢 включить"
	}
	parts := []string{power}
	if d.Mode != "" {
		parts = append(parts, home.ModeLabel(d.Mode))
	}
	return strings.Join(append(parts, fmt.Sprintf("%d °C", d.Target)), " · ")
}

// acStateText is the "current state" part of the panel.
func acStateText(homeName string, c home.Climate) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "%s %s — %s\nСейчас: ", home.ModeIcon(c.Mode), c.Name, homeName)
	if c.On {
		sb.WriteString("🟢 включён")
	} else {
		sb.WriteString("⚫ выключен")
	}
	fmt.Fprintf(&sb, " · %s · %s °C", home.ModeLabel(c.Mode), formatNum(c.Target, 0))
	if c.HasRoom {
		fmt.Fprintf(&sb, " · в комнате %s °C", formatNum(c.Room, 0))
	}
	if !c.Online {
		sb.WriteString("\n📵 нет связи, показано последнее известное")
	}
	return sb.String()
}

func acText(state string, d acDraft, footer string) string {
	text := state + "\n\n" + draftHeader + "\n" + d.describe()
	if footer != "" {
		text += "\n\n" + footer
	}
	return text
}

// stateFromText recovers the current-state part from a panel message, so
// draft edits need no cloud request.
func stateFromText(text string) string {
	state, _, _ := strings.Cut(text, "\n\n"+draftHeader)
	return state
}

func acKeyboard(homeID, ref string, d acDraft, lim tempRange) tgbotapi.InlineKeyboardMarkup {
	data := func(op string) string {
		return callbackACPrefix + homeID + "|" + ref + "|" + d.encode() + "|" + op
	}
	rows := append(acDraftRows(d, lim, data),
		tgbotapi.NewInlineKeyboardRow(
			tgbotapi.NewInlineKeyboardButtonData("✅ Отправить", data("s")),
			tgbotapi.NewInlineKeyboardButtonData("↩️ Как сейчас", data("x")),
		),
		tgbotapi.NewInlineKeyboardRow(
			tgbotapi.NewInlineKeyboardButtonData("← К пульту", callbackHomeSwitchPrefix+homeID+"|"),
			tgbotapi.NewInlineKeyboardButtonData("🔄 Обновить", data("r")),
		),
	)
	return tgbotapi.NewInlineKeyboardMarkup(rows...)
}

// acDraftRows are the power, mode and set point rows of a draft editor;
// data builds the callback data of an op (see editDraft, "e" = type).
func acDraftRows(d acDraft, lim tempRange, data func(op string) string) [][]tgbotapi.InlineKeyboardButton {
	mark := func(sel bool, s string) string {
		if sel {
			return "✓" + s
		}
		return s
	}
	rows := [][]tgbotapi.InlineKeyboardButton{{
		tgbotapi.NewInlineKeyboardButtonData(mark(d.On, "🟢 Вкл"), data("p1")),
		tgbotapi.NewInlineKeyboardButtonData(mark(!d.On, "⚫ Выкл"), data("p0")),
	}}
	var modes []tgbotapi.InlineKeyboardButton
	for _, m := range home.Modes {
		modes = append(modes, tgbotapi.NewInlineKeyboardButtonData(mark(m == d.Mode, home.ModeIcon(m)), data("m"+modeCodes[m])))
	}
	rows = append(rows, modes)

	var temp []tgbotapi.InlineKeyboardButton
	if d.Target-1 >= lim.min {
		temp = append(temp, tgbotapi.NewInlineKeyboardButtonData("− 1°", data("t-")))
	}
	temp = append(temp, tgbotapi.NewInlineKeyboardButtonData(fmt.Sprintf("✏️ %d °C", d.Target), data("e")))
	if d.Target+1 <= lim.max {
		temp = append(temp, tgbotapi.NewInlineKeyboardButtonData("+ 1°", data("t+")))
	}
	return append(rows, temp)
}

// openACData is the callback data of the light-panel button that opens the
// settings of a device.
func openACData(homeID, deviceID string) string {
	return callbackACPrefix + homeID + "|" + climateRef(deviceID) + "||o"
}

// editDraft applies a draft-only op; ok is false for other ops.
func editDraft(d acDraft, lim tempRange, op string) (acDraft, bool) {
	switch {
	case op == "p0" || op == "p1":
		d.On = op == "p1"
	case op == "t-" && d.Target-1 >= lim.min:
		d.Target--
	case op == "t+" && d.Target+1 <= lim.max:
		d.Target++
	case strings.HasPrefix(op, "m"):
		for mode, code := range modeCodes {
			if op == "m"+code {
				d.Mode = mode
				return d, true
			}
		}
		return d, false
	default:
		return d, false
	}
	return d, true
}

func (b *Bot) handleACCallback(ctx context.Context, q *tgbotapi.CallbackQuery) {
	chatID, msgID := q.Message.Chat.ID, q.Message.MessageID
	parts := strings.SplitN(strings.TrimPrefix(q.Data, callbackACPrefix), "|", 4)
	if len(parts) != 4 || !b.hasHome(chatID, parts[0]) {
		b.answerCallback(q.ID, "⛔ Нет доступа к этому дому")
		return
	}
	homeID, ref, op := parts[0], parts[1], parts[3]
	hm := b.byID[homeID]
	h, isClimater := hm.(home.Climater)
	d, ok := decodeDraft(parts[2])
	if !isClimater || (!ok && op != "o") {
		b.answerCallback(q.ID, "⚠️ Панель устарела, отправьте /control заново")
		return
	}
	state := stateFromText(q.Message.Text)
	lim := b.tempRangeOf(homeID, ref)

	// Draft edits: instant, no cloud requests.
	if nd, ok := editDraft(d, lim, op); ok {
		b.answerCallback(q.ID, "")
		b.editACPanel(chatID, msgID, homeID, ref, state, nd, "")
		return
	}

	switch op {
	case "e":
		b.answerCallback(q.ID, "")
		b.askTemperature(chatID, msgID, homeID, ref, state, d)
		return
	case "o", "x", "r":
		c, err := findClimate(ctx, h, ref)
		if err != nil || c == nil {
			b.answerCallback(q.ID, "⚠️ Не удалось получить состояние")
			b.log.Error("load climates", "home", homeID, "err", err)
			return
		}
		b.rememberACRange(homeID, ref, *c)
		b.answerCallback(q.ID, "")
		if op != "r" {
			d = draftOf(*c)
		}
		b.editACPanel(chatID, msgID, homeID, ref, acStateText(hm.Name(), *c), d, "")
		return
	case "s":
	default:
		b.answerCallback(q.ID, "")
		return
	}

	// Send the whole draft as one command, in the background with retries.
	c, err := findClimate(ctx, h, ref)
	if err != nil || c == nil {
		b.answerCallback(q.ID, "⚠️ Не удалось получить состояние")
		b.log.Error("load climates", "home", homeID, "err", err)
		return
	}
	b.rememberACRange(homeID, ref, *c)
	key := homeID + "|" + c.ID
	if _, busy := b.inflight.LoadOrStore(key, true); busy {
		b.answerCallback(q.ID, "⏳ Команда уже выполняется")
		return
	}
	who, what := displayName(q.From), d.describe()
	b.log.Info("ac command", "home", homeID, "id", c.ID, "change", what, "chat", chatID, "user", q.From.UserName)
	b.answerCallback(q.ID, "⏳ Отправляю команду")
	b.editACPanel(chatID, msgID, homeID, ref, state, d, fmt.Sprintf("⏳ %s отправляет: %s", who, what))

	climateID, name := c.ID, c.Name
	go b.runJob(jobSpec{
		homeID: homeID, chatID: chatID, msgID: msgID, key: key,
		device: name,
		action: func() string { return what + " — " + name },
		done:   func() string { return fmt.Sprintf("%s: %s", who, what) },
		attempt: func(ctx context.Context) error {
			return h.SetClimate(ctx, climateID, d.change())
		},
		render: func(ctx context.Context, footer string, confirmed bool) {
			st := state
			if fresh, err := findClimate(ctx, h, ref); err == nil && fresh != nil {
				shown := *fresh
				if confirmed {
					// The cloud may still report the old values for a moment.
					shown = applyDraft(shown, d)
				}
				st = acStateText(hm.Name(), shown)
			}
			b.editACPanel(chatID, msgID, homeID, ref, st, d, footer)
		},
	})
}

func applyDraft(c home.Climate, d acDraft) home.Climate {
	c.On, c.Target = d.On, float64(d.Target)
	if d.Mode != "" {
		c.Mode = d.Mode
	}
	return c
}

func findClimate(ctx context.Context, cl home.Climater, ref string) (*home.Climate, error) {
	list, err := cl.Climates(ctx)
	if err != nil {
		return nil, err
	}
	for _, c := range list {
		if climateRef(c.ID) == ref {
			return &c, nil
		}
	}
	return nil, nil
}

func (b *Bot) editACPanel(chatID int64, msgID int, homeID, ref, state string, d acDraft, footer string) {
	kb := acKeyboard(homeID, ref, d, b.tempRangeOf(homeID, ref))
	kb.InlineKeyboard = append(kb.InlineKeyboard, b.cancelRows(chatID, msgID)...)
	edit := tgbotapi.NewEditMessageTextAndMarkup(chatID, msgID, acText(state, d, footer), kb)
	if _, err := b.api.Send(edit); err != nil && !strings.Contains(err.Error(), "message is not modified") {
		b.log.Error("edit ac panel", "err", b.errText(err))
	}
}

func (b *Bot) askTemperature(chatID int64, panelID int, homeID, ref, state string, d acDraft) {
	lim := b.tempRangeOf(homeID, ref)
	b.ask(chatID, panelID, homeID, tempQuestion(lim), "например, 24", func(m *tgbotapi.Message) bool {
		t, ok := parseTemp(m.Text, lim)
		if !ok {
			b.reply(m.Chat.ID, tempRetry(lim))
			return false
		}
		d.Target = t
		b.editACPanel(m.Chat.ID, panelID, homeID, ref, state, d, "")
		return true
	})
}

func tempQuestion(lim tempRange) string {
	return fmt.Sprintf("Введите температуру от %d до %d °C ответом на это сообщение.", lim.min, lim.max)
}

func tempRetry(lim tempRange) string {
	return fmt.Sprintf("Нужно число от %d до %d. Ответьте на сообщение ещё раз.", lim.min, lim.max)
}

// parseTemp accepts "24", "24°", "24 °C".
func parseTemp(s string, lim tempRange) (int, bool) {
	s = strings.TrimSpace(strings.TrimRight(strings.TrimSpace(s), "°CcС "))
	t, err := strconv.Atoi(s)
	if err != nil || t < lim.min || t > lim.max {
		return 0, false
	}
	return t, true
}
