package consume

import (
	"context"
	"errors"
	"testing"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
)

// script runs a Runner against fake connections and reports how many were made.
func script(t *testing.T, drops int, upFor time.Duration, connects bool) (sessions int, err error) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := Runner{
		backoff:     []time.Duration{time.Millisecond, time.Millisecond},
		stableAfter: 20 * time.Millisecond,
		session: func(_ context.Context, _ Spec, _ string, _ bool, _ func(string, ...any), _ func(amqp.Delivery), ready func()) error {
			sessions++
			if connects {
				ready()
				time.Sleep(upFor)
			}
			if sessions > drops {
				cancel() // stayed up for good
				return nil
			}
			return errors.New("dropped")
		},
	}
	err = r.Run(ctx, Spec{Exchanges: map[string]string{"e": "#"}}, Hooks{})
	return sessions, err
}

func TestRetryBudgetResetsAfterAStableConnection(t *testing.T) {
	// 6 drops with a budget of 2 retries survive because each connection was
	// healthy for longer than stableAfter.
	sessions, err := script(t, 6, 30*time.Millisecond, true)
	if err != nil || sessions != 7 {
		t.Fatalf("sessions = %d, err = %v; want 7 sessions and no error", sessions, err)
	}
}

func TestGivesUpWhenConnectingKeepsFailing(t *testing.T) {
	sessions, err := script(t, 100, 0, false)
	if err == nil || sessions != 3 {
		t.Fatalf("sessions = %d, err = %v; want 1 try + 2 retries, then an error", sessions, err)
	}
}

func TestFlappingConnectionStillGivesUp(t *testing.T) {
	// Connects, then drops at once: not stable, so the budget is not reset.
	sessions, err := script(t, 100, 0, true)
	if err == nil || sessions != 3 {
		t.Fatalf("sessions = %d, err = %v; want the budget to run out", sessions, err)
	}
}
