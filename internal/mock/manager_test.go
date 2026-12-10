package mock

import (
	"context"
	"errors"
	"testing"

	"github.com/ghokun/coyote/internal/api"
	"github.com/ghokun/coyote/internal/consume"
	amqp "github.com/rabbitmq/amqp091-go"
)

// fakeBroker is a consume function the test drives by hand.
type fakeBroker struct {
	spec  consume.Spec
	hooks consume.Hooks
	fail  error // fail before becoming ready
}

func (f *fakeBroker) consume(ctx context.Context, spec consume.Spec, hooks consume.Hooks) error {
	f.spec, f.hooks = spec, hooks
	if f.fail != nil {
		hooks.OnDisconnect(f.fail)
		<-ctx.Done()
		return nil
	}
	hooks.OnReady()
	<-ctx.Done()
	return nil
}

func newTestManager(f *fakeBroker) *Manager {
	m := NewManager(Options{})
	m.consume = f.consume
	return m
}

func scenario() api.Scenario {
	return api.Scenario{Name: "s", Expect: []api.Expectation{
		{Name: "paid", Match: api.Criteria{Exchange: "pay", RoutingKey: "paid"}},
		{Name: "never cancelled", Match: api.Criteria{Exchange: "orders", RoutingKey: "cancelled"}, Never: true},
		{Name: "any order", Match: api.Criteria{Exchange: "orders"}},
	}}
}

func TestRunLifecycle(t *testing.T) {
	f := &fakeBroker{}
	m := newTestManager(f)
	run, err := m.Start(Broker{URL: "amqp://u:p@h"}, scenario())
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != api.RunRunning || run.Result != api.VerdictPending {
		t.Fatalf("run = %+v", run)
	}
	want := []consume.Binding{{Exchange: "pay", RoutingKey: "paid"}, {Exchange: "orders", RoutingKey: "cancelled"}, {Exchange: "orders", RoutingKey: "#"}}
	if len(f.spec.Bindings) != len(want) {
		t.Fatalf("bindings = %v", f.spec.Bindings)
	}
	f.hooks.OnMessage(amqp.Delivery{Exchange: "pay", RoutingKey: "paid"})
	f.hooks.OnMessage(amqp.Delivery{Exchange: "orders", RoutingKey: "created"})
	run, _ = m.Get(run.ID)
	if run.Result != api.VerdictPending || run.Expectations[0].State != api.VerdictPassed {
		t.Fatalf("live = %+v", run)
	}
	run, err = m.Stop(run.ID)
	if err != nil || run.Result != api.VerdictPassed || run.StoppedAt == nil {
		t.Fatalf("stopped = %+v, %v", run, err)
	}
	if _, err := m.Delete(run.ID); err != nil || len(m.List()) != 0 {
		t.Fatalf("delete: %v, left %d", err, len(m.List()))
	}
	var nf *api.ScenarioNotFoundError
	if _, err := m.Get(run.ID); !errors.As(err, &nf) {
		t.Fatalf("err = %v, want not found", err)
	}
}

func TestLostConnectionMakesTheResultUntrustworthy(t *testing.T) {
	f := &fakeBroker{}
	m := newTestManager(f)
	run, err := m.Start(Broker{}, api.Scenario{Name: "s", Expect: []api.Expectation{{Name: "n", Match: api.Criteria{Exchange: "e"}, Never: true}}})
	if err != nil {
		t.Fatal(err)
	}
	f.hooks.OnDisconnect(errors.New("reset by peer"))
	run, _ = m.Stop(run.ID)
	if run.Result != api.VerdictError || run.Error == "" {
		t.Fatalf("a gap must not pass a 'never': %+v", run)
	}
}

func TestStartFailsWhenTheBrokerIsUnreachable(t *testing.T) {
	m := newTestManager(&fakeBroker{fail: errors.New("connection refused")})
	_, err := m.Start(Broker{}, scenario())
	if !api.IsBadRequest(err) || len(m.List()) != 0 {
		t.Fatalf("err = %v, runs = %d", err, len(m.List()))
	}
}

func TestRulesAreRefusedWithoutPublishing(t *testing.T) {
	m := newTestManager(&fakeBroker{})
	s := api.Scenario{Name: "s", Rules: []api.Rule{{When: api.Criteria{Exchange: "a"}, Then: []api.Action{{Publish: &api.Publish{Exchange: "b"}}}}}}
	if _, err := m.Start(Broker{}, s); !errors.Is(err, api.ErrPublishDisabled) {
		t.Fatalf("err = %v", err)
	}
}
