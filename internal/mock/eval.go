// Package mock runs scenarios: it evaluates expectations and performs rule
// actions for the messages coyote captures.
package mock

import (
	"fmt"
	"time"

	"github.com/ghokun/coyote/internal/api"
	"github.com/ghokun/coyote/internal/match"
)

type tracker struct {
	exp      api.Expectation
	deadline time.Time // zero: no "within"
	count    int
	state    string
	detail   string
}

// evaluator tracks expectation verdicts. It is not safe for concurrent use.
type evaluator struct{ trackers []*tracker }

func newEvaluator(expect []api.Expectation, start time.Time) *evaluator {
	e := &evaluator{}
	for _, x := range expect {
		if x.AtLeast == 0 && x.Exactly == 0 && !x.Never {
			x.AtLeast = 1
		}
		t := &tracker{exp: x, state: api.VerdictPending}
		if d := api.Duration(x.Within); d > 0 {
			t.deadline = start.Add(d)
		}
		e.trackers = append(e.trackers, t)
	}
	return e
}

// observe counts a message received at time at.
func (e *evaluator) observe(m match.Message, at time.Time) {
	e.expire(at)
	for _, t := range e.trackers {
		if !t.deadline.IsZero() && at.After(t.deadline) {
			continue
		}
		if !match.Match(t.exp.Match, m) {
			continue
		}
		t.count++
		switch {
		case t.exp.Never:
			t.fail("it happened")
		case t.exp.Exactly > 0 && t.count > t.exp.Exactly:
			t.fail(fmt.Sprintf("happened more than %d time(s)", t.exp.Exactly))
		case t.exp.AtLeast > 0 && t.count >= t.exp.AtLeast && t.state == api.VerdictPending:
			t.state = api.VerdictPassed
		}
	}
}

func (t *tracker) fail(detail string) {
	t.state, t.detail = api.VerdictFailed, detail
}

// settle gives a pending expectation its verdict once no more messages count.
func (t *tracker) settle() {
	if t.state != api.VerdictPending {
		return
	}
	switch {
	case t.exp.Never:
		t.state = api.VerdictPassed
	case t.exp.Exactly > 0 && t.count == t.exp.Exactly:
		t.state = api.VerdictPassed
	case t.exp.Exactly > 0:
		t.fail(fmt.Sprintf("expected exactly %d, got %d", t.exp.Exactly, t.count))
	default:
		t.fail(fmt.Sprintf("expected at least %d, got %d", t.exp.AtLeast, t.count))
	}
}

// expire settles expectations whose "within" has elapsed.
func (e *evaluator) expire(now time.Time) {
	for _, t := range e.trackers {
		if !t.deadline.IsZero() && now.After(t.deadline) {
			t.settle()
		}
	}
}

// finish settles everything: the run is over.
func (e *evaluator) finish(now time.Time) {
	e.expire(now)
	for _, t := range e.trackers {
		t.settle()
	}
}

func (e *evaluator) statuses() []api.ExpectationStatus {
	out := []api.ExpectationStatus{}
	for _, t := range e.trackers {
		out = append(out, api.ExpectationStatus{Name: t.exp.Name, State: t.state, Count: t.count, Detail: t.detail})
	}
	return out
}

// verdict summarises the expectations: any failure fails the run, and it only
// passes when nothing is pending.
func (e *evaluator) verdict() string {
	pending := false
	for _, t := range e.trackers {
		switch t.state {
		case api.VerdictFailed:
			return api.VerdictFailed
		case api.VerdictPending:
			pending = true
		}
	}
	if pending {
		return api.VerdictPending
	}
	return api.VerdictPassed
}
