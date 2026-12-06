//go:build integration

// Package integration runs coyote against a real RabbitMQ broker.
//
// The broker is provided by the environment (a CI service container or a local
// `docker run`), so the module needs no container library:
//
//	docker run --rm -p 5672:5672 -p 15672:15672 rabbitmq:4-management
//	COYOTE_TEST_AMQP_URL=amqp://guest:guest@localhost:5672/ \
//	COYOTE_TEST_AMQP_MGMT_URL=http://localhost:15672 \
//	  go test -tags integration ./internal/integration/...
//
// Tests are skipped when COYOTE_TEST_AMQP_URL is unset. The management URL is
// optional and only needed by the reconnect test.
package integration

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
)

func amqpURL(t *testing.T) string {
	t.Helper()
	u := os.Getenv("COYOTE_TEST_AMQP_URL")
	if u == "" {
		t.Skip("COYOTE_TEST_AMQP_URL not set; skipping integration test")
	}
	return u
}

var seq atomic.Int64

// uniq returns a broker-safe name unique to this test run, so tests can share
// one broker without clashing.
func uniq(prefix string) string {
	return fmt.Sprintf("coyote-it-%s-%d-%d", prefix, time.Now().UnixNano(), seq.Add(1))
}

func dial(t *testing.T) *amqp.Connection {
	t.Helper()
	conn, err := amqp.Dial(amqpURL(t))
	if err != nil {
		t.Fatalf("dial broker: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

// declareExchange creates a topic exchange (coyote only binds to existing
// ones) and removes it when the test ends.
func declareExchange(t *testing.T) string {
	t.Helper()
	name := uniq("ex")
	conn := dial(t)
	ch, err := conn.Channel()
	if err != nil {
		t.Fatal(err)
	}
	if err := ch.ExchangeDeclare(name, "topic", true, false, false, false, nil); err != nil {
		t.Fatalf("declare exchange: %v", err)
	}
	t.Cleanup(func() {
		if c, err := amqp.Dial(amqpURL(t)); err == nil {
			defer c.Close()
			if ch, err := c.Channel(); err == nil {
				_ = ch.ExchangeDelete(name, false, false)
			}
		}
	})
	return name
}

// publish sends one message over a fresh connection, so it keeps working when
// a test has just killed every connection on the broker.
func publish(t *testing.T, exchange, key string, msg amqp.Publishing) {
	t.Helper()
	conn, err := amqp.Dial(amqpURL(t))
	if err != nil {
		t.Fatalf("publish: dial: %v", err)
	}
	defer conn.Close()
	ch, err := conn.Channel()
	if err != nil {
		t.Fatalf("publish: channel: %v", err)
	}
	if err := ch.PublishWithContext(t.Context(), exchange, key, false, false, msg); err != nil {
		t.Fatalf("publish: %v", err)
	}
}

// queueExists reports whether the broker currently has the queue.
func queueExists(t *testing.T, name string) bool {
	t.Helper()
	conn := dial(t)
	ch, err := conn.Channel()
	if err != nil {
		t.Fatal(err)
	}
	_, err = ch.QueueDeclarePassive(name, false, false, false, false, nil)
	if err == nil {
		return true
	}
	// An exclusive queue owned by another connection answers 405
	// RESOURCE_LOCKED: it exists, we just can't touch it.
	var ae *amqp.Error
	return errors.As(err, &ae) && ae.Code == amqp.ResourceLocked
}

func eventually(t *testing.T, timeout time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("timed out after %s waiting for %s", timeout, what)
}

// killAllConnections closes every client connection through the RabbitMQ
// management API, simulating a broker or network failure. It skips the test
// when COYOTE_TEST_AMQP_MGMT_URL is unset.
func killAllConnections(t *testing.T) {
	t.Helper()
	mgmt := os.Getenv("COYOTE_TEST_AMQP_MGMT_URL")
	if mgmt == "" {
		t.Skip("COYOTE_TEST_AMQP_MGMT_URL not set; skipping reconnect test")
	}
	u, err := url.Parse(amqpURL(t))
	if err != nil || u.User == nil {
		t.Fatalf("need credentials in COYOTE_TEST_AMQP_URL: %v", err)
	}
	pass, _ := u.User.Password()
	call := func(method, path string) (*http.Response, error) {
		req, _ := http.NewRequest(method, strings.TrimRight(mgmt, "/")+path, nil)
		req.SetBasicAuth(u.User.Username(), pass)
		return http.DefaultClient.Do(req)
	}
	// The management API refreshes connection stats every few seconds, so a
	// connection opened a moment ago may not be listed yet.
	var conns []struct {
		Name string `json:"name"`
	}
	eventually(t, 30*time.Second, "management API to list connections", func() bool {
		resp, err := call(http.MethodGet, "/api/connections")
		if err != nil {
			t.Fatalf("management API: %v", err)
		}
		defer resp.Body.Close()
		conns = conns[:0]
		return json.NewDecoder(resp.Body).Decode(&conns) == nil && len(conns) > 0
	})
	for _, c := range conns {
		r, err := call(http.MethodDelete, "/api/connections/"+url.PathEscape(c.Name))
		if err != nil {
			t.Fatalf("closing connection %q: %v", c.Name, err)
		}
		r.Body.Close()
	}
}
