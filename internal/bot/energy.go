package bot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"strings"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"

	"github.com/srgkharkov/domovoy_alert_bot/internal/energy"
	"github.com/srgkharkov/domovoy_alert_bot/internal/temps"
	"github.com/srgkharkov/domovoy_alert_bot/internal/weather"
)

// Electricity: /energy estimates the bill for today, yesterday, the week, the
// month and the previous month; on the 1st at reportHour the previous month's
// report with an hourly CSV goes to the admin and the home's chats.
const (
	callbackEnergyPrefix = "en:" // en:<period>
	reportHour           = 9
	reportCheck          = 10 * time.Minute
)

// EnergyConfig enables the electricity features for one home.
type EnergyConfig struct {
	HomeID    string
	Log       *energy.Log
	Tariff    energy.Tariff
	Loc       *time.Location
	StatePath string // remembers the last monthly report
	// Temps logs the home's thermometers (optional); TempLabels in display order.
	Temps      *temps.Log
	TempLabels []string
	Weather    *weather.Log // Open-Meteo at the home (optional)
}

// EnableEnergy turns on /energy and monthly reports.
func (b *Bot) EnableEnergy(cfg EnergyConfig) { b.energy = &cfg }

var energyPeriods = []struct{ id, label string }{
	{"today", "Сегодня"}, {"yesterday", "Вчера"}, {"week", "Неделя"}, {"month", "Месяц"}, {"prev", "Прошлый месяц"},
}

// periodRange resolves a period ID to [from, to) and a caption.
func periodRange(id string, now time.Time, loc *time.Location) (from, to time.Time, caption string) {
	l := now.In(loc)
	midnight := time.Date(l.Year(), l.Month(), l.Day(), 0, 0, 0, 0, loc)
	ms := energy.MonthStart(now, loc)
	switch id {
	case "yesterday":
		from = midnight.AddDate(0, 0, -1)
		return from, midnight, "вчера, " + from.Format("02.01")
	case "week":
		from = midnight.AddDate(0, 0, -6)
		return from, now, fmt.Sprintf("7 дней, %s–%s", from.Format("02.01"), l.Format("02.01 15:04"))
	case "month":
		return ms, now, fmt.Sprintf("%s, с 1-го по %s", monthName(ms), l.Format("02.01 15:04"))
	case "prev":
		pm := ms.AddDate(0, -1, 0)
		return pm, ms, monthName(pm) + " " + pm.Format("2006")
	}
	return midnight, now, "сегодня, " + l.Format("02.01, 00:00–15:04")
}

func monthName(t time.Time) string {
	return [...]string{"январь", "февраль", "март", "апрель", "май", "июнь", "июль",
		"август", "сентябрь", "октябрь", "ноябрь", "декабрь"}[t.Month()-1]
}

// money formats RSD with thousands separated: "1 234,56".
func money(v float64) string {
	s := fmt.Sprintf("%.2f", math.Abs(v))
	intPart, frac, _ := strings.Cut(s, ".")
	var sb strings.Builder
	for i, c := range intPart {
		if i > 0 && (len(intPart)-i)%3 == 0 {
			sb.WriteRune(' ')
		}
		sb.WriteRune(c)
	}
	sign := ""
	if v < 0 {
		sign = "−"
	}
	return sign + sb.String() + "," + frac + " дин"
}

