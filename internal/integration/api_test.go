//go:build integration

package integration

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ghokun/coyote/internal/api"
	"github.com/ghokun/coyote/internal/daemon"
	"github.com/ghokun/coyote/internal/ipc"
	amqp "github.com/rabbitmq/amqp091-go"
)

// startDaemon runs a real supervisor behind the real /v1 handler on loopback
// TCP and returns a CLI client wired to it through COYOTE_HOST.
func startDaemon(t *testing.T) *ipc.Client {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	sup, err := daemon.Open()
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(ipc.NewHandler(sup, ipc.Config{Version: "integration"}))
	t.Cleanup(func() {
		srv.Close()
		sup.ShutdownAll()
		_ = sup.Close()
	})
	t.Setenv("COYOTE_HOST", strings.TrimPrefix(srv.URL, "http://"))
	return ipc.NewClient()
}

func waitStatus(t *testing.T, c *ipc.Client, id string, want api.TaskStatus) api.Task {
	t.Helper()
	var task api.Task
	eventually(t, 15*time.Second, "task "+string(want), func() bool {
		var err error
		task, err = c.Get(id)
		return err == nil && task.Status == want
	})
	return task
}

func waitListening(t *testing.T, c *ipc.Client, id string, n int) {
	t.Helper()
	eventually(t, 15*time.Second, "task to be listening", func() bool {
		lines, err := c.Logs(id, 100)
		if err != nil {
			return false
		}
		count := 0
		for _, l := range lines {
			if strings.Contains(l, "listening exchange=") {
				count++
			}
		}
		return count >= n
	})
}

func messageTotal(c *ipc.Client, id string, f api.MessageFilter) int {
	r, err := c.Messages(id, api.MessagesQuery{Limit: 1, Filter: f})
	if err != nil {
		return -1
	}
	return r.Total
}

