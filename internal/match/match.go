// Package match decides whether a message satisfies api.Criteria.
package match

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"strings"

	"github.com/ghokun/coyote/internal/api"
)

// Message is the part of a delivery that criteria can look at.
type Message struct {
	Exchange   string
	RoutingKey string
	Headers    map[string]any
	Body       []byte
}

// Match reports whether m satisfies c.
func Match(c api.Criteria, m Message) bool {
	if c.Exchange != m.Exchange {
		return false
	}
	if c.RoutingKey != "" && !Topic(c.RoutingKey, m.RoutingKey) {
		return false
	}
	for name, want := range c.Headers {
		got, ok := m.Headers[name]
		if !ok || fmt.Sprint(got) != want {
			return false
		}
	}
	if b := c.Body; b != nil {
		if b.Contains != "" && !bytes.Contains(m.Body, []byte(b.Contains)) {
			return false
		}
		if len(b.JSON) > 0 && !jsonContains(b.JSON, m.Body) {
			return false
		}
	}
	return true
}

// Topic matches a routing key the way a RabbitMQ topic exchange does: words
// are separated by dots, * matches exactly one word and # zero or more.
func Topic(pattern, key string) bool {
	return words(strings.Split(pattern, "."), strings.Split(key, "."))
}

func words(p, k []string) bool {
	// ok[j] reports whether the pattern consumed so far matches k[:j].
	ok := make([]bool, len(k)+1)
	ok[0] = true
	for _, w := range p {
		next := make([]bool, len(k)+1)
		for j := range next {
			switch {
			case w == "#":
				next[j] = ok[j] || (j > 0 && next[j-1])
			case j > 0:
				next[j] = ok[j-1] && (w == "*" || w == k[j-1])
			}
		}
		ok = next
	}
	return ok[len(k)]
}

// DecodeJSON parses exactly one JSON value, keeping numbers exact.
func DecodeJSON(data []byte) (any, error) {
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		return nil, err
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("trailing data after JSON value")
	}
	return v, nil
}

func jsonContains(want json.RawMessage, body []byte) bool {
	w, err := DecodeJSON(want)
	if err != nil {
		return false
	}
	got, err := DecodeJSON(body)
	if err != nil {
		return false
	}
	return subset(w, got)
}

func subset(want, got any) bool {
	switch w := want.(type) {
	case map[string]any:
		g, ok := got.(map[string]any)
		if !ok {
			return false
		}
		for k, v := range w {
			if gv, present := g[k]; !present || !subset(v, gv) {
				return false
			}
		}
		return true
	case []any:
		g, ok := got.([]any)
		if !ok || len(g) != len(w) {
			return false
		}
		for i := range w {
			if !subset(w[i], g[i]) {
				return false
			}
		}
		return true
	case json.Number:
		g, ok := got.(json.Number)
		if !ok {
			return false
		}
		a, okA := new(big.Rat).SetString(w.String())
		b, okB := new(big.Rat).SetString(g.String())
		return okA && okB && a.Cmp(b) == 0
	default:
		return want == got
	}
}
