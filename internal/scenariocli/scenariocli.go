// Package scenariocli runs a scenario file against the daemon and reports the
// verdict; it backs "coyote test run".
package scenariocli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"time"

	"github.com/ghokun/coyote/internal/api"
	"go.yaml.in/yaml/v3"
)

// Exit codes of "coyote test run".
const (
	ExitPassed  = 0
	ExitFailed  = 1 // an expectation was not met
	ExitError   = 2 // no trustworthy verdict: setup failed, connection lost, ...
	ExitCommand = 3 // the scenario passed but the command failed
)

// LoadFile reads a YAML (or JSON) scenario file, validates it and returns it as
// the JSON the API takes.
func LoadFile(path string) (json.RawMessage, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var v any
	if err := yaml.Unmarshal(data, &v); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	out, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	// Fail on typos here, with the file name, before connecting anywhere.
	if _, err := api.DecodeScenario(out); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return out, nil
}

// Client is the part of ipc.Client that Run needs.
type Client interface {
	StartScenario(api.StartScenarioRequest) (api.ScenarioRun, error)
	StopScenario(id string) (api.ScenarioRun, error)
	DeleteScenario(id string) error
}

// Options controls how long a run lasts.
type Options struct {
	// Command is run while the scenario is active; empty means wait For.
	Command []string
	For     time.Duration
	// Settle is how long to keep capturing after Command exits.
	Settle time.Duration

	Stdout, Stderr io.Writer
}

// Run starts the scenario, drives it, stops it and returns the verdict.
// Cancelling ctx ends the wait early; the run is still stopped and reported.
// A non-nil commandErr means Command failed.
func Run(ctx context.Context, c Client, req api.StartScenarioRequest, o Options) (run api.ScenarioRun, commandErr, err error) {
	started, err := c.StartScenario(req)
	if err != nil {
		return run, nil, err
	}
	defer func() { _ = c.DeleteScenario(started.ID) }()

	wait := o.For
	if len(o.Command) > 0 {
		cmd := exec.CommandContext(ctx, o.Command[0], o.Command[1:]...)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, o.Stdout, o.Stderr
		commandErr = cmd.Run()
		wait = o.Settle
	}
	select {
	case <-ctx.Done():
	case <-time.After(wait):
	}
	run, err = c.StopScenario(started.ID)
	return run, commandErr, err
}

// ExitCode maps a verdict to the process exit code.
func ExitCode(run api.ScenarioRun, commandErr error) int {
	switch {
	case run.Result == api.VerdictError:
		return ExitError
	case run.Result != api.VerdictPassed:
		return ExitFailed
	case commandErr != nil:
		return ExitCommand
	}
	return ExitPassed
}

// Report writes a human-readable verdict.
func Report(w io.Writer, run api.ScenarioRun, commandErr error) error {
	var errs []error
	line := func(format string, args ...any) {
		_, err := fmt.Fprintf(w, format+"\n", args...)
		errs = append(errs, err)
	}
	line("%s: %s", run.Name, run.Result)
	if run.Error != "" {
		line("  error: %s", run.Error)
	}
	for _, e := range run.Expectations {
		mark := "FAIL"
		if e.State == api.VerdictPassed {
			mark = "ok  "
		}
		detail := ""
		if e.Detail != "" {
			detail = ": " + e.Detail
		}
		line("  %s %s (matched %d)%s", mark, e.Name, e.Count, detail)
	}
	for _, r := range run.Rules {
		line("  rule %q: matched %d, published %d, unroutable %d, errors %d", r.Name, r.Matched, r.Published, r.Unroutable, r.Errors)
	}
	if commandErr != nil {
		line("  command failed: %v", commandErr)
	}
	return errors.Join(errs...)
}
