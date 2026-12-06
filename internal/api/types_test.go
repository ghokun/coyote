package api

import (
	"encoding/json"
	"testing"
)

// The wire format is camelCase everywhere (/v1 contract).
func TestMessageJSONIsCamelCase(t *testing.T) {
	b, err := json.Marshal(Message{ID: 1, Timestamp: "t", Exchange: "e", RoutingKey: "k", CorrelationID: "c", ReplyTo: "r", Headers: "h", Body: "b"})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"id":1,"timestamp":"t","exchange":"e","routingKey":"k","correlationId":"c","replyTo":"r","headers":"h","body":"b"}`
	if string(b) != want {
		t.Fatalf("got  %s\nwant %s", b, want)
	}
}
