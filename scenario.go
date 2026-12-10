package main

import (
	"context"
	"errors"
	"os"
	"os/signal"
	"syscall"
	"time"

	failed "github.com/ghokun/coyote/error"
	"github.com/ghokun/coyote/internal/api"
	"github.com/ghokun/coyote/internal/ipc"
	"github.com/ghokun/coyote/internal/scenariocli"
	"github.com/urfave/cli/v3"
)

// passwordEnv lets CI pass the broker password without putting it in the URL.
const passwordEnv = "COYOTE_AMQP_PASSWORD"

func testCommand() *cli.Command {
	var flags []cli.Flag
	for _, f := range consumeFlagsRequired(false) {
		switch f.Names()[0] {
		case "url", "oauth", "redirect-url", "insecure":
			flags = append(flags, f)
		}
	}
	flags = append(flags,
		&cli.DurationFlag{Name: "for", Value: 10 * time.Second, Usage: "How long to run when no command is given."},
		&cli.DurationFlag{Name: "settle", Value: 2 * time.Second, Usage: "How long to keep capturing after the command exits."},
	)
	return &cli.Command{
		Name:  "test",
		Usage: "Run mock scenarios against a broker.",
		Commands: []*cli.Command{{
			Name:      "run",
			Usage:     "Run a scenario file; exits 0 only if every expectation passed.",
			ArgsUsage: "scenario.yaml [-- command args...]",
			Description: "Starts the scenario, runs the command (or waits --for), stops it and reports.\n" +
				"Exit codes: 0 passed, 1 expectation failed, 2 no trustworthy result (setup or\n" +
				"broker problem), 3 passed but the command failed.\n" +
				"Scenarios with rules need a daemon started with --allow-publish.",
			Flags: flags,
			Action: func(ctx context.Context, cmd *cli.Command) error {
				return exitWith(runScenarioFile(ctx, cmd))
			},
		}},
	}
}

// exitWith gives every failure that stopped us from reaching a verdict the
// "no trustworthy result" exit code, so CI can't mistake it for a failed test.
func exitWith(err error) error {
	var coded cli.ExitCoder
	if err == nil || errors.As(err, &coded) {
		return err
	}
	return cli.Exit(err.Error(), scenariocli.ExitError)
}

func runScenarioFile(ctx context.Context, cmd *cli.Command) error {
	args := cmd.Args().Slice()
	if len(args) == 0 {
		return failed.Because("a scenario file is required", nil)
	}
	if cmd.String("url") == "" {
		return failed.Because("--url is required", nil)
	}
	scenario, err := scenariocli.LoadFile(args[0])
	if err != nil {
		return failed.Because("invalid scenario file:", err)
	}
	if err := ipc.EnsureRunning(); err != nil {
		return err
	}
	req := api.StartScenarioRequest{URL: cmd.String("url"), Insecure: cmd.Bool("insecure"), Scenario: scenario}
	if password := os.Getenv(passwordEnv); password != "" && !cmd.Bool("oauth") {
		req.Password = password
	} else if req.URL, req.Insecure, err = ResolveURL(cmd); err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	run, commandErr, err := scenariocli.Run(ctx, newClient(), req, scenariocli.Options{
		Command: args[1:], For: cmd.Duration("for"), Settle: cmd.Duration("settle"),
		Stdout: os.Stdout, Stderr: os.Stderr,
	})
	if err != nil {
		return hintDaemon(err)
	}
	if err := scenariocli.Report(os.Stdout, run, commandErr); err != nil {
		return err
	}
	if code := scenariocli.ExitCode(run, commandErr); code != scenariocli.ExitPassed {
		return cli.Exit("", code)
	}
	return nil
}
