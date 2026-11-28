package bot

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"

	"github.com/srgkharkov/domovoy_alert_bot/internal/home"
)

// Commands to devices that did not respond (home.Unreachable) are retried in
// the background every retryEvery for retryFor; the panel shows a cancel
// button meanwhile. Jobs live in memory: a restart drops them.
const (
	defaultRetryEvery = time.Minute
	defaultRetryFor   = time.Hour
	// callbackCancelPrefix: "hx:<jobID>" cancels a retry job.
	callbackCancelPrefix = "hx:"
)

// retryOutcome is how a retried command ended.
type retryOutcome int

const (
	retryDone      retryOutcome = iota // command confirmed
	retryFailed                        // non-retryable error
	retryTimedOut                      // still unreachable after retryFor
	retryCancelled                     // user pressed cancel
)

// runRetry calls attempt until it succeeds, fails for good, the deadline
// passes or ctx is cancelled. waiting is called after each unreachable
// attempt with the attempt number and the deadline.
func runRetry(ctx context.Context, attempt func(context.Context) error, every, total time.Duration,
	now func() time.Time, waiting func(n int, until time.Time)) (retryOutcome, error) {
	until := now().Add(total)
	for n := 1; ; n++ {
		err := attempt(ctx)
		switch {
		case err == nil:
			return retryDone, nil
		case ctx.Err() != nil:
			return retryCancelled, err
		case !home.Unreachable(err):
			return retryFailed, err
		case now().Add(every).After(until):
			return retryTimedOut, err
		}
		waiting(n, until)
		t := time.NewTimer(every)
		select {
		case <-ctx.Done():
			t.Stop()
			return retryCancelled, ctx.Err()
		case <-t.C:
		}
	}
}

// retryJob is a background command shown on a panel message.
type retryJob struct {
	id      string
	homeID  string
	chatID  int64
	msgID   int
	label   string // button caption, e.g. "выключить 🔥 Кондиционер"
	cancel  context.CancelFunc
	stopped atomic.Bool

	cancelledBy atomic.Value // string: who pressed cancel
}

var jobSeq atomic.Int64

func (b *Bot) addJob(j *retryJob) {
	j.id = strconv.FormatInt(jobSeq.Add(1), 36)
	b.jobs.Store(j.id, j)
}

// cancelRows are the cancel buttons of jobs running on this message.
func (b *Bot) cancelRows(chatID int64, msgID int) [][]tgbotapi.InlineKeyboardButton {
	var rows [][]tgbotapi.InlineKeyboardButton
	b.jobs.Range(func(_, v any) bool {
		j := v.(*retryJob)
		if j.chatID == chatID && j.msgID == msgID && !j.stopped.Load() {
			rows = append(rows, tgbotapi.NewInlineKeyboardRow(
				tgbotapi.NewInlineKeyboardButtonData("✖ Отменить: "+j.label, callbackCancelPrefix+j.id)))
		}
		return true
	})
	return rows
}

func (b *Bot) handleCancelCallback(q *tgbotapi.CallbackQuery) {
	id := strings.TrimPrefix(q.Data, callbackCancelPrefix)
	v, ok := b.jobs.Load(id)
	if !ok {
		b.answerCallback(q.ID, "Команда уже завершена")
		return
	}
	j := v.(*retryJob)
	if !b.hasHome(q.Message.Chat.ID, j.homeID) {
		b.answerCallback(q.ID, "⛔ Нет доступа к этому дому")
		return
	}
	b.log.Info("retry cancelled", "job", id, "chat", q.Message.Chat.ID, "user", q.From.UserName)
	j.cancelledBy.Store(displayName(q.From))
	j.cancel()
	b.answerCallback(q.ID, "✖ Отменено")
}

// jobSpec describes a background command shown on a panel message.
type jobSpec struct {
	homeID string
	chatID int64
	msgID  int
	key    string // inflight key, released when the job ends
	device string // e.g. "🔥 Кондиционер"
	// action describes the command, e.g. "выключить 🔥 Кондиционер" (cancel
	// button, messages); done is the footer on success, without time. Both
	// are called when needed: a batched command may change while it runs.
	action func() string
	done   func() string
	// attempt runs the command once.
	attempt func(ctx context.Context) error
	// render redraws the panel with a footer; confirmed is true after success.
	render func(ctx context.Context, footer string, confirmed bool)
}

// runJob runs a command in the background with retries (see runRetry) and
// keeps the panel up to date. Call it in a goroutine.
func (b *Bot) runJob(s jobSpec) {
	defer b.inflight.Delete(s.key)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	job := &retryJob{homeID: s.homeID, chatID: s.chatID, msgID: s.msgID, label: s.action(), cancel: cancel}
	b.addJob(job)
	defer b.jobs.Delete(job.id)

	attempt := func(ctx context.Context) error {
		actx, acancel := context.WithTimeout(ctx, switchTimeout)
		defer acancel()
		err := s.attempt(actx)
		if err != nil {
			b.log.Warn("command attempt", "home", s.homeID, "action", s.action(), "err", err)
		}
		return err
	}
	waiting := func(n int, until time.Time) {
		s.render(ctx, fmt.Sprintf("⏳ %s не отвечает (попытка %d). Продолжаю раз в %s до %s.",
			s.device, n, humanDuration(b.retryEvery), until.Format("15:04")), false)
	}
	outcome, err := runRetry(ctx, attempt, b.retryEvery, b.retryFor, time.Now, waiting)
	job.stopped.Store(true)
	b.log.Info("command finished", "home", s.homeID, "action", s.action(), "outcome", outcome, "err", err)

	now := time.Now().Format("15:04")
	var footer string
	switch outcome {
	case retryDone:
		footer = now + " " + s.done() + " ✅"
	case retryCancelled:
		by, _ := job.cancelledBy.Load().(string)
		footer = fmt.Sprintf("%s ✖ %s отменил(а) команду: %s", now, by, s.action())
	case retryTimedOut:
		footer = fmt.Sprintf("%s ⚠️ %s так и не ответил за %s. Команда не выполнена.", now, s.device, humanDuration(b.retryFor))
	default:
		footer = fmt.Sprintf("%s ⚠️ Не удалось выполнить: %s", now, s.action())
	}
	// Fresh context: the job context may be cancelled.
	rctx, rcancel := context.WithTimeout(context.Background(), switchTimeout)
	defer rcancel()
	s.render(rctx, footer, outcome == retryDone)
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
