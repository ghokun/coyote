package ipc_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/ghokun/coyote/internal/api"
	"github.com/ghokun/coyote/internal/ipc"
)

type stubScenarios struct{ err error }

func (s stubScenarios) Run(api.StartScenarioRequest) (api.ScenarioRun, error) {
	return api.ScenarioRun{ID: "r1"}, s.err
}
func (s stubScenarios) Get(id string) (api.ScenarioRun, error) {
	if id != "r1" {
		return api.ScenarioRun{}, &api.ScenarioNotFoundError{ID: id}
	}
	return api.ScenarioRun{ID: id, Status: api.RunRunning}, nil
}
func (s stubScenarios) List() []api.ScenarioRun { return []api.ScenarioRun{} }
func (s stubScenarios) Stop(id string) (api.ScenarioRun, error) {
	return api.ScenarioRun{ID: id, Status: api.RunStopped}, nil
}
func (s stubScenarios) Delete(id string) (api.ScenarioRun, error) { return s.Get(id) }

func TestScenarioRoutes(t *testing.T) {
	h := ipc.NewHandler(newStub(), ipc.Config{Scenarios: stubScenarios{}})
	cases := []struct {
		method, path string
		body         any
		status       int
		contains     string
	}{
		{"POST", "/v1/scenarios", api.StartScenarioRequest{URL: "amqp://h", Scenario: []byte(`{}`)}, 201, `"id":"r1"`},
		{"GET", "/v1/scenarios", nil, 200, `"runs":[]`},
		{"GET", "/v1/scenarios/r1", nil, 200, `"running"`},
		{"GET", "/v1/scenarios/zz", nil, 404, `"scenario_not_found"`},
		{"POST", "/v1/scenarios/r1/stop", nil, 200, `"stopped"`},
		{"DELETE", "/v1/scenarios/r1", nil, 200, `"id":"r1"`},
	}
	for _, c := range cases {
		rec := do(t, h, c.method, c.path, c.body)
		if rec.Code != c.status || !strings.Contains(rec.Body.String(), c.contains) {
			t.Errorf("%s %s = %d %s", c.method, c.path, rec.Code, rec.Body.String())
		}
	}
}

func TestPublishDisabledIsForbidden(t *testing.T) {
	h := ipc.NewHandler(newStub(), ipc.Config{Scenarios: stubScenarios{err: api.ErrPublishDisabled}})
	rec := do(t, h, http.MethodPost, "/v1/scenarios", api.StartScenarioRequest{Scenario: []byte(`{}`)})
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), api.CodePublishDisabled) {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
}
