//go:build integration

package integration

import (
	"testing"
	"time"

	"github.com/ghokun/coyote/internal/api"
	"github.com/ghokun/coyote/internal/mock"
	amqp "github.com/rabbitmq/amqp091-go"
)

func waitRun(t *testing.T, m *mock.Manager, id string, cond func(api.ScenarioRun) bool) api.ScenarioRun {
	t.Helper()
	var run api.ScenarioRun
	eventually(t, 10*time.Second, "scenario run state", func() bool {
		var err error
		run, err = m.Get(id)
		return err == nil && cond(run)
	})
	return run
}

// Start returns only once bindings are in place, so traffic published right
// afterwards is captured.
func TestMockObservesExpectations(t *testing.T) {
	ex := declareExchange(t)
	m := mock.NewManager(mock.Options{})
	t.Cleanup(m.Close)

	run, err := m.Start(mock.Broker{URL: amqpURL(t)}, api.Scenario{Name: "observe", Expect: []api.Expectation{
		{Name: "paid", Match: api.Criteria{Exchange: ex, RoutingKey: "order.paid", Body: &api.BodyCriteria{Contains: "acme"}}},
		{Name: "created once", Match: api.Criteria{Exchange: ex, RoutingKey: "order.created"}, Exactly: 1},
		{Name: "never cancelled", Match: api.Criteria{Exchange: ex, RoutingKey: "order.cancelled"}, Never: true},
	}})
	if err != nil {
		t.Fatal(err)
	}
	publish(t, ex, "order.created", amqp.Publishing{Body: []byte("x")})
	publish(t, ex, "order.paid", amqp.Publishing{Body: []byte("globex")})
	publish(t, ex, "order.paid", amqp.Publishing{Body: []byte("acme")})
	got := waitRun(t, m, run.ID, func(r api.ScenarioRun) bool { return r.Expectations[0].State == api.VerdictPassed })
	if got.Result != api.VerdictPending {
		t.Fatalf("result while running = %s", got.Result)
	}
	got, err = m.Stop(run.ID)
	if err != nil || got.Result != api.VerdictPassed {
		t.Fatalf("final = %+v, %v", got, err)
	}
}

func TestMockMissingExchangeFailsToStart(t *testing.T) {
	m := mock.NewManager(mock.Options{})
	_, err := m.Start(mock.Broker{URL: amqpURL(t)}, api.Scenario{Name: "s", Expect: []api.Expectation{
		{Name: "x", Match: api.Criteria{Exchange: uniq("missing")}},
	}})
	if !api.IsBadRequest(err) {
		t.Fatalf("err = %v, want a start failure", err)
	}
}

// A rule replies to the sender's reply queue and publishes an event, and the
// expectations see the published event.
func TestMockPublishActions(t *testing.T) {
	requests, events := declareExchange(t), declareExchange(t)
	m := mock.NewManager(mock.Options{AllowPublish: true})
	t.Cleanup(m.Close)

	conn := dial(t)
	ch, err := conn.Channel()
	if err != nil {
		t.Fatal(err)
	}
	replyQ, err := ch.QueueDeclare("", false, true, true, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	replies, err := ch.Consume(replyQ.Name, "", true, true, false, false, nil)
	if err != nil {
		t.Fatal(err)
	}

	run, err := m.Start(mock.Broker{URL: amqpURL(t)}, api.Scenario{
		Name: "pay",
		Rules: []api.Rule{{
			When: api.Criteria{Exchange: requests, RoutingKey: "pay", Body: &api.BodyCriteria{JSON: []byte(`{"customer":"acme"}`)}},
			Then: []api.Action{
				{Publish: &api.Publish{RoutingKey: "{{.replyTo}}", Body: `{"order":{{.body.order}},"customer":{{json .body.customer}}}`, Delay: "50ms"}},
				{Publish: &api.Publish{Exchange: events, RoutingKey: "paid", Body: "ok"}},
				{Publish: &api.Publish{Exchange: events, RoutingKey: "nobody.listens", Body: "ok"}},
			},
		}},
		Expect: []api.Expectation{{Name: "paid event", Match: api.Criteria{Exchange: events, RoutingKey: "paid"}, Exactly: 1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	publish(t, requests, "pay", amqp.Publishing{Body: []byte(`{"order":9007199254740993,"customer":"acme"}`), ReplyTo: replyQ.Name, CorrelationId: "c-9"})

	select {
	case d := <-replies:
		if string(d.Body) != `{"order":9007199254740993,"customer":"acme"}` || d.CorrelationId != "c-9" {
			t.Fatalf("reply = %s correlation %q", d.Body, d.CorrelationId)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no reply from the mock")
	}
	waitRun(t, m, run.ID, func(r api.ScenarioRun) bool { return r.Rules[0].Published == 3 && r.Expectations[0].Count == 1 })
	got, err := m.Stop(run.ID)
	if err != nil || got.Result != api.VerdictPassed || got.Rules[0].Unroutable != 1 {
		t.Fatalf("final = %+v, %v", got, err)
	}
}

// A rule that matches its own output is stopped by the hop limit.
func TestMockLoopIsBounded(t *testing.T) {
	ex := declareExchange(t)
	m := mock.NewManager(mock.Options{AllowPublish: true})
	t.Cleanup(m.Close)
	run, err := m.Start(mock.Broker{URL: amqpURL(t)}, api.Scenario{Name: "loop", Rules: []api.Rule{{
		When: api.Criteria{Exchange: ex},
		Then: []api.Action{{Publish: &api.Publish{Exchange: ex, RoutingKey: "again"}}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	publish(t, ex, "go", amqp.Publishing{})
	got := waitRun(t, m, run.ID, func(r api.ScenarioRun) bool { return r.Result == api.VerdictError })
	time.Sleep(300 * time.Millisecond)
	got, _ = m.Get(run.ID)
	if got.Rules[0].Published != 5 {
		t.Fatalf("published %d messages, want the loop to stop after 5", got.Rules[0].Published)
	}
}

// Publishing to an exchange that doesn't exist is reported, not swallowed.
func TestMockPublishToMissingExchange(t *testing.T) {
	ex := declareExchange(t)
	m := mock.NewManager(mock.Options{AllowPublish: true})
	t.Cleanup(m.Close)
	run, err := m.Start(mock.Broker{URL: amqpURL(t)}, api.Scenario{Name: "s", Rules: []api.Rule{{
		When: api.Criteria{Exchange: ex},
		Then: []api.Action{{Publish: &api.Publish{Exchange: uniq("missing")}}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	publish(t, ex, "go", amqp.Publishing{})
	got := waitRun(t, m, run.ID, func(r api.ScenarioRun) bool { return r.Result == api.VerdictError })
	if got.Rules[0].Errors != 1 || got.Rules[0].Published != 0 {
		t.Fatalf("rule = %+v", got.Rules[0])
	}
}
