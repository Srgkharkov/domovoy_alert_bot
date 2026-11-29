package energy

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"
)

// MonthStart is the first moment of t's calendar month in loc.
func MonthStart(t time.Time, loc *time.Location) time.Time {
	l := t.In(loc)
	return time.Date(l.Year(), l.Month(), 1, 0, 0, 0, 0, loc)
}

// DaysIn is the number of days in the month starting at ms.
func DaysIn(ms time.Time) int {
	return int(ms.AddDate(0, 1, 0).Sub(ms).Hours()/24 + 0.5)
}

// Estimate is the bill share of [from, to). Billing months are calendar
// months; the energy of a sub-period is priced at the margin of its month
// (cost of month-to-date at the end minus at the start), so a day that pushes
// the month into the blue zone costs more. Fixed items are pro rata by time.
func Estimate(l *Log, t Tariff, from, to time.Time, loc *time.Location) Breakdown {
	var b Breakdown
	var share float64
	for seg := from; seg.Before(to); {
		ms := MonthStart(seg, loc)
		me := ms.AddDate(0, 1, 0)
		segTo := minTime(to, me)
		days := DaysIn(ms)

		vt0, nt0 := l.Usage(ms, seg, loc, t)
		vt1, nt1 := l.Usage(ms, segTo, loc, t)
		b.VT += vt1 - vt0
		b.NT += nt1 - nt0
		b.Energy += t.EnergyCost(vt1, nt1, days) - t.EnergyCost(vt0, nt0, days)
		b.MonthKWh = vt1 + nt1
		b.Zone = t.ZoneOf(b.MonthKWh, days)
		share += float64(segTo.Sub(seg)) / float64(me.Sub(ms))
		seg = segTo
	}
	return t.finish(b, share)
}

// Forecast extrapolates the month containing now from its average so far
// (same VT/NT ratio) to the whole month. ok is false with too little data.
func Forecast(l *Log, t Tariff, now time.Time, loc *time.Location) (Breakdown, bool) {
	first, _, ok := l.Span()
	if !ok {
		return Breakdown{}, false
	}
	ms := MonthStart(now, loc)
	from := maxTime(ms, first.T)
	elapsed := now.Sub(from)
	if elapsed < 6*time.Hour {
		return Breakdown{}, false
	}
	vt, nt := l.Usage(from, now, loc, t)
	k := float64(ms.AddDate(0, 1, 0).Sub(ms)) / float64(elapsed)
	return t.Bill(vt*k, nt*k, DaysIn(ms)), true
}

// MonthCSV renders hourly usage of the month starting at ms: date, hour,
// kWh, rate, zone and the estimated energy cost of the hour (at the margin,
// before fees and taxes). Semicolons and decimal commas open correctly in
// Excel with a Russian or Serbian locale.
func MonthCSV(l *Log, t Tariff, ms time.Time, loc *time.Location) []byte {
	var buf bytes.Buffer
	buf.WriteString("\ufeffДата;Час;кВт·ч;Тариф;Зона;Энергия, дин\n")
	days := DaysIn(ms)
	var vt, nt float64
	for _, h := range l.Hours(ms, ms.AddDate(0, 1, 0), loc, t) {
		before := t.EnergyCost(vt, nt, days)
		rate := "ВТ"
		if h.NT {
			nt += h.KWh
			rate = "НТ"
		} else {
			vt += h.KWh
		}
		cost := t.EnergyCost(vt, nt, days) - before
		zone := strings.Fields(t.ZoneOf(vt+nt, days).String())[1]
		fmt.Fprintf(&buf, "%s;%02d:00;%s;%s;%s;%s\n", h.Start.Format("02.01.2006"), h.Start.Hour(),
			comma(h.KWh, 3), rate, zone, comma(cost, 2))
	}
	return buf.Bytes()
}

func comma(v float64, decimals int) string {
	return strings.Replace(fmt.Sprintf("%.*f", decimals, v), ".", ",", 1)
}

// Collect records the meter every interval until ctx is cancelled. read
// returns the cumulative counter in kWh.
func Collect(ctx context.Context, l *Log, interval time.Duration, read func(context.Context) (float64, error), log *slog.Logger) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		rctx, cancel := context.WithTimeout(ctx, time.Minute)
		kwh, err := read(rctx)
		cancel()
		switch {
		case err != nil:
			log.Warn("energy meter read failed", "err", err)
		default:
			if err := l.Add(Sample{T: time.Now(), KWh: kwh}); err != nil {
				log.Error("energy log", "err", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
