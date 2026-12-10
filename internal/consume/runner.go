package consume

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	failed "github.com/ghokun/coyote/error"
	"github.com/ghokun/coyote/internal/store"
	amqp "github.com/rabbitmq/amqp091-go"
	_ "modernc.org/sqlite"
)

// Spec describes one consume task. URL must be fully resolved (secret
// embedded); the daemon reconstructs it from redacted URL + RAM-only secret.
type Spec struct {
	URL       string
	Insecure  bool
	Exchanges map[string]string
	// Bindings are bound in addition to Exchanges, for callers that need
	// several routing keys on one exchange.
	Bindings []Binding
	Queue    string // requested name; empty => runner assigns coyote.ephemeral-<n>
	// Ephemeral marks Queue as a daemon-generated name: the queue is still
	// exclusive and auto-deleted like an unnamed one, instead of being kept
	// on the broker as a persistent queue.
	Ephemeral bool
	Store     string // sqlite path; empty => no persistence
	Silent    bool
}

// Binding is one queue binding.
type Binding struct{ Exchange, RoutingKey string }

// bindings returns everything the queue must be bound to.
func (s Spec) bindings() []Binding {
	out := append([]Binding{}, s.Bindings...)
	for exchange, key := range s.Exchanges {
		out = append(out, Binding{exchange, key})
	}
	return out
}

// Hooks lets the supervisor observe progress without the runner logging
// directly. All hooks must be non-blocking and goroutine-safe.
type Hooks struct {
	OnMessage func(d amqp.Delivery)
	OnLog     func(format string, args ...any)
	// OnReady is called each time the consumer is registered, i.e. from then
	// on published messages are captured.
	OnReady func()
	// OnDisconnect is called when a connection attempt fails or an
	// established connection is lost (not on cancellation).
	OnDisconnect func(err error)
}

// Runner executes Spec until ctx is done. It returns nil on clean
// cancellation and a descriptive error otherwise — never calls log.Fatal or
// os.Exit, so one failing task cannot kill the daemon.
type Runner struct {
	// Test seams; the zero value uses the real broker and default timings.
	backoff     []time.Duration
	stableAfter time.Duration
	session     sessionFunc
}

// sessionFunc is one connection's lifetime. It calls ready once it is
// consuming, and returns nil only when ctx ends.
type sessionFunc func(ctx context.Context, spec Spec, queueName string, persistent bool, logf func(string, ...any), onMsg func(amqp.Delivery), ready func()) error

// A connection that stayed up this long was healthy: losing it later starts a
// fresh set of retries instead of using up the previous one.
const defaultStableAfter = 10 * time.Second

func (r Runner) Run(ctx context.Context, spec Spec, hooks Hooks) error {
	if len(spec.bindings()) == 0 {
		return failed.Because("no exchanges to consume from", nil)
	}
	logf := hooks.OnLog
	if logf == nil {
		logf = func(string, ...any) {}
	}
	onMsg := hooks.OnMessage
	if onMsg == nil {
		onMsg = func(amqp.Delivery) {}
	}

	queueName := spec.Queue
	if queueName == "" {
		queueName = fmt.Sprintf("coyote.ephemeral-%d", time.Now().UnixNano())
	}
	persistent := spec.Queue != "" && !spec.Ephemeral

	backoff, stableAfter, session := r.backoff, r.stableAfter, r.session
	if backoff == nil {
		backoff = []time.Duration{time.Second, 2 * time.Second, 5 * time.Second, 15 * time.Second, 30 * time.Second}
	}
	if stableAfter == 0 {
		stableAfter = defaultStableAfter
	}
	if session == nil {
		session = runOnce
	}
	var lastErr error
	for attempt := 0; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil
		}
		if attempt > len(backoff) {
			if lastErr == nil {
				lastErr = failed.Because("too many connection attempts", nil)
			}
			return lastErr
		}
		if attempt > 0 {
			wait := backoff[attempt-1]
			logf("reconnecting in %s (attempt %d)", wait, attempt)
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(wait):
			}
		}
		var readyAt time.Time
		lastErr = session(ctx, spec, queueName, persistent, logf, onMsg, func() {
			readyAt = time.Now()
			if hooks.OnReady != nil {
				hooks.OnReady()
			}
		})
		if lastErr == nil {
			return nil // clean shutdown via ctx
		}
		if ctx.Err() != nil {
			return nil
		}
		logf("connection lost: %v", lastErr)
		if hooks.OnDisconnect != nil {
			hooks.OnDisconnect(lastErr)
		}
		if !readyAt.IsZero() && time.Since(readyAt) >= stableAfter {
			attempt = 0 // the loop increments to 1: shortest backoff again
		}
	}
}

