package mock

import (
	"context"
	"fmt"
	"time"

	"github.com/ghokun/coyote/internal/api"
	"github.com/ghokun/coyote/internal/match"
	amqp "github.com/rabbitmq/amqp091-go"
)

const (
	// HopHeader counts how many rule actions led to a message.
	HopHeader = "x-coyote-mock-hops"
	// maxHops stops a rule that matches its own output.
	maxHops    = 5
	maxPending = 1000
)

type compiledRule struct {
	when    api.Criteria
	actions []*publishTemplate
	status  api.RuleStatus
}

type job struct {
	rule     *compiledRule
	exchange string
	key      string
	msg      amqp.Publishing
}

func compileRules(rules []api.Rule) ([]*compiledRule, error) {
	var out []*compiledRule
	for i, r := range rules {
		name := r.Name
		if name == "" {
			name = fmt.Sprintf("rule %d", i+1)
		}
		c := &compiledRule{when: r.When, status: api.RuleStatus{Name: name}}
		for _, a := range r.Then {
			t, err := compile(*a.Publish)
			if err != nil {
				return nil, api.ErrBadRequest(fmt.Sprintf("invalid scenario: %s: %v", name, err))
			}
			c.actions = append(c.actions, t)
		}
		out = append(out, c)
	}
	return out, nil
}

func hops(h amqp.Table) int64 {
	switch v := h[HopHeader].(type) {
	case int64:
		return v
	case int32:
		return int64(v)
	}
	return 0
}

// react queues the actions of every rule that matches d. r.mu must be held.
func (r *run) react(ctx context.Context, d amqp.Delivery, m match.Message) {
	for _, rule := range r.rules {
		if !match.Match(rule.when, m) {
			continue
		}
		rule.status.Matched++
		depth := hops(d.Headers)
		if depth >= maxHops {
			r.ruleError(rule, fmt.Sprintf("hop limit %d reached: does a rule trigger itself?", maxHops))
			continue
		}
		data := templateData(d)
		for _, a := range rule.actions {
			key, msg, err := a.render(data)
			if err != nil {
				r.ruleError(rule, err.Error())
				continue
			}
			msg.Headers[HopHeader] = depth + 1
			r.schedule(ctx, api.Duration(a.spec.Delay), job{rule: rule, exchange: a.spec.Exchange, key: key, msg: msg})
		}
	}
}

// ruleError records a failed action, which makes the run's result untrustworthy.
func (r *run) ruleError(rule *compiledRule, detail string) {
	rule.status.Errors++
	rule.status.LastError = detail
	r.problem = rule.status.Name + ": " + detail
}

// schedule hands j to the publishing goroutine, after delay. r.mu must be held.
func (r *run) schedule(ctx context.Context, delay time.Duration, j job) {
	if r.pending >= maxPending {
		r.ruleError(j.rule, "too many pending actions")
		return
	}
	r.pending++
	if delay == 0 {
		r.jobs <- j // never blocks: capacity is maxPending
		return
	}
	r.workers.Add(1)
	go func() {
		defer r.workers.Done()
		select {
		case <-ctx.Done():
		case <-time.After(delay):
			r.jobs <- j
		}
	}()
}

// publishLoop sends queued jobs in order until ctx ends.
func (r *run) publishLoop(ctx context.Context, p publisher) {
	defer r.workers.Done()
	defer p.close()
	for {
		select {
		case <-ctx.Done():
			return
		case j := <-r.jobs:
			routed, err := p.publish(ctx, j.exchange, j.key, j.msg)
			r.mu.Lock()
			r.pending--
			switch {
			case ctx.Err() != nil: // stopping: not a failure of the scenario
			case err != nil:
				r.ruleError(j.rule, "publish failed: "+err.Error())
			case !routed:
				j.rule.status.Published++
				j.rule.status.Unroutable++
			default:
				j.rule.status.Published++
			}
			r.mu.Unlock()
		}
	}
}
