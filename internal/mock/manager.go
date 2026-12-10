package mock

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ghokun/coyote/internal/api"
	"github.com/ghokun/coyote/internal/consume"
	"github.com/ghokun/coyote/internal/match"
	"github.com/google/uuid"
	amqp "github.com/rabbitmq/amqp091-go"
)

const (
	maxRuns      = 50
	readyTimeout = 10 * time.Second
)

// Broker is where a run connects. URL is fully resolved (it contains the
// secret) and is only held in memory.
type Broker struct {
	URL      string
	Insecure bool
}

type consumeFunc func(ctx context.Context, spec consume.Spec, hooks consume.Hooks) error

// Options configures a Manager.
type Options struct {
	// AllowPublish permits scenarios with rules, which write to the broker.
	AllowPublish bool
}

// Manager owns the scenario runs. Runs are not persisted.
type Manager struct {
	opts      Options
	consume   consumeFunc            // seam for tests
	publisher func(Broker) publisher // seam for tests
	now       func() time.Time

	mu   sync.Mutex
	runs map[string]*run
}

// NewManager returns a Manager that talks to real brokers.
func NewManager(opts Options) *Manager {
	return &Manager{opts: opts, consume: consume.Runner{}.Run, publisher: newAMQPPublisher, now: time.Now, runs: map[string]*run{}}
}

type run struct {
	cancel context.CancelFunc
	done   chan struct{}

	mu      sync.Mutex
	id      string
	name    string
	started time.Time
	stopped *time.Time
	eval    *evaluator
	problem string // non-empty: the verdict cannot be trusted
	scrub   func(string) string

	rules   []*compiledRule
	jobs    chan job
	pending int            // actions queued or delayed
	workers sync.WaitGroup // publishing goroutines
}

func (r *run) snapshot(now time.Time) api.ScenarioRun {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := api.ScenarioRun{ID: r.id, Name: r.name, Status: api.RunRunning, StartedAt: r.started, StoppedAt: r.stopped, Error: r.scrub(r.problem)}
	if r.stopped != nil {
		out.Status = api.RunStopped
	} else {
		r.eval.expire(now)
	}
	out.Expectations = r.eval.statuses()
	out.Rules = []api.RuleStatus{}
	for _, rule := range r.rules {
		status := rule.status
		status.LastError = r.scrub(status.LastError)
		out.Rules = append(out.Rules, status)
	}
	out.Result = r.eval.verdict()
	if r.problem != "" {
		out.Result = api.VerdictError
	}
	return out
}

// bindings covers every message the scenario cares about.
func bindings(s api.Scenario) []consume.Binding {
	var out []consume.Binding
	add := func(c api.Criteria) {
		key := c.RoutingKey
		if key == "" {
			key = "#" // everything on topic and fanout exchanges
		}
		if b := (consume.Binding{Exchange: c.Exchange, RoutingKey: key}); !slices.Contains(out, b) {
			out = append(out, b)
		}
	}
	for _, rule := range s.Rules {
		add(rule.When)
	}
	for _, e := range s.Expect {
		add(e.Match)
	}
	return out
}

// Run is Start for an API request: it decodes the scenario strictly and puts
// the password into the broker URL, which only ever lives in memory.
func (m *Manager) Run(req api.StartScenarioRequest) (api.ScenarioRun, error) {
	u, err := url.Parse(req.URL)
	if err != nil || (u.Scheme != "amqp" && u.Scheme != "amqps") || u.Host == "" {
		// Never echo the input: it may contain the password.
		return api.ScenarioRun{}, api.ErrBadRequest("url must be a valid amqp:// or amqps:// URL")
	}
	if req.Password != "" {
		u.User = url.UserPassword(u.User.Username(), req.Password)
	}
	scenario, err := api.DecodeScenario(req.Scenario)
	if err != nil {
		return api.ScenarioRun{}, err
	}
	return m.Start(Broker{URL: u.String(), Insecure: req.Insecure}, scenario)
}

// scrubber removes the broker password from error texts before they are shown.
func scrubber(brokerURL string) func(string) string {
	var secrets []string
	if u, err := url.Parse(brokerURL); err == nil && u.User != nil {
		if pw, ok := u.User.Password(); ok && pw != "" {
			secrets = []string{brokerURL, u.User.String(), pw}
		}
	}
	return func(s string) string {
		for _, secret := range secrets {
			s = strings.ReplaceAll(s, secret, "***")
		}
		return s
	}
}

