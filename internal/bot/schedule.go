package bot

import (
	"context"
	"fmt"
	"strings"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"

	"github.com/srgkharkov/domovoy_alert_bot/internal/home"
	"github.com/srgkharkov/domovoy_alert_bot/internal/schedule"
)

// Daily scenarios (/schedule): "at 00:00 turn the AC on, heat, 30 °C".
// At the time, the bot posts a message to the chat where the scenario was
// created and runs the command like a manual one: verified, retried every
// minute for an hour, with a cancel button.
//
// Callback data:
//
//	sc:l|<homeID>          list            sc:n|<homeID>       pick a device
//	sc:d|<homeID>|<ref>    create          sc:i|<id>           scenario card
//	sc:a|<id>|<0|1>        switch action   sc:t|<id>           ask the time
//	sc:x|<id>              pause/resume    sc:e|<id>           edit the action
//	sc:r|<id>              run now         sc:del|<id>, sc:dd|<id>  delete (confirm)
//	se:<id>|<draft>|<op>   AC editor: draft ops (see editDraft), e type, v save
const (
	callbackSchedPrefix  = "sc:"
	callbackSchedEditPfx = "se:"
	// schedWindow: a scenario missed (bot restarted) still runs this long after its time.
	schedWindow = time.Hour
	schedTick   = 20 * time.Second
)

// EnableSchedule turns on scenarios. locs maps home IDs to their time zones;
// other homes use def.
func (b *Bot) EnableSchedule(store *schedule.Store, locs map[string]*time.Location, def *time.Location) {
	b.sched, b.locs, b.defLoc = store, locs, def
}

func (b *Bot) homeLoc(homeID string) *time.Location {
	if l, ok := b.locs[homeID]; ok {
		return l
	}
	return b.defLoc
}