// energyText renders an estimate.
func (b *Bot) energyText(period string, now time.Time) string {
	e := b.energy
	h := b.byID[e.HomeID]
	from, to, caption := periodRange(period, now, e.Loc)
	first, _, ok := e.Log.Span()
	if !ok {
		return fmt.Sprintf("⚡ %s\nДанных счётчика пока нет: запись началась, первые цифры появятся через несколько минут.", h.Name())
	}
	est := energy.Estimate(e.Log, e.Tariff, from, to, e.Loc)

	var sb strings.Builder
	fmt.Fprintf(&sb, "⚡ %s — %s\n\n", h.Name(), caption)
	fmt.Fprintf(&sb, "Потребление: %s кВт·ч (ВТ %s · НТ %s)\n", formatNum(est.KWh(), 2), formatNum(est.VT, 2), formatNum(est.NT, 2))
	fmt.Fprintf(&sb, "Энергия: %s\n", money(est.Energy))
	fmt.Fprintf(&sb, "Мощность и поставщик: %s\n", money(est.Fixed))
	fmt.Fprintf(&sb, "Сборы: %s · акциз и НДС: %s\n", money(est.Fees), money(est.Excise+est.VAT))
	fmt.Fprintf(&sb, "ТВ-такса: %s\n", money(est.TVFee))
	fmt.Fprintf(&sb, "≈ Итого: %s\n", money(est.Total))
	if line := b.tempLine(from, to); line != "" {
		sb.WriteString("\n" + line + "\n")
	}
	if line := b.weatherLine(from, to); line != "" {
		sb.WriteString(line + "\n")
	}
	if period == "week" {
		sb.WriteString(b.dailyLines(from, to))
	}

	days := energy.DaysIn(energy.MonthStart(to.Add(-time.Nanosecond), e.Loc))
	green, blue := e.Tariff.Limits(days)
	fmt.Fprintf(&sb, "\nС начала месяца: %s кВт·ч, зона %s", formatNum(est.MonthKWh, 0), est.Zone)
	switch est.Zone {
	case energy.Green:
		fmt.Fprintf(&sb, " (до голубой ещё %s кВт·ч)", formatNum(green-est.MonthKWh, 0))
	case energy.Blue:
		fmt.Fprintf(&sb, " (до красной ещё %s кВт·ч)", formatNum(blue-est.MonthKWh, 0))
	}
	if period == "month" || period == "today" {
		if f, ok := energy.Forecast(e.Log, e.Tariff, now, e.Loc); ok {
			fmt.Fprintf(&sb, "\nПрогноз на месяц: ~%s кВт·ч ≈ %s (%s)", formatNum(f.KWh(), 0), money(f.Total), f.Zone)
		}
	}
	if first.T.After(from) {
		fmt.Fprintf(&sb, "\n\nℹ️ Счётчик записывается с %s, раньше данных нет.", first.T.In(e.Loc).Format("02.01.2006 15:04"))
	}
	sb.WriteString("\n\nОценка по тарифу EPS без скидки за своевременную оплату.")
	return sb.String()
}

// celsius formats a temperature with a decimal comma and a real minus sign.
func celsius(c float64) string {
	return strings.Replace(formatNum(c, 1), "-", "−", 1) + " °C"
}

