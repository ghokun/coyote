package scenariocli

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ghokun/coyote/internal/api"
)

func write(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "s.yaml")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// The example from the roadmap must stay loadable.
const example = `
name: order-payment
rules:
  - name: ask for payment
    when: { exchange: orders, routingKey: order.created, body: { json: { customer: acme } } }
    then:
      - publish:
          exchange: payments
          routingKey: payment.requested
          delay: 200ms
          body: '{"order": {{ .body.order }}}'
expect:
  - name: payment is confirmed
    match: { exchange: payments, routingKey: payment.confirmed }
    atLeast: 1
    within: 5s
  - name: nothing is cancelled
    match: { exchange: orders, routingKey: order.cancelled }
    never: true
`

func TestLoadFile(t *testing.T) {
	raw, err := LoadFile(write(t, example))
	if err != nil {
		t.Fatal(err)
	}
	s, err := api.DecodeScenario(raw)
	if err != nil || len(s.Rules) != 1 || len(s.Expect) != 2 || string(s.Rules[0].When.Body.JSON) != `{"customer":"acme"}` {
		t.Fatalf("loaded %+v, %v", s, err)
	}
	if _, err := LoadFile(write(t, "name: x\nexpect:\n  - name: a\n    match: {exchange: e}\n    neve: true\n")); err == nil || !strings.Contains(err.Error(), "neve") {
		t.Fatalf("typo err = %v", err)
	}
}

type fake struct {
	result           string
	stopped, deleted bool
}

func (f *fake) StartScenario(api.StartScenarioRequest) (api.ScenarioRun, error) {
	return api.ScenarioRun{ID: "r"}, nil
}
func (f *fake) StopScenario(string) (api.ScenarioRun, error) {
	f.stopped = true
	return api.ScenarioRun{Name: "n", Result: f.result, Expectations: []api.ExpectationStatus{{Name: "x", State: f.result}}}, nil
}
func (f *fake) DeleteScenario(string) error { f.deleted = true; return nil }

func TestRunAndExitCodes(t *testing.T) {
	cases := []struct {
		result  string
		command []string
		code    int
	}{
		{api.VerdictPassed, []string{"true"}, ExitPassed},
		{api.VerdictPassed, []string{"false"}, ExitCommand},
		{api.VerdictFailed, []string{"true"}, ExitFailed},
		{api.VerdictError, nil, ExitError},
	}
	for _, c := range cases {
		f := &fake{result: c.result}
		run, cmdErr, err := Run(context.Background(), f, api.StartScenarioRequest{}, Options{Command: c.command, For: time.Millisecond, Stdout: io.Discard, Stderr: io.Discard})
		if err != nil || !f.stopped || !f.deleted {
			t.Fatalf("%v: err %v stopped %v deleted %v", c, err, f.stopped, f.deleted)
		}
		if got := ExitCode(run, cmdErr); got != c.code {
			t.Errorf("result %s command %v: exit %d, want %d", c.result, c.command, got, c.code)
		}
		var out strings.Builder
		if err := Report(&out, run, cmdErr); err != nil || !strings.Contains(out.String(), "n: "+c.result) {
			t.Errorf("report = %q, %v", out.String(), err)
		}
	}
}