// Start begins a run and returns once coyote is capturing, so that anything
// published afterwards is seen. The first connection must succeed.
func (m *Manager) Start(broker Broker, s api.Scenario) (api.ScenarioRun, error) {
	if err := s.Validate(); err != nil {
		return api.ScenarioRun{}, err
	}
	if s.Publishes() && !m.opts.AllowPublish {
		return api.ScenarioRun{}, api.ErrPublishDisabled
	}
	rules, err := compileRules(s.Rules)
	if err != nil {
		return api.ScenarioRun{}, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	r := &run{id: uuid.NewString(), name: s.Name, cancel: cancel, done: make(chan struct{}), rules: rules, jobs: make(chan job, maxPending), scrub: scrubber(broker.URL)}
	if len(rules) > 0 {
		r.workers.Add(1)
		go r.publishLoop(ctx, m.publisher(broker))
	}

	ready := make(chan struct{})
	failed := make(chan error, 1)
	var once sync.Once
	hooks := consume.Hooks{
		OnReady: func() {
			once.Do(func() {
				r.mu.Lock()
				r.started = m.now()
				r.eval = newEvaluator(s.Expect, r.started)
				r.mu.Unlock()
				close(ready)
			})
		},
		OnDisconnect: func(err error) {
			r.mu.Lock()
			defer r.mu.Unlock()
			if r.eval == nil {
				select {
				case failed <- err:
				default:
				}
				return
			}
			r.problem = "broker connection lost, messages may have been missed: " + err.Error()
		},
		OnMessage: func(d amqp.Delivery) {
			r.mu.Lock()
			defer r.mu.Unlock()
			msg := match.Message{Exchange: d.Exchange, RoutingKey: d.RoutingKey, Headers: d.Headers, Body: d.Body}
			r.eval.observe(msg, m.now())
			r.react(ctx, d, msg)
		},
	}
	spec := consume.Spec{URL: broker.URL, Insecure: broker.Insecure, Bindings: bindings(s), Silent: true}
	go func() {
		defer close(r.done)
		defer r.workers.Wait()
		defer cancel() // stops publishing if capturing gave up
		err := m.consume(ctx, spec, hooks)
		if err == nil {
			return
		}
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.eval != nil {
			r.problem = "stopped capturing: " + err.Error()
			return
		}
		select {
		case failed <- err:
		default:
		}
	}()

	abort := func(msg string) (api.ScenarioRun, error) {
		cancel()
		<-r.done
		return api.ScenarioRun{}, api.ErrBadRequest("could not start capturing: " + r.scrub(msg))
	}
	select {
	case <-ready:
	case err := <-failed:
		return abort(err.Error())
	case <-time.After(readyTimeout):
		return abort("timed out connecting to the broker")
	}

	m.mu.Lock()
	m.evictLocked()
	if len(m.runs) >= maxRuns {
		m.mu.Unlock()
		cancel()
		<-r.done
		return api.ScenarioRun{}, api.ErrConflict("too many running scenarios; stop or delete one")
	}
	m.runs[r.id] = r
	m.mu.Unlock()
	return r.snapshot(m.now()), nil
}

// evictLocked drops the oldest stopped run when the table is full.
func (m *Manager) evictLocked() {
	if len(m.runs) < maxRuns {
		return
	}
	var oldest *run
	var at time.Time
	for _, r := range m.runs {
		r.mu.Lock()
		if r.stopped != nil && (oldest == nil || r.stopped.Before(at)) {
			oldest, at = r, *r.stopped
		}
		r.mu.Unlock()
	}
	if oldest != nil {
		delete(m.runs, oldest.id)
	}
}

func (m *Manager) find(id string) (*run, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.runs[id]
	if !ok {
		return nil, &api.ScenarioNotFoundError{ID: id}
	}
	return r, nil
}

// Get returns the current state of a run.
func (m *Manager) Get(id string) (api.ScenarioRun, error) {
	r, err := m.find(id)
	if err != nil {
		return api.ScenarioRun{}, err
	}
	return r.snapshot(m.now()), nil
}

// List returns all runs, newest first.
func (m *Manager) List() []api.ScenarioRun {
	m.mu.Lock()
	runs := make([]*run, 0, len(m.runs))
	for _, r := range m.runs {
		runs = append(runs, r)
	}
	m.mu.Unlock()
	out := []api.ScenarioRun{}
	for _, r := range runs {
		out = append(out, r.snapshot(m.now()))
	}
	slices.SortFunc(out, func(a, b api.ScenarioRun) int { return b.StartedAt.Compare(a.StartedAt) })
	return out
}

// Stop ends a run and gives every expectation its final verdict. Stopping a
// stopped run returns the same result.
func (m *Manager) Stop(id string) (api.ScenarioRun, error) {
	r, err := m.find(id)
	if err != nil {
		return api.ScenarioRun{}, err
	}
	r.cancel()
	<-r.done
	now := m.now()
	r.mu.Lock()
	if r.stopped == nil {
		r.eval.finish(now)
		r.stopped = &now
	}
	r.mu.Unlock()
	return r.snapshot(now), nil
}

// Delete stops and forgets a run.
func (m *Manager) Delete(id string) (api.ScenarioRun, error) {
	out, err := m.Stop(id)
	if errors.As(err, new(*api.ScenarioNotFoundError)) {
		return out, err
	}
	m.mu.Lock()
	delete(m.runs, id)
	m.mu.Unlock()
	return out, err
}

// Close stops every run.
func (m *Manager) Close() {
	for _, r := range m.List() {
		_, _ = m.Stop(r.ID)
	}
}
