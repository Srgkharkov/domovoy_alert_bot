package bot

import (
	"context"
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
	label   string // button caption, e.g. "выключить ❄️ Кондиционер"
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
