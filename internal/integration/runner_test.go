//go:build integration

package integration

import (
	"context"
	"fmt"
	"regexp"
	"sync"
	"testing"
	"time"

	"github.com/ghokun/coyote/internal/api"
	"github.com/ghokun/coyote/internal/consume"
	"github.com/ghokun/coyote/internal/store"
	amqp "github.com/rabbitmq/amqp091-go"
)

// runner starts consume.Runner in the background and exposes its log lines.
type runner struct {
	logs   chan string
	cancel context.CancelFunc
	done   chan error
	mu     sync.Mutex
	all    []string
}

func startRunner(t *testing.T, spec consume.Spec) *runner {
	t.Helper()
	spec.URL = amqpURL(t)
	ctx, cancel := context.WithCancel(t.Context())
	r := &runner{logs: make(chan string, 64), cancel: cancel, done: make(chan error, 1)}
	hooks := consume.Hooks{OnLog: func(format string, args ...any) {
		line := fmt.Sprintf(format, args...)
		r.mu.Lock()
		r.all = append(r.all, line)
		r.mu.Unlock()
		select {
		case r.logs <- line:
		default:
		}
	}}
	go func() { r.done <- consume.Runner{}.Run(ctx, spec, hooks) }()
	t.Cleanup(func() { r.stop(t) })
	return r
}

// waitLog blocks until a log line matching re appears and returns its groups.
func (r *runner) waitLog(t *testing.T, re *regexp.Regexp) []string {
	t.Helper()
	timeout := time.After(20 * time.Second)
	for {
		select {
		case line := <-r.logs:
			if m := re.FindStringSubmatch(line); m != nil {
				return m
			}
		case err := <-r.done:
			t.Fatalf("runner exited early: %v (logs: %v)", err, r.snapshot())
		case <-timeout:
			t.Fatalf("timed out waiting for log %q (logs: %v)", re, r.snapshot())
		}
	}
}

func (r *runner) snapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.all...)
}

func (r *runner) stop(t *testing.T) {
	t.Helper()
	r.cancel()
	select {
	case err := <-r.done:
		if err != nil {
			t.Errorf("runner returned %v on clean cancel", err)
		}
		r.done <- nil // keep stop idempotent
	case <-time.After(10 * time.Second):
		t.Error("runner did not stop after cancel")
	}
}

var listeningRe = regexp.MustCompile(`listening exchange=\S+ routing-key=\S+ queue=(\S+)`)

func storeTotal(path string) int {
	total, _, err := store.QueryFile(path, api.MessagesQuery{Limit: 1})
	if err != nil {
		return -1
	}
	return total
}

func TestConsumeToStore(t *testing.T) {
	ex := declareExchange(t)
	queue := uniq("q")
	db := t.TempDir() + "/events.sqlite"
	r := startRunner(t, consume.Spec{
		Exchanges: map[string]string{ex: "orders.*"},
		Queue:     queue,
		Store:     db,
		Silent:    true,
	})
	t.Cleanup(func() { _ = consume.DeleteQueue(amqpURL(t), false, queue) })
	r.waitLog(t, listeningRe)

	publish(t, ex, "orders.created", amqp.Publishing{
		Body: []byte(`{"id":1}`), CorrelationId: "corr-1", ReplyTo: "reply-q",
		Headers: amqp.Table{"tenant": "acme"},
	})
	publish(t, ex, "orders.shipped", amqp.Publishing{Body: []byte(`{"id":2}`)})
	publish(t, ex, "invoices.created", amqp.Publishing{Body: []byte("not bound")})

	eventually(t, 10*time.Second, "2 stored messages", func() bool { return storeTotal(db) == 2 })

	_, msgs, err := store.QueryFile(db, api.MessagesQuery{})
	if err != nil {
		t.Fatal(err)
	}
	m := msgs[0]
	if m.Exchange != ex || m.RoutingKey != "orders.created" || m.CorrelationID != "corr-1" ||
		m.ReplyTo != "reply-q" || m.Body != `{"id":1}` || m.Timestamp == "" {
		t.Fatalf("stored message = %+v", m)
	}
	if got := msgs[1].RoutingKey; got != "orders.shipped" {
		t.Fatalf("second message routing key = %q", got)
	}
	// The substring filters work against real stored data.
	total, _, err := store.QueryFile(db, api.MessagesQuery{Filter: api.MessageFilter{RoutingKey: "shipped"}})
	if err != nil || total != 1 {
		t.Fatalf("filtered total = %d, %v", total, err)
	}
	// Give an unbound message time to (not) arrive.
	time.Sleep(200 * time.Millisecond)
	if n := storeTotal(db); n != 2 {
		t.Fatalf("store has %d messages, want 2 (unbound routing key must not be captured)", n)
	}
}

func TestQueueLifecycle(t *testing.T) {
	ex := declareExchange(t)

	t.Run("ephemeral queue is removed on stop", func(t *testing.T) {
		r := startRunner(t, consume.Spec{Exchanges: map[string]string{ex: "#"}, Silent: true})
		queue := r.waitLog(t, listeningRe)[1]
		if !queueExists(t, queue) {
			t.Fatalf("queue %s should exist while running", queue)
		}
		r.stop(t)
		eventually(t, 10*time.Second, "ephemeral queue to disappear", func() bool { return !queueExists(t, queue) })
	})

	t.Run("persistent queue survives stop and can be deleted", func(t *testing.T) {
		queue := uniq("q")
		r := startRunner(t, consume.Spec{Exchanges: map[string]string{ex: "#"}, Queue: queue, Silent: true})
		r.waitLog(t, listeningRe)
		r.stop(t)
		// Messages published while nothing consumes are kept by the queue.
		publish(t, ex, "k", amqp.Publishing{Body: []byte("kept")})
		if !queueExists(t, queue) {
			t.Fatal("persistent queue should survive stop")
		}
		if err := consume.DeleteQueue(amqpURL(t), false, queue); err != nil {
			t.Fatal(err)
		}
		if queueExists(t, queue) {
			t.Fatal("queue should be gone after DeleteQueue")
		}
	})
}

func TestMissingExchangeFailsWithoutKillingProcess(t *testing.T) {
	// A task pointed at an exchange that doesn't exist must report an error,
	// not log.Fatal the process (per-task isolation, against a real broker).
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	logs := make(chan string, 16)
	done := make(chan error, 1)
	go func() {
		done <- consume.Runner{}.Run(ctx, consume.Spec{
			URL: amqpURL(t), Exchanges: map[string]string{uniq("missing"): "#"}, Silent: true,
		}, consume.Hooks{OnLog: func(f string, a ...any) {
			select {
			case logs <- fmt.Sprintf(f, a...):
			default:
			}
		}})
	}()
	re := regexp.MustCompile(`connection lost: .*failed to connect to exchange`)
	deadline := time.After(10 * time.Second)
	for {
		select {
		case l := <-logs:
			if re.MatchString(l) {
				return
			}
		case <-deadline:
			t.Fatal("never saw a 'failed to connect to exchange' error")
		}
	}
}
