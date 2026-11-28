package bot

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/srgkharkov/domovoy_alert_bot/internal/home"
)

func TestRunRetry(t *testing.T) {
	const every, total = 5 * time.Millisecond, 200 * time.Millisecond
	results := func(errs ...error) func(context.Context) error {
		i := 0
		return func(context.Context) error {
			err := errs[min(i, len(errs)-1)]
			i++
			return err
		}
	}

	var waits []int
	waiting := func(n int, _ time.Time) { waits = append(waits, n) }

	out, _ := runRetry(context.Background(), results(home.ErrOffline, home.ErrNotConfirmed, nil), every, total, time.Now, waiting)
	if out != retryDone || len(waits) != 2 {
		t.Fatalf("done after 3 attempts: %v, waits %v", out, waits)
	}

	waits = nil
	boom := errors.New("bad credentials")
	if out, err := runRetry(context.Background(), results(boom), every, total, time.Now, waiting); out != retryFailed || err != boom || len(waits) != 0 {
		t.Fatalf("non-retryable error: %v %v", out, err)
	}

	// Always offline: gives up at the deadline.
	out, _ = runRetry(context.Background(), results(home.ErrOffline), every, 20*time.Millisecond, time.Now, func(int, time.Time) {})
	if out != retryTimedOut {
		t.Fatalf("timeout: %v", out)
	}

	// Cancelled while waiting.
	ctx, cancel := context.WithCancel(context.Background())
	out, _ = runRetry(ctx, results(home.ErrOffline), time.Hour, 2*time.Hour, time.Now, func(int, time.Time) { cancel() })
	if out != retryCancelled {
		t.Fatalf("cancel: %v", out)
	}
}

func TestHumanDuration(t *testing.T) {
	for d, want := range map[time.Duration]string{time.Minute: "минуту", time.Hour: "час", 2 * time.Hour: "2 ч", 5 * time.Minute: "5 мин"} {
		if got := humanDuration(d); got != want {
			t.Errorf("humanDuration(%v) = %q", d, got)
		}
	}
}
