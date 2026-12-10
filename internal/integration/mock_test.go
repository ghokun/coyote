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
	m := mock.NewManager()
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
	m := mock.NewManager()
	_, err := m.Start(mock.Broker{URL: amqpURL(t)}, api.Scenario{Name: "s", Expect: []api.Expectation{
		{Name: "x", Match: api.Criteria{Exchange: uniq("missing")}},
	}})
	if !api.IsBadRequest(err) {
		t.Fatalf("err = %v, want a start failure", err)
	}
}
