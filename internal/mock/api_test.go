package mock

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/ghokun/coyote/internal/api"
)

const secret = "hunter2-secret"

var request = api.StartScenarioRequest{
	URL: "amqp://guest@broker", Password: secret,
	Scenario: json.RawMessage(`{"name":"s","expect":[{"name":"x","match":{"exchange":"e"}}]}`),
}

func TestRunPutsThePasswordInTheBrokerURLOnly(t *testing.T) {
	f := &fakeBroker{}
	m := newTestManager(f)
	t.Cleanup(m.Close)
	run, err := m.Run(request)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.spec.URL, secret) {
		t.Fatalf("password not used: %s", f.spec.URL)
	}
	// An error mentioning the URL must come out scrubbed.
	f.hooks.OnDisconnect(errors.New("dial " + f.spec.URL + " failed for " + secret))
	run, _ = m.Get(run.ID)
	b, _ := json.Marshal(run)
	if strings.Contains(string(b), secret) {
		t.Fatalf("secret leaked: %s", b)
	}
}

func TestRunNeverEchoesTheSecret(t *testing.T) {
	m := newTestManager(&fakeBroker{fail: errors.New("refused for " + secret)})
	if _, err := m.Run(request); err == nil || strings.Contains(err.Error(), secret) {
		t.Fatalf("start failure = %v", err)
	}
	bad := request
	bad.URL, bad.Password = "amqp://guest:"+secret+"@bad host", ""
	if _, err := m.Run(bad); err == nil || strings.Contains(err.Error(), secret) {
		t.Fatalf("bad url = %v", err)
	}
}