// tempLine is "🌡 Средняя температура: Улица −4,9 °C · Кухня 9,2 °C" for
// [from, to), or "" without data.
func (b *Bot) tempLine(from, to time.Time) string {
	e := b.energy
	if e.Temps == nil {
		return ""
	}
	days := e.Temps.Days(from, to, e.Loc, e.TempLabels)
	var parts []string
	for _, label := range e.TempLabels {
		if c, ok := temps.Average(days, label); ok {
			parts = append(parts, label+" "+celsius(c))
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return "🌡 Средняя температура: " + strings.Join(parts, " · ")
}

// weatherLine is "🌤 Погода: −5,8 °C (−9,9…−1,7), ветер 2,4 м/с, солнце 2,1 кВт·ч/м²"
// for [from, to), or "" without data.
func (b *Bot) weatherLine(from, to time.Time) string {
	e := b.energy
	if e.Weather == nil {
		return ""
	}
	var temp, wind, sun float64
	var n, hours int
	lo, hi := math.Inf(1), math.Inf(-1)
	for _, d := range e.Weather.Days(from, to, e.Loc) {
		if d.Hours == 0 {
			continue
		}
		temp += d.Temp
		wind += d.Wind
		sun += d.Sun
		lo, hi = math.Min(lo, d.TempMin), math.Max(hi, d.TempMax)
		n++
		hours += d.Hours
	}
	if n == 0 {
		return ""
	}
	minus := func(s string) string { return strings.Replace(s, "-", "−", 1) }
	return fmt.Sprintf("🌤 Погода: %s (%s…%s), ветер %s м/с, солнце %s кВт·ч/м²",
		celsius(temp/float64(n)), minus(formatNum(lo, 1)), minus(formatNum(hi, 1)),
		formatNum(wind/float64(n), 1), formatNum(sun, 1))
}

// dailyLines lists each day of [from, to): kWh and average temperatures.
func (b *Bot) dailyLines(from, to time.Time) string {
	e := b.energy
	var days []temps.Day
	if e.Temps != nil {
		days = e.Temps.Days(from, to, e.Loc, e.TempLabels)
	}
	var sb strings.Builder
	sb.WriteString("\nПо дням:")
	for d := from; d.Before(to); d = d.AddDate(0, 0, 1) {
		end := d.AddDate(0, 0, 1)
		if end.After(to) {
			end = to
		}
		vt, nt := e.Log.Usage(d, end, e.Loc, e.Tariff)
		fmt.Fprintf(&sb, "\n%s  %s кВт·ч", d.In(e.Loc).Format("02.01"), formatNum(vt+nt, 1))
		for _, day := range days {
			if !day.Start.Equal(d) {
				continue
			}
			for _, label := range e.TempLabels {
				if c, ok := day.Avg[label]; ok {
					fmt.Fprintf(&sb, " · %s", celsius(c))
				}
			}
		}
	}
	if len(e.TempLabels) > 0 && e.Temps != nil {
		sb.WriteString("\n(температура: " + strings.Join(e.TempLabels, " / ") + ")")
	}
	return sb.String() + "\n"
}

// daysCSV renders the month starting at ms by day: kWh by rate and average
// temperatures.
func (b *Bot) daysCSV(ms time.Time) []byte {
	e := b.energy
	me := ms.AddDate(0, 1, 0)
	var sb strings.Builder
	sb.WriteString("\ufeffДата;кВт·ч;ВТ;НТ")
	for _, label := range e.TempLabels {
		fmt.Fprintf(&sb, ";%s, °C", label)
	}
	var wdays []weather.Day
	if e.Weather != nil {
		sb.WriteString(";Погода, °C;Погода мин;Погода макс;Ветер, м/с;Солнце, кВт·ч/м²;Облачность, %;Влажность, %")
		wdays = e.Weather.Days(ms, me, e.Loc)
	}
	sb.WriteString("\n")
	var days []temps.Day
	if e.Temps != nil {
		days = e.Temps.Days(ms, me, e.Loc, e.TempLabels)
	}
	i := 0
	for d := ms; d.Before(me); d = d.AddDate(0, 0, 1) {
		vt, nt := e.Log.Usage(d, d.AddDate(0, 0, 1), e.Loc, e.Tariff)
		fmt.Fprintf(&sb, "%s;%s;%s;%s", d.Format("02.01.2006"), formatNum(vt+nt, 2), formatNum(vt, 2), formatNum(nt, 2))
		for _, label := range e.TempLabels {
			sb.WriteString(";")
			if i < len(days) {
				if c, ok := days[i].Avg[label]; ok {
					sb.WriteString(formatNum(c, 1))
				}
			}
		}
		if e.Weather != nil {
			if i < len(wdays) && wdays[i].Hours > 0 {
				w := wdays[i]
				fmt.Fprintf(&sb, ";%s;%s;%s;%s;%s;%s;%s", formatNum(w.Temp, 1), formatNum(w.TempMin, 1), formatNum(w.TempMax, 1),
					formatNum(w.Wind, 1), formatNum(w.Sun, 2), formatNum(w.Cloud, 0), formatNum(w.Humidity, 0))
			} else {
				sb.WriteString(";;;;;;;")
			}
		}
		sb.WriteString("\n")
		i++
	}
	return []byte(sb.String())
}

func energyKeyboard() tgbotapi.InlineKeyboardMarkup {
	var rows [][]tgbotapi.InlineKeyboardButton
	var row []tgbotapi.InlineKeyboardButton
	for i, p := range energyPeriods {
		row = append(row, tgbotapi.NewInlineKeyboardButtonData(p.label, callbackEnergyPrefix+p.id))
		if len(row) == 2 || i == len(energyPeriods)-1 {
			rows = append(rows, row)
			row = nil
		}
	}
	return tgbotapi.NewInlineKeyboardMarkup(rows...)
}

func (b *Bot) cmdEnergy(chatID int64) {
	if b.energy == nil || !b.hasHome(chatID, b.energy.HomeID) {
		b.reply(chatID, "В этом чате нет дома со счётчиком электроэнергии.")
		return
	}
	msg := tgbotapi.NewMessage(chatID, b.energyText("today", time.Now()))
	msg.ReplyMarkup = energyKeyboard()
	if _, err := b.api.Send(msg); err != nil {
		b.log.Error("send energy", "err", b.errText(err))
	}
}

func (b *Bot) handleEnergyCallback(q *tgbotapi.CallbackQuery) {
	chatID := q.Message.Chat.ID
	if b.energy == nil || !b.hasHome(chatID, b.energy.HomeID) {
		b.answerCallback(q.ID, "⛔ Нет доступа к этому дому")
		return
	}
	b.answerCallback(q.ID, "")
	kb := energyKeyboard()
	b.editText(chatID, q.Message.MessageID, b.energyText(strings.TrimPrefix(q.Data, callbackEnergyPrefix), time.Now()), &kb)
}

// reportChats are the admin and the chats approved for the home.
func (b *Bot) reportChats(homeID string) []int64 {
	var out []int64
	seen := map[int64]bool{}
	add := func(id int64) {
		if id != 0 && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	if b.access != nil {
		add(b.adminChatID)
		for _, e := range b.access.Approved() {
			for _, h := range e.Homes {
				if h == homeID {
					add(e.ChatID)
				}
			}
		}
	}
	for id := range b.allowed {
		if b.hasHome(id, homeID) {
			add(id)
		}
	}
	return out
}

type reportState struct {
	Last string `json:"last"` // "2006-01" of the last reported month
}

// runMonthlyReports sends the previous month's report on the 1st.
func (b *Bot) runMonthlyReports(ctx context.Context) {
	t := time.NewTicker(reportCheck)
	defer t.Stop()
	for {
		b.maybeSendMonthlyReport(time.Now())
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (b *Bot) maybeSendMonthlyReport(now time.Time) {
	e := b.energy
	l := now.In(e.Loc)
	if l.Day() != 1 || l.Hour() < reportHour {
		return
	}
	prev := energy.MonthStart(now, e.Loc).AddDate(0, -1, 0)
	key := prev.Format("2006-01")
	var st reportState
	if raw, err := os.ReadFile(e.StatePath); err == nil {
		_ = json.Unmarshal(raw, &st)
	} else if !errors.Is(err, os.ErrNotExist) {
		b.log.Error("read report state", "err", err)
		return
	}
	if st.Last == key {
		return
	}
	first, _, ok := e.Log.Span()
	if !ok {
		return
	}
	// Mark first: never send twice, even if Telegram fails half way.
	st.Last = key
	raw, _ := json.Marshal(st)
	if err := os.WriteFile(e.StatePath, raw, 0o600); err != nil {
		b.log.Error("save report state", "err", err)
		return
	}

	// Recording started after the month ended: nothing to report.
	if !first.T.Before(prev.AddDate(0, 1, 0)) {
		b.log.Info("monthly report skipped: no data for the month", "month", key)
		return
	}

	text := "📊 Отчёт за месяц\n\n" + b.energyText("prev", now)
	csv := energy.MonthCSV(e.Log, e.Tariff, prev, e.Loc)
	name := fmt.Sprintf("electricity-%s.csv", key)
	daysCSV := b.daysCSV(prev)
	for _, chatID := range b.reportChats(e.HomeID) {
		if _, err := b.api.Send(tgbotapi.NewMessage(chatID, text)); err != nil {
			b.log.Error("send monthly report", "chat", chatID, "err", b.errText(err))
			continue
		}
		doc := tgbotapi.NewDocument(chatID, tgbotapi.FileBytes{Name: name, Bytes: csv})
		doc.Caption = "Почасовое потребление: дата, час, кВт·ч, тариф, зона, стоимость энергии"
		if _, err := b.api.Send(doc); err != nil {
			b.log.Error("send report csv", "chat", chatID, "err", b.errText(err))
		}
		days := tgbotapi.NewDocument(chatID, tgbotapi.FileBytes{Name: fmt.Sprintf("days-%s.csv", key), Bytes: daysCSV})
		days.Caption = "По дням: кВт·ч (ВТ/НТ), средняя температура и погода"
		if _, err := b.api.Send(days); err != nil {
			b.log.Error("send days csv", "chat", chatID, "err", b.errText(err))
		}
	}
	b.log.Info("monthly report sent", "month", key)
}
