package match

import (
	"encoding/json"
	"testing"

	"github.com/ghokun/coyote/internal/api"
)

func TestTopic(t *testing.T) {
	cases := []struct {
		pattern, key string
		want         bool
	}{
		{"order.created", "order.created", true},
		{"order.created", "order.paid", false},
		{"order.*", "order.paid", true},
		{"order.*", "order.paid.eu", false},
		{"order.*", "order", false},
		{"order.#", "order", true},
		{"order.#", "order.paid.eu", true},
		{"#", "", true},
		{"#", "a.b.c", true},
		{"#.eu", "eu", true},
		{"#.eu", "order.paid.eu", true},
		{"#.eu", "order.eu.paid", false},
		{"a.#.b", "a.b", true},
		{"a.#.b", "a.x.y.b", true},
		{"a.#.#.b", "a.b", true},
		{"*.*", "a.b", true},
		{"*.*", "a", false},
	}
	for _, c := range cases {
		if got := Topic(c.pattern, c.key); got != c.want {
			t.Errorf("Topic(%q, %q) = %v, want %v", c.pattern, c.key, got, c.want)
		}
	}
}

func TestMatch(t *testing.T) {
	msg := Message{
		Exchange: "orders", RoutingKey: "order.created",
		Headers: map[string]any{"tenant": "acme", "attempt": int32(2)},
		Body:    []byte(`{"order": 9007199254740993, "customer": "acme", "items": [{"sku": "a", "qty": 1}]}`),
	}
	body := func(j string) api.Criteria {
		return api.Criteria{Exchange: "orders", Body: &api.BodyCriteria{JSON: json.RawMessage(j)}}
	}
	cases := []struct {
		name string
		c    api.Criteria
		want bool
	}{
		{"exchange only", api.Criteria{Exchange: "orders"}, true},
		{"other exchange", api.Criteria{Exchange: "payments"}, false},
		{"routing key", api.Criteria{Exchange: "orders", RoutingKey: "order.*"}, true},
		{"header", api.Criteria{Exchange: "orders", Headers: map[string]string{"tenant": "acme", "attempt": "2"}}, true},
		{"missing header", api.Criteria{Exchange: "orders", Headers: map[string]string{"nope": ""}}, false},
		{"contains", api.Criteria{Exchange: "orders", Body: &api.BodyCriteria{Contains: `"acme"`}}, true},
		{"json subset", body(`{"customer":"acme"}`), true},
		{"json nested", body(`{"items":[{"sku":"a"}]}`), true},
		{"json wrong value", body(`{"customer":"globex"}`), false},
		{"json array length", body(`{"items":[]}`), false},
		{"json big int exact", body(`{"order":9007199254740993}`), true},
		{"json big int off by one", body(`{"order":9007199254740992}`), false},
		{"json number forms", body(`{"items":[{"qty":1.0}]}`), true},
		{"json missing field is not null", body(`{"nope":null}`), false},
	}
	for _, c := range cases {
		if got := Match(c.c, msg); got != c.want {
			t.Errorf("%s: Match = %v, want %v", c.name, got, c.want)
		}
	}
	notJSON := Message{Exchange: "orders", Body: []byte("plain text")}
	if Match(body(`{}`), notJSON) {
		t.Error("a non-JSON body must not match JSON criteria")
	}
}
