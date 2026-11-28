package bot

import (
	"context"
	"fmt"
	"strings"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"

	"github.com/srgkharkov/domovoy_alert_bot/internal/home"
)

// Light panel for homes implementing home.Switcher (Tuya/eWeLink/ConnectLife).
// Callback data: "hs:<homeID>|<ref>" toggles, "hs:<homeID>|" redraws; ref is
// a short hash of the switch ID (callback data is limited to 64 bytes).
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
		if s.Settings {
			// Air conditioner: open its settings in place.
			rows = append(rows, tgbotapi.NewInlineKeyboardRow(tgbotapi.NewInlineKeyboardButtonData(
				icon+" "+s.Label+" ⚙️", openACData(homeID, s.ID))))
			continue
		}
		rows = append(rows, tgbotapi.NewInlineKeyboardRow(tgbotapi.NewInlineKeyboardButtonData(
			icon+" "+s.Label, callbackHomeSwitchPrefix+homeID+"|"+climateRef(s.ID))))
	}
	rows = append(rows, tgbotapi.NewInlineKeyboardRow(
		tgbotapi.NewInlineKeyboardButtonData("🔄 Обновить", callbackHomeSwitchPrefix+homeID+"|")))
	return tgbotapi.NewInlineKeyboardMarkup(rows...)
}

// switchTimeout bounds one toggle attempt, including verification
// (ConnectLife waits 15 s before checking).
const switchTimeout = 60 * time.Second

// handleHomeSwitchCallback toggles a switch. The command runs in the
// background: some clouds need tens of seconds to confirm, and the update
// loop must not stall. The panel shows "⏳" first, then the outcome.
func (b *Bot) handleHomeSwitchCallback(ctx context.Context, q *tgbotapi.CallbackQuery) {
	chatID, msgID := q.Message.Chat.ID, q.Message.MessageID
	homeID, ref, ok := strings.Cut(strings.TrimPrefix(q.Data, callbackHomeSwitchPrefix), "|")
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
	if ref == "" {
		b.answerCallback(q.ID, "🔄")
		b.editHomeLight(chatID, msgID, h, switches, "")
		return
	}

	idx := -1
	for i, s := range switches {
		if climateRef(s.ID) == ref {
			idx = i
		}
	}
	if idx < 0 {
		b.answerCallback(q.ID, "⚠️ Устройство не в сети")
		return
	}
	switchID := switches[idx].ID
	key := homeID + "|" + switchID
	if _, busy := b.inflight.LoadOrStore(key, true); busy {
		b.answerCallback(q.ID, "⏳ Команда уже выполняется")
		return
	}

	turnOn := !switches[idx].On
	label := switches[idx].Label
	who := displayName(q.From)
	verb, verbing := "выключил(а)", "выключает"
	if turnOn {
		verb, verbing = "включил(а)", "включает"
	}
	b.log.Info("switch", "home", homeID, "id", switchID, "on", turnOn, "chat", chatID, "user", q.From.UserName)
	b.answerCallback(q.ID, "⏳ Отправляю команду")
	b.editHomeLight(chatID, msgID, h, switches, fmt.Sprintf("%s %s %s: %s ⏳", time.Now().Format("15:04"), who, verbing, label))

	go b.runSwitchJob(sw, h, switchID, turnOn, label, who, verb, chatID, msgID, key)
}

// runSwitchJob executes a toggle in the background with retries.
func (b *Bot) runSwitchJob(sw home.Switcher, h home.Home, switchID string, turnOn bool,
	label, who, verb string, chatID int64, msgID int, key string) {
	action := "выключить " + label
	if turnOn {
		action = "включить " + label
	}
	b.runJob(jobSpec{
		homeID: h.ID(), chatID: chatID, msgID: msgID, key: key,
		device:  label,
		action:  func() string { return action },
		done:    func() string { return fmt.Sprintf("%s %s: %s", who, verb, label) },
		attempt: func(ctx context.Context) error { return sw.SetSwitch(ctx, switchID, turnOn) },
		render: func(ctx context.Context, footer string, confirmed bool) {
			id := ""
			if confirmed {
				id = switchID
			}
			b.refreshHomeLight(ctx, sw, h, chatID, msgID, footer, id, turnOn)
		},
	})
}

// refreshHomeLight re-reads switches and redraws the panel. confirmedID, if
// set, is a switch whose new state on was just confirmed: it is shown so even
// if the cloud still reports the old value for a moment.
func (b *Bot) refreshHomeLight(ctx context.Context, sw home.Switcher, h home.Home, chatID int64, msgID int,
	footer, confirmedID string, on bool) {
	switches, err := sw.Switches(ctx)
	if err != nil {
		b.log.Error("reload switches", "home", h.ID(), "err", err)
		return
	}
	for i := range switches {
		if confirmedID != "" && switches[i].ID == confirmedID {
			switches[i].On = on
		}
	}
	b.editHomeLight(chatID, msgID, h, switches, footer)
}

func (b *Bot) editHomeLight(chatID int64, msgID int, h home.Home, switches []home.Switch, footer string) {
	kb := homeLightKeyboard(h.ID(), switches)
	kb.InlineKeyboard = append(kb.InlineKeyboard, b.cancelRows(chatID, msgID)...)
	edit := tgbotapi.NewEditMessageTextAndMarkup(chatID, msgID, homeLightText(h.Name(), footer), kb)
	if _, err := b.api.Send(edit); err != nil && !strings.Contains(err.Error(), "message is not modified") {
		b.log.Error("edit light panel", "err", b.errText(err))
	}
}
