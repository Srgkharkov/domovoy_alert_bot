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

// Air conditioner panel (/ac). Callback data: "ac:<homeID>|<ref>|<op>", where
// ref is a short hash of the climate ID (Telegram limits callback data to
// 64 bytes, ConnectLife IDs alone are 44) and op is:
//
//	r       redraw
//	p0, p1  power off/on
//	m<mode> set mode (home.ModeCool, ...)
//	t<n>    set the set point to n °C (absolute, so repeated taps do not add up)
const callbackACPrefix = "ac:"

// climateRef is a short stable reference to a device ID for callback data.
func climateRef(id string) string {
	sum := sha256.Sum256([]byte(id))
	return hex.EncodeToString(sum[:4])
}

// cmdAC sends one panel per air conditioner of the home.
func (b *Bot) cmdAC(ctx context.Context, chatID int64, h home.Home) {
	cl, ok := h.(home.Climater)
	if !ok {
		b.reply(chatID, fmt.Sprintf("🏠 %s: кондиционеров нет.", h.Name()))
		return
	}
	list, err := cl.Climates(ctx)
	if err != nil {
		b.replyError(chatID, err)
		return
	}
	if len(list) == 0 {
		b.reply(chatID, fmt.Sprintf("🏠 %s: кондиционеров нет.", h.Name()))
		return
	}
	for _, c := range list {
		msg := tgbotapi.NewMessage(chatID, acText(h.Name(), c, ""))
		msg.ReplyMarkup = acKeyboard(h.ID(), c)
		if _, err := b.api.Send(msg); err != nil {
			b.log.Error("send ac panel", "err", b.errText(err))
		}
	}
}

func acText(homeName string, c home.Climate, footer string) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "%s — %s\n", c.Name, homeName)
	if c.On {
		sb.WriteString("Питание: 🟢 включён")
	} else {
		sb.WriteString("Питание: ⚫ выключен")
	}
	if !c.Online {
		sb.WriteString(" · 📵 нет связи, показано последнее известное")
	}
	fmt.Fprintf(&sb, "\nРежим: %s\nУставка: %s °C", home.ModeLabel(c.Mode), formatNum(c.Target, 0))
	if c.HasRoom {
		fmt.Fprintf(&sb, " · в комнате %s °C", formatNum(c.Room, 0))
	}
	if footer != "" {
		sb.WriteString("\n\n" + footer)
	}
	return sb.String()
}

var modeIcons = map[string]string{
	home.ModeCool: "❄️", home.ModeHeat: "🔥", home.ModeDry: "💧", home.ModeFan: "💨", home.ModeAuto: "🅰️",
}

func acKeyboard(homeID string, c home.Climate) tgbotapi.InlineKeyboardMarkup {
	data := func(op string) string { return callbackACPrefix + homeID + "|" + climateRef(c.ID) + "|" + op }
	power := tgbotapi.NewInlineKeyboardButtonData("⏻ Включить", data("p1"))
	if c.On {
		power = tgbotapi.NewInlineKeyboardButtonData("⏻ Выключить", data("p0"))
	}
	rows := [][]tgbotapi.InlineKeyboardButton{{power}}

	var temp []tgbotapi.InlineKeyboardButton
	if c.Target-1 >= c.Min {
		temp = append(temp, tgbotapi.NewInlineKeyboardButtonData(
			fmt.Sprintf("− 1° (%s)", formatNum(c.Target-1, 0)), data("t"+strconv.Itoa(int(c.Target-1)))))
	}
	if c.Target+1 <= c.Max {
		temp = append(temp, tgbotapi.NewInlineKeyboardButtonData(
			fmt.Sprintf("+ 1° (%s)", formatNum(c.Target+1, 0)), data("t"+strconv.Itoa(int(c.Target+1)))))
	}
	if len(temp) > 0 {
		rows = append(rows, temp)
	}

	var modes []tgbotapi.InlineKeyboardButton
	for _, m := range home.Modes {
		label := modeIcons[m]
		if m == c.Mode {
			label = "✓" + label
		}
		modes = append(modes, tgbotapi.NewInlineKeyboardButtonData(label, data("m"+m)))
	}
	rows = append(rows, modes,
		tgbotapi.NewInlineKeyboardRow(tgbotapi.NewInlineKeyboardButtonData("🔄 Обновить", data("r"))))
	return tgbotapi.NewInlineKeyboardMarkup(rows...)
}

