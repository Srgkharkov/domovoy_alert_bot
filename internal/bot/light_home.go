package bot

import (
	"context"
	"fmt"
	"strings"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"

	"github.com/srgkharkov/domovoy_alert_bot/internal/home"
)

// Light panel for homes implementing home.Switcher (Tuya/eWeLink).
// Callback data: "hs:<homeID>|<switchID>" toggles, "hs:<homeID>|" redraws.
// The Aqara home keeps its own panel (light.go) with channel names.
const callbackHomeSwitchPrefix = "hs:"

// cmdLightHome shows the light panel of one home.
func (b *Bot) cmdLightHome(ctx context.Context, chatID int64, h home.Home) {
	if h.ID() == home.AqaraID {
		b.cmdLight(ctx, chatID)
		return
	}
	sw, ok := h.(home.Switcher)
	if !ok {
		b.reply(chatID, fmt.Sprintf("🏠 %s: выключателей нет.", h.Name()))
		return
	}
	switches, err := sw.Switches(ctx)
	if err != nil {
		b.replyError(chatID, err)
		return
	}
	if len(switches) == 0 {
		b.reply(chatID, fmt.Sprintf("🏠 %s: нет доступных выключателей (или все не в сети).", h.Name()))
		return
	}
	msg := tgbotapi.NewMessage(chatID, homeLightText(h.Name(), ""))
	msg.ReplyMarkup = homeLightKeyboard(h.ID(), switches)
	if _, err := b.api.Send(msg); err != nil {
		b.log.Error("send light panel", "err", b.errText(err))
	}
}

func homeLightText(homeName, footer string) string {
	text := "💡 " + homeName + "\n🟡 включено · ⚫ выключено"
	if footer != "" {
		text += "\n\n" + footer
	}
	return text
}

func homeLightKeyboard(homeID string, switches []home.Switch) tgbotapi.InlineKeyboardMarkup {
	rows := make([][]tgbotapi.InlineKeyboardButton, 0, len(switches)+1)
	for _, s := range switches {
		icon := "⚫"
		if s.On {
			icon = "🟡"
		}
		rows = append(rows, tgbotapi.NewInlineKeyboardRow(tgbotapi.NewInlineKeyboardButtonData(
			icon+" "+s.Label, callbackHomeSwitchPrefix+homeID+"|"+s.ID)))
	}
	rows = append(rows, tgbotapi.NewInlineKeyboardRow(
		tgbotapi.NewInlineKeyboardButtonData("🔄 Обновить", callbackHomeSwitchPrefix+homeID+"|")))
	return tgbotapi.NewInlineKeyboardMarkup(rows...)
}

// handleHomeSwitchCallback toggles a switch and redraws the panel in place.
func (b *Bot) handleHomeSwitchCallback(ctx context.Context, q *tgbotapi.CallbackQuery) {
	chatID, msgID := q.Message.Chat.ID, q.Message.MessageID
	homeID, switchID, ok := strings.Cut(strings.TrimPrefix(q.Data, callbackHomeSwitchPrefix), "|")
	if !ok || !b.hasHome(chatID, homeID) {
		b.answerCallback(q.ID, "⛔ Нет доступа к этому дому")
		return
	}
	h := b.byID[homeID]
	sw, ok := h.(home.Switcher)
	if !ok {
		b.answerCallback(q.ID, "")
		return
	}

	switches, err := sw.Switches(ctx)
	if err != nil {
		b.answerCallback(q.ID, "⚠️ Не удалось получить состояние")
		b.log.Error("load switches", "home", homeID, "err", err)
		return
	}

	footer := ""
	if switchID == "" {
		b.answerCallback(q.ID, "🔄")
	} else {
		// Toggle relative to the fresh state: the panel may be stale.
		idx := -1
		for i, s := range switches {
			if s.ID == switchID {
				idx = i
			}
		}
		if idx < 0 {
			b.answerCallback(q.ID, "⚠️ Устройство не в сети")
			return
		}
		turnOn := !switches[idx].On
		b.log.Info("switch", "home", homeID, "id", switchID, "on", turnOn, "chat", chatID, "user", q.From.UserName)
		if err := sw.SetSwitch(ctx, switchID, turnOn); err != nil {
			b.answerCallback(q.ID, "⚠️ Не удалось переключить")
			b.log.Error("set switch", "home", homeID, "id", switchID, "err", err)
			return
		}
		b.answerCallback(q.ID, "✅ Готово")
		// The cloud may report the old value for a moment; trust what we wrote.
		switches[idx].On = turnOn
		verb := "выключил(а)"
		if turnOn {
			verb = "включил(а)"
		}
		footer = fmt.Sprintf("%s %s %s: %s", time.Now().Format("15:04"), displayName(q.From), verb, switches[idx].Label)
	}

	edit := tgbotapi.NewEditMessageTextAndMarkup(chatID, msgID, homeLightText(h.Name(), footer), homeLightKeyboard(homeID, switches))
	if _, err := b.api.Send(edit); err != nil && !strings.Contains(err.Error(), "message is not modified") {
		b.log.Error("edit light panel", "err", b.errText(err))
	}
}
