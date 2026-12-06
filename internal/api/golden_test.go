package api_test

import (
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ghokun/coyote/internal/api"
)

var update = flag.Bool("update", false, "rewrite golden files")

// Golden files pin the /v1 wire format. A diff here is a contract change:
// additive is fine, anything else needs /v2.
func golden(t *testing.T, name string, v any) {
	t.Helper()
	got, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	got = append(got, '\n')
	path := filepath.Join("testdata", name+".golden.json")
	if *update {
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Fatalf("%s drifted from golden file\n got: %s\nwant: %s", name, got, want)
	}
}

func TestGoldenTask(t *testing.T) {
	last := time.Date(2026, 12, 6, 12, 30, 0, 0, time.UTC)
	golden(t, "task", api.Task{
		ID:            "0b0c1c3e-0000-4000-8000-000000000001",
		URL:           api.RedactURL("amqps://user:hunter2@mq.example.com/vhost"),
		Exchanges:     map[string]string{"orders": "#"},
		Queue:         "coyote-interceptor",
		QueueExplicit: true,
		Store:         "events.sqlite",
		Silent:        true,
		Status:        api.StatusRunning,
		CreatedAt:     time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC),
		Stats:         api.TaskStats{ReceivedCount: 42, LastMessageAt: &last},
	})
}

func TestGoldenMessage(t *testing.T) {
	golden(t, "message", api.MessagesResponse{Total: 1, Messages: []api.Message{{
		ID: 7, Timestamp: "2026-12-06 12:30:00", Exchange: "orders", RoutingKey: "orders.created",
		CorrelationID: "c-1", ReplyTo: "reply-q", Headers: `{"k":"v"}`, Body: `{"n":1}`,
	}}})
}

func TestGoldenError(t *testing.T) {
	golden(t, "error", api.ErrorEnvelope{Error: api.ErrorBody{
		Code: api.CodeIllegalTransition, Message: `cannot pause task in status "stopped"`,
	}})
}

// Secrets are write-only: the Task view must have no field that could carry one.
func TestTaskJSONHasNoSecretFields(t *testing.T) {
	b, _ := json.Marshal(api.Task{URL: api.RedactURL("amqps://u:pw@h")})
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	for _, k := range []string{"password", "oauthToken", "token", "secret"} {
		if _, ok := m[k]; ok {
			t.Errorf("Task JSON exposes %q", k)
		}
	}
	if m["url"] != "amqps://u@h" {
		t.Errorf("url = %v, want redacted", m["url"])
	}
}