// parseACOp turns an op into a change; ok is false for unknown ops.
func parseACOp(op string, c home.Climate) (home.ClimateChange, bool) {
	var ch home.ClimateChange
	switch {
	case op == "p0" || op == "p1":
		on := op == "p1"
		ch.Power = &on
	case strings.HasPrefix(op, "m"):
		m := op[1:]
		if _, known := modeIcons[m]; !known {
			return ch, false
		}
		ch.Mode = m
	case strings.HasPrefix(op, "t"):
		n, err := strconv.Atoi(op[1:])
		if err != nil || float64(n) < c.Min || float64(n) > c.Max {
			return ch, false
		}
		t := float64(n)
		ch.Target = &t
	default:
		return ch, false
	}
	return ch, true
}

// applyChange shows the expected state after a confirmed change.
func applyChange(c home.Climate, ch home.ClimateChange) home.Climate {
	if ch.Power != nil {
		c.On = *ch.Power
	}
	if ch.Mode != "" {
		c.Mode = ch.Mode
	}
	if ch.Target != nil {
		c.Target = *ch.Target
	}
	return c
}

func (b *Bot) handleACCallback(ctx context.Context, q *tgbotapi.CallbackQuery) {
	chatID, msgID := q.Message.Chat.ID, q.Message.MessageID
	parts := strings.SplitN(strings.TrimPrefix(q.Data, callbackACPrefix), "|", 3)
	if len(parts) != 3 || !b.hasHome(chatID, parts[0]) {
		b.answerCallback(q.ID, "⛔ Нет доступа к этому дому")
		return
	}
	homeID, ref, op := parts[0], parts[1], parts[2]
	h := b.byID[homeID]
	cl, ok := h.(home.Climater)
	if !ok {
		b.answerCallback(q.ID, "")
		return
	}
	c, err := findClimate(ctx, cl, ref)
	if err != nil {
		b.answerCallback(q.ID, "⚠️ Не удалось получить состояние")
		b.log.Error("load climates", "home", homeID, "err", err)
		return
	}
	if c == nil {
		b.answerCallback(q.ID, "⚠️ Кондиционер не найден, отправьте /ac заново")
		return
	}
	if op == "r" {
		b.answerCallback(q.ID, "🔄")
		b.editAC(chatID, msgID, h, *c, "")
		return
	}
	ch, ok := parseACOp(op, *c)
	if !ok {
		b.answerCallback(q.ID, "")
		return
	}
	key := homeID + "|" + c.ID
	if _, busy := b.inflight.LoadOrStore(key, true); busy {
		b.answerCallback(q.ID, "⏳ Команда уже выполняется")
		return
	}
	who, what := displayName(q.From), ch.Describe()
	b.log.Info("ac command", "home", homeID, "id", c.ID, "change", what, "chat", chatID, "user", q.From.UserName)
	b.answerCallback(q.ID, "⏳ Отправляю команду")
	b.editAC(chatID, msgID, h, *c, fmt.Sprintf("⏳ %s: %s…", who, what))

	climateID, name := c.ID, c.Name
	go b.runJob(jobSpec{
		homeID: homeID, chatID: chatID, msgID: msgID, key: key,
		device: name, action: what + " — " + name, done: fmt.Sprintf("%s: %s", who, what),
		attempt: func(ctx context.Context) error { return cl.SetClimate(ctx, climateID, ch) },
		render: func(ctx context.Context, footer string, confirmed bool) {
			fresh, err := findClimate(ctx, cl, ref)
			if err != nil || fresh == nil {
				fresh = c
			}
			state := *fresh
			if confirmed {
				// The cloud may still report the old values for a moment.
				state = applyChange(state, ch)
			}
			b.editAC(chatID, msgID, h, state, footer)
		},
	})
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

func (b *Bot) editAC(chatID int64, msgID int, h home.Home, c home.Climate, footer string) {
	kb := acKeyboard(h.ID(), c)
	kb.InlineKeyboard = append(kb.InlineKeyboard, b.cancelRows(chatID, msgID)...)
	edit := tgbotapi.NewEditMessageTextAndMarkup(chatID, msgID, acText(h.Name(), c, footer), kb)
	if _, err := b.api.Send(edit); err != nil && !strings.Contains(err.Error(), "message is not modified") {
		b.log.Error("edit ac panel", "err", b.errText(err))
	}
}
