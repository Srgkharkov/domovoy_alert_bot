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

// switchTimeout bounds one toggle attempt, including verification
// (ConnectLife waits 15 s before checking).
const switchTimeout = 60 * time.Second

// handleHomeSwitchCallback toggles a switch. The command runs in the
// background: some clouds need tens of seconds to confirm, and the update
// loop must not stall. The panel shows "⏳" first, then the outcome.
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
	if switchID == "" {
		b.answerCallback(q.ID, "🔄")
		b.editHomeLight(chatID, msgID, h, switches, "")
		return
	}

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

// runSwitchJob executes a toggle in the background. Unreachable devices are
// retried every retryEvery for retryFor, with a cancel button on the panel.
func (b *Bot) runSwitchJob(sw home.Switcher, h home.Home, switchID string, turnOn bool,
	label, who, verb string, chatID int64, msgID int, key string) {
	defer b.inflight.Delete(key)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	action := "выключить "
	if turnOn {
		action = "включить "
	}
	job := &retryJob{homeID: h.ID(), chatID: chatID, msgID: msgID, label: action + label, cancel: cancel}
	b.addJob(job)
	defer b.jobs.Delete(job.id)

	attempt := func(ctx context.Context) error {
		actx, acancel := context.WithTimeout(ctx, switchTimeout)
		defer acancel()
		err := sw.SetSwitch(actx, switchID, turnOn)
		if err != nil {
			b.log.Warn("set switch attempt", "home", h.ID(), "id", switchID, "err", err)
		}
		return err
	}
	waiting := func(n int, until time.Time) {
		b.refreshHomeLight(ctx, sw, h, chatID, msgID, fmt.Sprintf(
			"⏳ %s не отвечает (попытка %d). Продолжаю раз в %s до %s.",
			label, n, humanDuration(b.retryEvery), until.Format("15:04")), "", false)
	}
	outcome, err := runRetry(ctx, attempt, b.retryEvery, b.retryFor, time.Now, waiting)
	job.stopped.Store(true)

	now := time.Now().Format("15:04")
	var footer string
	switch outcome {
	case retryDone:
		footer = fmt.Sprintf("%s %s %s: %s ✅", now, who, verb, label)
	case retryCancelled:
		by, _ := job.cancelledBy.Load().(string)
		footer = fmt.Sprintf("%s ✖ %s отменил(а) команду: %s", now, by, job.label)
	case retryTimedOut:
		footer = fmt.Sprintf("%s ⚠️ %s так и не ответил за %s. Команда не выполнена.", now, label, humanDuration(b.retryFor))
	default:
		footer = fmt.Sprintf("%s ⚠️ Не удалось переключить: %s", now, label)
	}
	b.log.Info("switch job finished", "home", h.ID(), "id", switchID, "outcome", outcome, "err", err)

	// Fresh context: the job context may be cancelled.
	rctx, rcancel := context.WithTimeout(context.Background(), switchTimeout)
	defer rcancel()
	confirmed := ""
	if outcome == retryDone {
		confirmed = switchID
	}
	b.refreshHomeLight(rctx, sw, h, chatID, msgID, footer, confirmed, turnOn)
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

func humanDuration(d time.Duration) string {
	switch {
	case d == time.Minute:
		return "минуту"
	case d == time.Hour:
		return "час"
	case d%time.Hour == 0:
		return fmt.Sprintf("%d ч", int(d.Hours()))
	case d%time.Minute == 0:
		return fmt.Sprintf("%d мин", int(d.Minutes()))
	}
	return d.String()
}

func (b *Bot) editHomeLight(chatID int64, msgID int, h home.Home, switches []home.Switch, footer string) {
	kb := homeLightKeyboard(h.ID(), switches)
	kb.InlineKeyboard = append(kb.InlineKeyboard, b.cancelRows(chatID, msgID)...)
	edit := tgbotapi.NewEditMessageTextAndMarkup(chatID, msgID, homeLightText(h.Name(), footer), kb)
	if _, err := b.api.Send(edit); err != nil && !strings.Contains(err.Error(), "message is not modified") {
		b.log.Error("edit light panel", "err", b.errText(err))
	}
}
