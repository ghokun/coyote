package mock

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ghokun/coyote/internal/api"
	amqp "github.com/rabbitmq/amqp091-go"
)

type sent struct {
	exchange, key string
	msg           amqp.Publishing
}

type fakePublisher struct {
	out chan sent
	err error
}

func (f *fakePublisher) publish(_ context.Context, exchange, key string, msg amqp.Publishing) (bool, error) {
	if f.err != nil {
		return false, f.err
	}
	f.out <- sent{exchange, key, msg}
	return true, nil
}
func (f *fakePublisher) close() {}

func start(t *testing.T, p *fakePublisher, actions ...api.Publish) (*Manager, *fakeBroker, string) {
	t.Helper()
	f := &fakeBroker{}
	m := newTestManager(f)
	m.opts.AllowPublish = true
	m.publisher = func(Broker) publisher { return p }
	rule := api.Rule{When: api.Criteria{Exchange: "in"}}
	for _, a := range actions {
		rule.Then = append(rule.Then, api.Action{Publish: &a})
	}
	run, err := m.Start(Broker{}, api.Scenario{Name: "s", Rules: []api.Rule{rule}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	return m, f, run.ID
}

func receive(t *testing.T, p *fakePublisher) sent {
	t.Helper()
	select {
	case s := <-p.out:
		return s
	case <-time.After(5 * time.Second):
		t.Fatal("nothing published")
		return sent{}
	}
}

func eventually(t *testing.T, cond func() bool) {
	t.Helper()
	for range 500 {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("condition never met")
}

func TestActionsRenderFromTheMessage(t *testing.T) {
	p := &fakePublisher{out: make(chan sent, 10)}
	_, f, _ := start(t, p, api.Publish{
		Exchange: "out", RoutingKey: "re.{{.routingKey}}", Body: `{"id":{{.body.id}},"who":{{json .headers.who}}}`,
		Headers: map[string]string{"source": "{{.exchange}}"},
	})
	f.hooks.OnMessage(amqp.Delivery{Exchange: "in", RoutingKey: "k", CorrelationId: "c", Body: []byte(`{"id":12345678901234567}`), Headers: amqp.Table{"who": `a"b`}})
	got := receive(t, p)
	if got.exchange != "out" || got.key != "re.k" || string(got.msg.Body) != `{"id":12345678901234567,"who":"a\"b"}` {
		t.Fatalf("published %s %s %s", got.exchange, got.key, got.msg.Body)
	}
	if got.msg.CorrelationId != "c" || got.msg.Headers["source"] != "in" || got.msg.Headers[HopHeader] != int64(1) {
		t.Fatalf("properties = %+v", got.msg)
	}
}

func TestFailedActionsMakeTheRunAnError(t *testing.T) {
	cases := map[string]struct {
		pub  api.Publish
		fail error
	}{
		"missing template field": {pub: api.Publish{Exchange: "out", Body: "{{.body.nope}}"}},
		"publish error":          {pub: api.Publish{Exchange: "out"}, fail: errors.New("boom")},
	}
	for name, c := range cases {
		p := &fakePublisher{out: make(chan sent, 1), err: c.fail}
		m, f, id := start(t, p, c.pub)
		f.hooks.OnMessage(amqp.Delivery{Exchange: "in", Body: []byte(`{}`)})
		eventually(t, func() bool { r, _ := m.Get(id); return r.Result == api.VerdictError })
		if r, _ := m.Get(id); r.Rules[0].Errors != 1 || r.Rules[0].Published != 0 {
			t.Errorf("%s: rule = %+v", name, r.Rules[0])
		}
	}
}

func TestStopCancelsDelayedActions(t *testing.T) {
	p := &fakePublisher{out: make(chan sent, 1)}
	m, f, id := start(t, p, api.Publish{Exchange: "out", Delay: "1m"})
	f.hooks.OnMessage(amqp.Delivery{Exchange: "in"})
	began := time.Now()
	r, err := m.Stop(id)
	if err != nil || time.Since(began) > 5*time.Second || len(p.out) != 0 || r.Rules[0].Matched != 1 {
		t.Fatalf("stop: %v after %s, published %d, rule %+v", err, time.Since(began), len(p.out), r.Rules)
	}
}

func TestBadTemplateIsRejectedAtStart(t *testing.T) {
	m := newTestManager(&fakeBroker{})
	m.opts.AllowPublish = true
	_, err := m.Start(Broker{}, api.Scenario{Name: "s", Rules: []api.Rule{{
		When: api.Criteria{Exchange: "in"}, Then: []api.Action{{Publish: &api.Publish{Exchange: "o", Body: "{{"}}},
	}}})
	if !api.IsBadRequest(err) {
		t.Fatalf("err = %v", err)
	}
}
