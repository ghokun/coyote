package mock

import (
	"testing"
	"time"

	"github.com/ghokun/coyote/internal/api"
	"github.com/ghokun/coyote/internal/match"
)

var t0 = time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

func TestVerdicts(t *testing.T) {
	m := match.Message{Exchange: "e", RoutingKey: "k"}
	exp := func(x api.Expectation) api.Expectation {
		x.Name, x.Match = "x", api.Criteria{Exchange: "e"}
		return x
	}
	cases := []struct {
		name       string
		exp        api.Expectation
		at         []time.Duration // when matching messages arrive
		now        time.Duration
		live, done string // verdict at "now", and after stopping
	}{
		{"atLeast default, nothing", exp(api.Expectation{}), nil, time.Second, "pending", "failed"},
		{"atLeast default, met", exp(api.Expectation{}), []time.Duration{1}, time.Second, "passed", "passed"},
		{"atLeast 2, one", exp(api.Expectation{AtLeast: 2}), []time.Duration{1}, time.Second, "pending", "failed"},
		{"exactly 1 stays pending until stop", exp(api.Expectation{Exactly: 1}), []time.Duration{1}, time.Second, "pending", "passed"},
		{"exactly 1 exceeded fails at once", exp(api.Expectation{Exactly: 1}), []time.Duration{1, 2}, time.Second, "failed", "failed"},
		{"never stays pending until stop", exp(api.Expectation{Never: true}), nil, time.Second, "pending", "passed"},
		{"never happened", exp(api.Expectation{Never: true}), []time.Duration{1}, time.Second, "failed", "failed"},
		{"within elapsed", exp(api.Expectation{Within: "2s"}), nil, 3 * time.Second, "failed", "failed"},
		{"within, in time", exp(api.Expectation{Within: "2s"}), []time.Duration{time.Second}, 3 * time.Second, "passed", "passed"},
		{"within, too late", exp(api.Expectation{Within: "2s"}), []time.Duration{3 * time.Second}, 4 * time.Second, "failed", "failed"},
		{"never within elapses green", exp(api.Expectation{Never: true, Within: "2s"}), nil, 3 * time.Second, "passed", "passed"},
		{"never within ignores later", exp(api.Expectation{Never: true, Within: "2s"}), []time.Duration{3 * time.Second}, 4 * time.Second, "passed", "passed"},
		{"exactly within settles at deadline", exp(api.Expectation{Exactly: 1, Within: "2s"}), []time.Duration{time.Second}, 3 * time.Second, "passed", "passed"},
	}
	for _, c := range cases {
		e := newEvaluator([]api.Expectation{c.exp}, t0)
		for _, at := range c.at {
			e.observe(m, t0.Add(at))
		}
		e.expire(t0.Add(c.now))
		if got := e.verdict(); got != c.live {
			t.Errorf("%s: live = %s, want %s", c.name, got, c.live)
		}
		e.finish(t0.Add(c.now))
		if got := e.verdict(); got != c.done {
			t.Errorf("%s: after stop = %s, want %s", c.name, got, c.done)
		}
	}
}
