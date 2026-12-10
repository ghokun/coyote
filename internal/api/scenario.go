package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"
)

// Limits on a scenario; they keep a single request from exhausting the daemon.
const (
	MaxRules        = 100
	MaxActions      = 20
	MaxExpectations = 100
	MaxDelay        = time.Minute
	MaxWithin       = 24 * time.Hour
)

// Scenario describes how a mock run reacts to messages and what it expects.
type Scenario struct {
	Name   string        `json:"name"`
	Rules  []Rule        `json:"rules,omitempty"`
	Expect []Expectation `json:"expect,omitempty"`
}

// Rule performs actions for every message that matches When.
type Rule struct {
	Name string   `json:"name,omitempty"`
	When Criteria `json:"when"`
	Then []Action `json:"then"`
}

// Action is one reaction. Exactly one field is set.
type Action struct {
	Publish *Publish `json:"publish,omitempty"`
}

// Publish sends a message. RoutingKey, Body, header values, CorrelationID and
// ReplyTo are templates over the triggering message.
type Publish struct {
	// Exchange to publish to; empty is the default exchange (reply queues).
	Exchange    string            `json:"exchange"`
	RoutingKey  string            `json:"routingKey,omitempty"`
	Body        string            `json:"body,omitempty"`
	ContentType string            `json:"contentType,omitempty"`
	Headers     map[string]string `json:"headers,omitempty"`
	// CorrelationID defaults to the triggering message's.
	CorrelationID string `json:"correlationId,omitempty"`
	ReplyTo       string `json:"replyTo,omitempty"`
	// Delay before publishing, e.g. "200ms".
	Delay string `json:"delay,omitempty"`
}

// Expectation is one assertion of a run. At most one of AtLeast, Exactly and
// Never is set; none means atLeast 1.
type Expectation struct {
	Name    string   `json:"name"`
	Match   Criteria `json:"match"`
	AtLeast int      `json:"atLeast,omitempty"`
	Exactly int      `json:"exactly,omitempty"`
	Never   bool     `json:"never,omitempty"`
	// Within bounds the expectation to this long after the run starts.
	Within string `json:"within,omitempty"`
}

// DecodeScenario parses JSON strictly: an unknown field is an error, because a
// misspelled one ("neve": true) would silently weaken a test.
func DecodeScenario(data []byte) (Scenario, error) {
	var s Scenario
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(&s); err != nil {
		return Scenario{}, ErrBadRequest("invalid scenario: " + err.Error())
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return Scenario{}, ErrBadRequest("invalid scenario: trailing data")
	}
	return s, s.Validate()
}

// Publishes reports whether any rule writes to the broker.
func (s Scenario) Publishes() bool { return len(s.Rules) > 0 }

// Validate checks the scenario's structure. Templates are checked by the
// engine when the run starts.
func (s Scenario) Validate() error {
	bad := func(format string, args ...any) error {
		return ErrBadRequest(fmt.Sprintf("invalid scenario: "+format, args...))
	}
	switch {
	case s.Name == "":
		return bad("name is required")
	case len(s.Rules) == 0 && len(s.Expect) == 0:
		return bad("needs at least one rule or expectation")
	case len(s.Rules) > MaxRules:
		return bad("more than %d rules", MaxRules)
	case len(s.Expect) > MaxExpectations:
		return bad("more than %d expectations", MaxExpectations)
	}
	for i, r := range s.Rules {
		at := fmt.Sprintf("rules[%d]", i)
		if r.When.Exchange == "" {
			return bad("%s.when.exchange is required", at)
		}
		if len(r.Then) == 0 || len(r.Then) > MaxActions {
			return bad("%s.then needs 1 to %d actions", at, MaxActions)
		}
		for j, a := range r.Then {
			p := a.Publish
			if p == nil {
				return bad("%s.then[%d] has no action", at, j)
			}
			if p.Exchange == "" && p.RoutingKey == "" {
				return bad("%s.then[%d].publish needs an exchange or a routingKey", at, j)
			}
			if d, err := parseDuration(p.Delay); err != nil || d > MaxDelay {
				return bad("%s.then[%d].publish.delay must be a duration up to %s", at, j, MaxDelay)
			}
		}
	}
	seen := map[string]bool{}
	for i, e := range s.Expect {
		at := fmt.Sprintf("expect[%d]", i)
		set := 0
		for _, on := range []bool{e.AtLeast != 0, e.Exactly != 0, e.Never} {
			if on {
				set++
			}
		}
		switch {
		case e.Name == "":
			return bad("%s.name is required", at)
		case seen[e.Name]:
			return bad("%s.name %q is used twice", at, e.Name)
		case e.Match.Exchange == "":
			return bad("%s.match.exchange is required", at)
		case set > 1:
			return bad("%s: use only one of atLeast, exactly and never", at)
		case e.AtLeast < 0 || e.Exactly < 0:
			return bad("%s: counts must be positive (use never for zero)", at)
		}
		if d, err := parseDuration(e.Within); err != nil || d > MaxWithin {
			return bad("%s.within must be a duration up to %s", at, MaxWithin)
		}
		seen[e.Name] = true
	}
	return nil
}

// parseDuration accepts "" as zero and rejects negative durations.
func parseDuration(s string) (time.Duration, error) {
	if s == "" {
		return 0, nil
	}
	d, err := time.ParseDuration(s)
	if err == nil && d < 0 {
		err = errors.New("negative duration")
	}
	return d, err
}

// Duration parses a duration field that Validate has accepted.
func Duration(s string) time.Duration {
	d, _ := parseDuration(s)
	return d
}

// Verdicts of an expectation, and of a whole run.
const (
	VerdictPending = "pending"
	VerdictPassed  = "passed"
	VerdictFailed  = "failed"
	// VerdictError means the run cannot be trusted (connection lost, action
	// failed). It only applies to whole runs.
	VerdictError = "error"
)

// ExpectationStatus is the live state of one expectation.
type ExpectationStatus struct {
	Name   string `json:"name"`
	State  string `json:"state"`
	Count  int    `json:"count"`
	Detail string `json:"detail,omitempty"`
}

// Run states.
const (
	RunRunning = "running"
	RunStopped = "stopped"
)

// ScenarioRun is the state of one run of a scenario.
type ScenarioRun struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"` // running or stopped
	Result string `json:"result"` // pending, passed, failed or error
	// Error explains an "error" result.
	Error        string              `json:"error,omitempty"`
	StartedAt    time.Time           `json:"startedAt"`
	StoppedAt    *time.Time          `json:"stoppedAt,omitempty"`
	Expectations []ExpectationStatus `json:"expectations"`
	Rules        []RuleStatus        `json:"rules"`
}

// RuleStatus counts what a rule has done.
type RuleStatus struct {
	Name      string `json:"name"`
	Matched   int    `json:"matched"`
	Published int    `json:"published"`
	// Unroutable messages were published but no queue was bound for them.
	Unroutable int    `json:"unroutable"`
	Errors     int    `json:"errors"`
	LastError  string `json:"lastError,omitempty"`
}

// StartScenarioRequest is POST /v1/scenarios. The password is write-only: it is
// held in daemon memory for the run and never returned. The scenario is kept
// apart from the broker so scenario files hold no secrets.
type StartScenarioRequest struct {
	URL      string          `json:"url"`
	Password string          `json:"password,omitempty"`
	Insecure bool            `json:"insecure,omitempty"`
	Scenario json.RawMessage `json:"scenario"`
}

// ScenarioRunsResponse is GET /v1/scenarios.
type ScenarioRunsResponse struct {
	Runs []ScenarioRun `json:"runs"`
}