func runOnce(ctx context.Context, spec Spec, queueName string, persistent bool, logf func(string, ...any), onMsg func(amqp.Delivery), ready func()) error {
	conn, err := dial(spec.URL, spec.Insecure)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	closeCh := make(chan *amqp.Error, 1)
	conn.NotifyClose(closeCh)

	ch, err := conn.Channel()
	if err != nil {
		return failed.Because("failed to open a channel:", err)
	}
	defer func() { _ = ch.Close() }()

	q, err := ch.QueueDeclare(queueName, persistent, !persistent, !persistent, false, nil)
	if err != nil {
		return failed.Because("failed to declare a queue:", err)
	}
	for _, b := range spec.bindings() {
		exchange, routingKey := b.Exchange, b.RoutingKey
		if err := ch.ExchangeDeclarePassive(exchange, "topic", true, false, false, false, nil); err != nil {
			return failed.Because("failed to connect to exchange:", err)
		}
		if err := ch.QueueBind(q.Name, routingKey, exchange, false, nil); err != nil {
			return failed.Because("failed to bind to queue:", err)
		}
		logf("listening exchange=%s routing-key=%s queue=%s", exchange, routingKey, q.Name)
	}

	deliveries, err := ch.Consume(q.Name, "", true, false, false, false, nil)
	if err != nil {
		return failed.Because("failed to register a consumer:", err)
	}

	var db *sql.DB
	var insert *sql.Stmt
	if spec.Store != "" {
		db, err = sql.Open("sqlite", store.WriteDSN(spec.Store))
		if err != nil {
			return failed.Because("failed to open store:", err)
		}
		if _, err := db.Exec(schemaSQL); err != nil {
			_ = db.Close()
			return failed.Because("failed to create event table:", err)
		}
		insert, err = db.Prepare(insertSQL)
		if err != nil {
			_ = db.Close()
			return failed.Because("failed to prepare insert:", err)
		}
		defer func() {
			_ = insert.Close()
			_ = db.Close()
		}()
	}

	ready()
	for {
		select {
		case <-ctx.Done():
			return nil
		case amqpErr, ok := <-closeCh:
			if !ok {
				return failed.Because("amqp connection closed", nil)
			}
			if amqpErr != nil {
				return failed.Because("amqp connection closed:", amqpErr)
			}
			return failed.Because("amqp connection closed", nil)
		case d, ok := <-deliveries:
			if !ok {
				return failed.Because("consumer channel closed", nil)
			}
			if insert != nil {
				if _, err := insert.Exec(d.Exchange, d.RoutingKey, d.CorrelationId, d.ReplyTo, fmt.Sprint(d.Headers), string(d.Body)); err != nil {
					return failed.Because("failed to store event:", err)
				}
			}
			onMsg(d)
		}
	}
}

const schemaSQL = `CREATE TABLE IF NOT EXISTS event
(
  "id"             INTEGER NOT NULL PRIMARY KEY AUTOINCREMENT,
  "timestamp"      TIMESTAMP DEFAULT (DATETIME(CURRENT_TIMESTAMP, 'localtime')),
  "exchange"       TEXT,
  "routing_key"    TEXT,
  "correlation_id" TEXT,
  "reply_to"       TEXT,
  "headers"        TEXT,
  "body"           TEXT
);
CREATE INDEX IF NOT EXISTS event_timestamp ON event("timestamp");`

const insertSQL = `INSERT INTO event(exchange, routing_key, correlation_id, reply_to, headers, body)
VALUES (?, ?, ?, ?, ?, ?)`