// runScheduler starts due scenarios until ctx is cancelled.
func (b *Bot) runScheduler(ctx context.Context) {
	t := time.NewTicker(schedTick)
	defer t.Stop()
	for {
		for _, sc := range b.sched.List("") {
			key, due := schedule.Due(sc, time.Now(), b.homeLoc(sc.HomeID), schedWindow)
			if !due {
				continue
			}
			// Mark first, so a crash or a slow run never starts it twice a day.
			sc, err := b.sched.Update(sc.ID, func(s *schedule.Scenario) { s.LastRun = key })
			if err != nil {
				b.log.Error("save scenario run", "id", sc.ID, "err", err)
				continue
			}
			b.log.Info("scenario due", "id", sc.ID, "home", sc.HomeID, "time", sc.Time)
			go b.runScenario(sc, "⏰ "+sc.Time)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// describeAction renders a scenario action, e.g. "🟢 включить · 🔥 тепло · 30 °C".
func describeAction(a schedule.Action) string {
	if a.Kind == schedule.KindClimate {
		return actionDraft(a).describe()
	}
	if a.On {
		return "🟢 включить"
	}
	return "⚫ выключить"
}

func actionDraft(a schedule.Action) acDraft {
	return acDraft{On: a.On, Mode: a.Mode, Target: a.Target}
}

// runScenario posts a status message and executes the action in the background.
func (b *Bot) runScenario(sc schedule.Scenario, trigger string) {
	h, ok := b.byID[sc.HomeID]
	if !ok {
		b.log.Error("scenario home not found", "id", sc.ID, "home", sc.HomeID)
		return
	}
	header := fmt.Sprintf("%s — %s\n%s: %s", trigger, h.Name(), sc.Action.Device, describeAction(sc.Action))
	sent, err := b.api.Send(tgbotapi.NewMessage(sc.ChatID, header+"\n\n⏳ Выполняю…"))
	if err != nil {
		b.log.Error("send scenario status", "id", sc.ID, "err", b.errText(err))
		return
	}
	key := "sc|" + sc.ID
	if _, busy := b.inflight.LoadOrStore(key, true); busy {
		b.editText(sc.ChatID, sent.MessageID, header+"\n\n⚠️ Предыдущий запуск ещё выполняется.", nil)
		return
	}
	a := sc.Action
	b.runJob(jobSpec{
		homeID: sc.HomeID, chatID: sc.ChatID, msgID: sent.MessageID, key: key,
		device: a.Device,
		action: func() string { return describeAction(a) + " — " + a.Device },
		done:   func() string { return fmt.Sprintf("%s: %s", a.Device, describeAction(a)) },
		attempt: func(ctx context.Context) error {
			return b.applyAction(ctx, h, a)
		},
		render: func(_ context.Context, footer string, _ bool) {
			kb := tgbotapi.InlineKeyboardMarkup{InlineKeyboard: b.cancelRows(sc.ChatID, sent.MessageID)}
			b.editText(sc.ChatID, sent.MessageID, header+"\n\n"+footer, &kb)
		},
	})
}

// applyAction finds the device (IDs may change order between reads, so it is
// looked up by ref every time) and sends the command.
func (b *Bot) applyAction(ctx context.Context, h home.Home, a schedule.Action) error {
	switch a.Kind {
	case schedule.KindClimate:
		cl, ok := h.(home.Climater)
		if !ok {
			return fmt.Errorf("home %s has no air conditioners", h.ID())
		}
		c, err := findClimate(ctx, cl, a.Ref)
		if err != nil {
			return err
		}
		if c == nil {
			return home.ErrOffline // not listed right now: the cloud is flaky
		}
		return cl.SetClimate(ctx, c.ID, actionDraft(a).change())
	case schedule.KindSwitch:
		sw, ok := h.(home.Switcher)
		if !ok {
			return fmt.Errorf("home %s has no switches", h.ID())
		}
		list, err := sw.Switches(ctx)
		if err != nil {
			return err
		}
		for _, s := range list {
			if climateRef(s.ID) == a.Ref {
				return sw.SetSwitch(ctx, s.ID, a.On)
			}
		}
		return home.ErrOffline // offline devices are not listed
	}
	return fmt.Errorf("unknown action %q", a.Kind)
}

// cmdSchedule shows the scenarios of a home.
func (b *Bot) cmdSchedule(_ context.Context, chatID int64, h home.Home) {
	if b.sched == nil {
		b.reply(chatID, "Расписание не настроено.")
		return
	}
	text, kb := b.scheduleList(h)
	msg := tgbotapi.NewMessage(chatID, text)
	msg.ReplyMarkup = kb
	if _, err := b.api.Send(msg); err != nil {
		b.log.Error("send schedule", "err", b.errText(err))
	}
}

func (b *Bot) scheduleList(h home.Home) (string, tgbotapi.InlineKeyboardMarkup) {
	list := b.sched.List(h.ID())
	var sb strings.Builder
	fmt.Fprintf(&sb, "⏰ Расписание — %s\nВремя местное: %s\n", h.Name(), b.homeLoc(h.ID()))
	var rows [][]tgbotapi.InlineKeyboardButton
	if len(list) == 0 {
		sb.WriteString("\nСценариев пока нет.")
	}
	for _, sc := range list {
		line := scenarioLine(sc)
		sb.WriteString("\n" + line)
		rows = append(rows, tgbotapi.NewInlineKeyboardRow(tgbotapi.NewInlineKeyboardButtonData(line, callbackSchedPrefix+"i|"+sc.ID)))
	}
	rows = append(rows, tgbotapi.NewInlineKeyboardRow(tgbotapi.NewInlineKeyboardButtonData("➕ Добавить", callbackSchedPrefix+"n|"+h.ID())))
	return sb.String(), tgbotapi.NewInlineKeyboardMarkup(rows...)
}

func scenarioLine(sc schedule.Scenario) string {
	status, at := "✅", sc.Time
	if !sc.Enabled {
		status = "⏸"
	}
	if at == "" {
		status, at = "⚠️", "--:--"
	}
	return fmt.Sprintf("%s %s %s: %s", status, at, sc.Action.Device, describeAction(sc.Action))
}

func (b *Bot) scenarioCard(sc schedule.Scenario) (string, tgbotapi.InlineKeyboardMarkup) {
	h := b.byID[sc.HomeID]
	var sb strings.Builder
	fmt.Fprintf(&sb, "⏰ Сценарий — %s\n\n", h.Name())
	if sc.Time == "" {
		sb.WriteString("Время: не задано\n")
	} else {
		fmt.Fprintf(&sb, "Каждый день в %s (%s)\n", sc.Time, b.homeLoc(sc.HomeID))
	}
	fmt.Fprintf(&sb, "%s: %s\n", sc.Action.Device, describeAction(sc.Action))
	if sc.Enabled {
		sb.WriteString("Статус: ✅ включён")
	} else {
		sb.WriteString("Статус: ⏸ на паузе")
	}
	if sc.LastRun != "" {
		fmt.Fprintf(&sb, "\nПоследний запуск: %s", sc.LastRun)
	}
	d := func(op string) string { return callbackSchedPrefix + op + "|" + sc.ID }
	pause := tgbotapi.NewInlineKeyboardButtonData("⏸ Пауза", d("x"))
	if !sc.Enabled {
		pause = tgbotapi.NewInlineKeyboardButtonData("▶️ Включить", d("x"))
	}
	kb := tgbotapi.NewInlineKeyboardMarkup(
		tgbotapi.NewInlineKeyboardRow(
			tgbotapi.NewInlineKeyboardButtonData("🕐 Время", d("t")),
			tgbotapi.NewInlineKeyboardButtonData("⚙️ Действие", d("e")),
		),
		tgbotapi.NewInlineKeyboardRow(pause, tgbotapi.NewInlineKeyboardButtonData("🚀 Выполнить сейчас", d("r"))),
		tgbotapi.NewInlineKeyboardRow(
			tgbotapi.NewInlineKeyboardButtonData("🗑 Удалить", d("del")),
			tgbotapi.NewInlineKeyboardButtonData("← К списку", callbackSchedPrefix+"l|"+sc.HomeID),
		),
	)
	return sb.String(), kb
}

// schedDevice is a device a scenario can control.
type schedDevice struct {
	ref, name, kind string
	climate         *home.Climate
}

func (b *Bot) schedDevices(ctx context.Context, h home.Home) ([]schedDevice, error) {
	var out []schedDevice
	if cl, ok := h.(home.Climater); ok {
		list, err := cl.Climates(ctx)
		if err != nil {
			return nil, err
		}
		for _, c := range list {
			ref := climateRef(c.ID)
			b.rememberACRange(h.ID(), ref, c)
			out = append(out, schedDevice{ref: ref, name: home.ModeIcon(c.Mode) + " " + c.Name, kind: schedule.KindClimate, climate: &c})
		}
	}
	if sw, ok := h.(home.Switcher); ok {
		list, err := sw.Switches(ctx)
		if err != nil {
			return nil, err
		}
		for _, s := range list {
			if !s.Settings { // air conditioners are listed above
				out = append(out, schedDevice{ref: climateRef(s.ID), name: s.Label, kind: schedule.KindSwitch})
			}
		}
	}
	return out, nil
}

func (b *Bot) handleScheduleCallback(ctx context.Context, q *tgbotapi.CallbackQuery) {
	chatID, msgID := q.Message.Chat.ID, q.Message.MessageID
	if b.sched == nil {
		b.answerCallback(q.ID, "")
		return
	}
	parts := strings.Split(strings.TrimPrefix(q.Data, callbackSchedPrefix), "|")
	op := parts[0]
	arg := func(i int) string {
		if i < len(parts) {
			return parts[i]
		}
		return ""
	}

	// Ops addressed by home.
	if op == "l" || op == "n" || op == "d" {
		homeID := arg(1)
		h, ok := b.byID[homeID]
		if !ok || !b.hasHome(chatID, homeID) {
			b.answerCallback(q.ID, "⛔ Нет доступа к этому дому")
			return
		}
		switch op {
		case "l":
			b.answerCallback(q.ID, "")
			text, kb := b.scheduleList(h)
			b.editText(chatID, msgID, text, &kb)
		case "n":
			devs, err := b.schedDevices(ctx, h)
			if err != nil {
				b.answerCallback(q.ID, "⚠️ Не удалось получить устройства")
				b.log.Error("schedule devices", "home", homeID, "err", err)
				return
			}
			b.answerCallback(q.ID, "")
			var rows [][]tgbotapi.InlineKeyboardButton
			for _, d := range devs {
				rows = append(rows, tgbotapi.NewInlineKeyboardRow(tgbotapi.NewInlineKeyboardButtonData(
					d.name, callbackSchedPrefix+"d|"+homeID+"|"+d.ref)))
			}
			rows = append(rows, tgbotapi.NewInlineKeyboardRow(tgbotapi.NewInlineKeyboardButtonData("← К списку", callbackSchedPrefix+"l|"+homeID)))
			kb := tgbotapi.NewInlineKeyboardMarkup(rows...)
			b.editText(chatID, msgID, fmt.Sprintf("⏰ Новый сценарий — %s\nВыберите устройство (показаны устройства на связи):", h.Name()), &kb)
		case "d":
			b.createScenario(ctx, q, h, arg(2))
		}
		return
	}

	// Ops addressed by scenario.
	sc, ok := b.sched.Get(arg(1))
	if !ok {
		b.answerCallback(q.ID, "Сценарий не найден")
		return
	}
	if !b.hasHome(chatID, sc.HomeID) {
		b.answerCallback(q.ID, "⛔ Нет доступа к этому дому")
		return
	}
	switch op {
	case "i":
		b.answerCallback(q.ID, "")
	case "a":
		on := arg(2) == "1"
		sc, _ = b.sched.Update(sc.ID, func(s *schedule.Scenario) { s.Action.On = on })
		b.answerCallback(q.ID, "")
		if sc.Time == "" {
			b.askScenarioTime(chatID, msgID, sc)
		}
	case "t":
		b.answerCallback(q.ID, "")
		b.askScenarioTime(chatID, msgID, sc)
		return
	case "x":
		sc, _ = b.sched.Update(sc.ID, func(s *schedule.Scenario) { s.Enabled = !s.Enabled && s.Time != "" })
		b.answerCallback(q.ID, "")
	case "e":
		b.answerCallback(q.ID, "")
		if sc.Action.Kind == schedule.KindClimate {
			b.editScenarioClimate(chatID, msgID, sc, actionDraft(sc.Action))
		} else {
			b.editSwitchAction(chatID, msgID, sc)
		}
		return
	case "r":
		b.answerCallback(q.ID, "🚀 Запускаю")
		b.log.Info("scenario run now", "id", sc.ID, "chat", chatID, "user", q.From.UserName)
		run := sc
		run.ChatID = chatID
		go b.runScenario(run, "🚀 Запуск вручную ("+displayName(q.From)+")")
	case "del":
		b.answerCallback(q.ID, "")
		kb := tgbotapi.NewInlineKeyboardMarkup(tgbotapi.NewInlineKeyboardRow(
			tgbotapi.NewInlineKeyboardButtonData("🗑 Да, удалить", callbackSchedPrefix+"dd|"+sc.ID),
			tgbotapi.NewInlineKeyboardButtonData("Отмена", callbackSchedPrefix+"i|"+sc.ID),
		))
		b.editText(chatID, msgID, "Удалить сценарий?\n"+scenarioLine(sc), &kb)
		return
	case "dd":
		if err := b.sched.Delete(sc.ID); err != nil {
			b.log.Error("delete scenario", "err", err)
		}
		b.log.Info("scenario deleted", "id", sc.ID, "user", q.From.UserName)
		b.answerCallback(q.ID, "🗑 Удалён")
		text, kb := b.scheduleList(b.byID[sc.HomeID])
		b.editText(chatID, msgID, text, &kb)
		return
	default:
		b.answerCallback(q.ID, "")
		return
	}
	text, kb := b.scenarioCard(sc)
	b.editText(chatID, msgID, text, &kb)
}

// createScenario stores a draft scenario (no time yet) for a device and opens
// its action editor.
func (b *Bot) createScenario(ctx context.Context, q *tgbotapi.CallbackQuery, h home.Home, ref string) {
	chatID, msgID := q.Message.Chat.ID, q.Message.MessageID
	devs, err := b.schedDevices(ctx, h)
	if err != nil {
		b.answerCallback(q.ID, "⚠️ Не удалось получить устройства")
		return
	}
	var dev *schedDevice
	for i := range devs {
		if devs[i].ref == ref {
			dev = &devs[i]
		}
	}
	if dev == nil {
		b.answerCallback(q.ID, "⚠️ Устройство не найдено")
		return
	}
	a := schedule.Action{Kind: dev.kind, Ref: dev.ref, Device: dev.name, On: true}
	if dev.climate != nil {
		d := draftOf(*dev.climate)
		a.On, a.Mode, a.Target = d.On, d.Mode, d.Target
	}
	sc, err := b.sched.Add(schedule.Scenario{HomeID: h.ID(), ChatID: chatID, Action: a, CreatedBy: displayName(q.From)})
	if err != nil {
		b.answerCallback(q.ID, "⚠️ Не удалось сохранить")
		b.log.Error("add scenario", "err", err)
		return
	}
	b.log.Info("scenario created", "id", sc.ID, "home", h.ID(), "device", dev.name, "user", q.From.UserName)
	b.answerCallback(q.ID, "")
	if a.Kind == schedule.KindClimate {
		b.editScenarioClimate(chatID, msgID, sc, actionDraft(a))
	} else {
		b.editSwitchAction(chatID, msgID, sc)
	}
}

func (b *Bot) editSwitchAction(chatID int64, msgID int, sc schedule.Scenario) {
	kb := tgbotapi.NewInlineKeyboardMarkup(
		tgbotapi.NewInlineKeyboardRow(
			tgbotapi.NewInlineKeyboardButtonData("🟢 Включить", callbackSchedPrefix+"a|"+sc.ID+"|1"),
			tgbotapi.NewInlineKeyboardButtonData("⚫ Выключить", callbackSchedPrefix+"a|"+sc.ID+"|0"),
		),
		tgbotapi.NewInlineKeyboardRow(tgbotapi.NewInlineKeyboardButtonData("← Назад", callbackSchedPrefix+"i|"+sc.ID)),
	)
	b.editText(chatID, msgID, fmt.Sprintf("⏰ Сценарий: %s\nЧто сделать?", sc.Action.Device), &kb)
}

func scenarioEditorText(sc schedule.Scenario, d acDraft) string {
	return fmt.Sprintf("⏰ Сценарий: %s\nНастройте и нажмите «💾 Сохранить»:\n%s", sc.Action.Device, d.describe())
}

func (b *Bot) editScenarioClimate(chatID int64, msgID int, sc schedule.Scenario, d acDraft) {
	data := func(op string) string { return callbackSchedEditPfx + sc.ID + "|" + d.encode() + "|" + op }
	lim := b.tempRangeOf(sc.HomeID, sc.Action.Ref)
	rows := append(acDraftRows(d, lim, data),
		tgbotapi.NewInlineKeyboardRow(
			tgbotapi.NewInlineKeyboardButtonData("💾 Сохранить", data("v")),
			tgbotapi.NewInlineKeyboardButtonData("← Назад", callbackSchedPrefix+"i|"+sc.ID),
		))
	kb := tgbotapi.NewInlineKeyboardMarkup(rows...)
	b.editText(chatID, msgID, scenarioEditorText(sc, d), &kb)
}

// handleScheduleEditCallback: the AC settings editor of a scenario.
func (b *Bot) handleScheduleEditCallback(q *tgbotapi.CallbackQuery) {
	chatID, msgID := q.Message.Chat.ID, q.Message.MessageID
	parts := strings.SplitN(strings.TrimPrefix(q.Data, callbackSchedEditPfx), "|", 3)
	if b.sched == nil || len(parts) != 3 {
		b.answerCallback(q.ID, "")
		return
	}
	sc, ok := b.sched.Get(parts[0])
	d, dok := decodeDraft(parts[1])
	if !ok || !dok {
		b.answerCallback(q.ID, "Сценарий не найден")
		return
	}
	if !b.hasHome(chatID, sc.HomeID) {
		b.answerCallback(q.ID, "⛔ Нет доступа к этому дому")
		return
	}
	op := parts[2]
	lim := b.tempRangeOf(sc.HomeID, sc.Action.Ref)
	if nd, ok := editDraft(d, lim, op); ok {
		b.answerCallback(q.ID, "")
		b.editScenarioClimate(chatID, msgID, sc, nd)
		return
	}
	switch op {
	case "e":
		b.answerCallback(q.ID, "")
		b.ask(chatID, msgID, sc.HomeID, tempQuestion(lim), "например, 24", func(m *tgbotapi.Message) bool {
			t, ok := parseTemp(m.Text, lim)
			if !ok {
				b.reply(m.Chat.ID, tempRetry(lim))
				return false
			}
			d.Target = t
			b.editScenarioClimate(m.Chat.ID, msgID, sc, d)
			return true
		})
	case "v":
		sc, err := b.sched.Update(sc.ID, func(s *schedule.Scenario) {
			s.Action.On, s.Action.Mode, s.Action.Target = d.On, d.Mode, d.Target
		})
		if err != nil {
			b.answerCallback(q.ID, "⚠️ Не удалось сохранить")
			return
		}
		b.answerCallback(q.ID, "💾 Сохранено")
		if sc.Time == "" {
			b.askScenarioTime(chatID, msgID, sc)
			return
		}
		text, kb := b.scenarioCard(sc)
		b.editText(chatID, msgID, text, &kb)
	default:
		b.answerCallback(q.ID, "")
	}
}

func (b *Bot) askScenarioTime(chatID int64, msgID int, sc schedule.Scenario) {
	q := fmt.Sprintf("Во сколько выполнять «%s: %s»? Ответьте временем, например 0:00 или 7:55 (%s).",
		sc.Action.Device, describeAction(sc.Action), b.homeLoc(sc.HomeID))
	b.ask(chatID, msgID, sc.HomeID, q, "ЧЧ:ММ", func(m *tgbotapi.Message) bool {
		at, ok := schedule.ParseTime(m.Text)
		if !ok {
			b.reply(m.Chat.ID, "Не понял время. Ответьте ещё раз, например 7:55.")
			return false
		}
		upd, err := b.sched.Update(sc.ID, func(s *schedule.Scenario) {
			s.Time, s.Enabled = at, true
			// A time already passed today must not fire right away.
			if _, due := schedule.Due(*s, time.Now(), b.homeLoc(s.HomeID), schedWindow); due {
				s.LastRun = time.Now().In(b.homeLoc(s.HomeID)).Format("2006-01-02")
			}
		})
		if err != nil {
			b.reply(m.Chat.ID, "⚠️ Не удалось сохранить сценарий.")
			return true
		}
		b.log.Info("scenario time set", "id", upd.ID, "time", at, "user", m.From.UserName)
		text, kb := b.scenarioCard(upd)
		b.editText(m.Chat.ID, msgID, text, &kb)
		return true
	})
}

// editText edits a message; kb may be nil to keep no keyboard.
func (b *Bot) editText(chatID int64, msgID int, text string, kb *tgbotapi.InlineKeyboardMarkup) {
	edit := tgbotapi.NewEditMessageText(chatID, msgID, text)
	if kb != nil {
		edit.ReplyMarkup = kb
	}
	if _, err := b.api.Send(edit); err != nil && !strings.Contains(err.Error(), "message is not modified") {
		b.log.Error("edit message", "err", b.errText(err))
	}
}