// The whole user journey through the HTTP API and the client: create, capture,
// query, pause/resume with a persistent queue, and remove with queue deletion.
func TestAPILifecycle(t *testing.T) {
	c := startDaemon(t)
	ex := declareExchange(t)
	queue := uniq("q")

	task, err := c.CreateTask(api.CreateTaskRequest{
		URL:       amqpURL(t),
		Exchanges: map[string]string{ex: "#"},
		Queue:     queue,
		Store:     t.TempDir() + "/events.sqlite",
		Silent:    true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if task.Status != api.StatusRunning {
		t.Fatalf("status = %s", task.Status)
	}
	waitListening(t, c, task.ID, 1)

	publish(t, ex, "orders.created", amqp.Publishing{Body: []byte("alpha"), CorrelationId: "c-1"})
	publish(t, ex, "orders.shipped", amqp.Publishing{Body: []byte("beta")})
	eventually(t, 10*time.Second, "2 messages", func() bool { return messageTotal(c, task.ID, api.MessageFilter{}) == 2 })

	if n := messageTotal(c, task.ID, api.MessageFilter{Body: "alp"}); n != 1 {
		t.Fatalf("body filter total = %d, want 1", n)
	}
	page, err := c.Messages(task.ID, api.MessagesQuery{Filter: api.MessageFilter{CorrelationID: "c-1"}})
	if err != nil || len(page.Messages) != 1 {
		t.Fatalf("filter by correlationId: %+v, %v", page, err)
	}
	one, err := c.Message(task.ID, page.Messages[0].ID)
	if err != nil || one.Body != "alpha" || one.RoutingKey != "orders.created" {
		t.Fatalf("message by id = %+v, %v", one, err)
	}
	if _, err := c.Message(task.ID, 9999); !api.HasCode(err, api.CodeMessageNotFound) {
		t.Fatalf("missing message err = %v", err)
	}

	// Pause keeps the queue: messages published meanwhile are delivered on resume.
	if _, err := c.Action(task.ID, "pause"); err != nil {
		t.Fatal(err)
	}
	waitStatus(t, c, task.ID, api.StatusPaused)
	if !queueExists(t, queue) {
		t.Fatal("pause must keep the queue")
	}
	publish(t, ex, "orders.created", amqp.Publishing{Body: []byte("while-paused-1")})
	publish(t, ex, "orders.created", amqp.Publishing{Body: []byte("while-paused-2")})
	if n := messageTotal(c, task.ID, api.MessageFilter{}); n != 2 {
		t.Fatalf("total while paused = %d, want 2", n)
	}
	if _, err := c.Action(task.ID, "pause"); !api.HasCode(err, api.CodeIllegalTransition) {
		t.Fatalf("double pause err = %v, want illegal_transition", err)
	}
	if _, err := c.Action(task.ID, "resume"); err != nil {
		t.Fatal(err)
	}
	eventually(t, 15*time.Second, "paused messages delivered after resume",
		func() bool { return messageTotal(c, task.ID, api.MessageFilter{}) == 4 })

	// stop keeps the queue too; rm with queue=delete removes it.
	if _, err := c.Action(task.ID, "stop"); err != nil {
		t.Fatal(err)
	}
	waitStatus(t, c, task.ID, api.StatusStopped)
	if !queueExists(t, queue) {
		t.Fatal("stop must keep the queue")
	}
	if _, err := c.Delete(task.ID, true, false); err != nil {
		t.Fatal(err)
	}
	if queueExists(t, queue) {
		t.Fatal("rm with queue=delete should remove the queue")
	}
	if _, err := c.Get(task.ID); !api.HasCode(err, api.CodeTaskNotFound) {
		t.Fatalf("get after rm err = %v", err)
	}
}

func TestAPIEphemeralTaskLeavesNoQueue(t *testing.T) {
	c := startDaemon(t)
	ex := declareExchange(t)
	task, err := c.CreateTask(api.CreateTaskRequest{URL: amqpURL(t), Exchanges: map[string]string{ex: "#"}, Silent: true})
	if err != nil {
		t.Fatal(err)
	}
	waitListening(t, c, task.ID, 1)
	if task.Queue == "" || task.QueueExplicit {
		t.Fatalf("task = %+v, want generated queue name", task)
	}
	if _, err := c.Action(task.ID, "stop"); err != nil {
		t.Fatal(err)
	}
	eventually(t, 10*time.Second, "ephemeral queue removal", func() bool { return !queueExists(t, task.Queue) })
}

// Messages are only available when the task has a store.
func TestAPINoStore(t *testing.T) {
	c := startDaemon(t)
	ex := declareExchange(t)
	task, err := c.CreateTask(api.CreateTaskRequest{URL: amqpURL(t), Exchanges: map[string]string{ex: "#"}, Silent: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Messages(task.ID, api.MessagesQuery{}); !api.HasCode(err, api.CodeNoStore) {
		t.Fatalf("err = %v, want no_store", err)
	}
}

// A broker connection drop is survived by reconnecting with the same queue.
func TestReconnectAfterConnectionLoss(t *testing.T) {
	c := startDaemon(t)
	ex := declareExchange(t)
	queue := uniq("q")
	task, err := c.CreateTask(api.CreateTaskRequest{
		URL: amqpURL(t), Exchanges: map[string]string{ex: "#"}, Queue: queue,
		Store: t.TempDir() + "/events.sqlite", Silent: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = c.Delete(task.ID, true, false) })
	waitListening(t, c, task.ID, 1)
	publish(t, ex, "k", amqp.Publishing{Body: []byte("before")})
	eventually(t, 10*time.Second, "first message", func() bool { return messageTotal(c, task.ID, api.MessageFilter{}) == 1 })

	killAllConnections(t)

	waitListening(t, c, task.ID, 2) // a second "listening" line means it re-bound
	publish(t, ex, "k", amqp.Publishing{Body: []byte("after")})
	eventually(t, 15*time.Second, "message after reconnect", func() bool { return messageTotal(c, task.ID, api.MessageFilter{}) == 2 })
	if got := waitStatus(t, c, task.ID, api.StatusRunning); got.Stats.ReceivedCount < 2 {
		t.Fatalf("receivedCount = %d, want >= 2", got.Stats.ReceivedCount)
	}
}
