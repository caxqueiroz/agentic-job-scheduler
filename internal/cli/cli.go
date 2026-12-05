// Package cli implements the ajs command line for people and CI: login,
// deploy, runs and their logs, approvals and failure explanations.
package cli

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"time"

	"github.com/caxqueiroz/agentic-job-scheduler/internal/version"
)

const usage = `usage: ajs <command> [flags]

commands:
  login            store an API token, read from stdin (never from flags)
  logout           remove the stored API token
  deploy MODULE    build a job spec with the Python SDK and upload it
  run JOB          start a run (--input FILE|JSON|-, --wait to follow it)
  runs             list runs, newest first
  status RUN       show a run and its task attempts
  logs RUN         print task logs (--task, --follow)
  cancel RUN       ask the scheduler to cancel a run
  retry RUN        retry a failed or cancelled run (--from TASK, --wait)
  approve RUN TASK approve a waiting approval step
  reject RUN TASK  reject a waiting approval step (--reason)
  event send JOB NAME  send an event to runs waiting for it (--body, --body-file)
  explain RUN      explain why a run failed
  calendar         manage business calendars (see: ajs calendar help)
  notifications    manage Slack alerts (see: ajs notifications help)
  access           manage OpenFGA namespace roles (see: ajs access help)
  fga sync         sync the embedded OpenFGA authorization model
  token create     mint an API token (see: ajs token create -h)
  version          print the ajs version
  help             show this help

Every API command takes --api URL and --json. The API URL comes from
--api, $AJS_API_URL, the stored login, or http://localhost:8080. The token
comes from $AJS_TOKEN or the stored login.

Exit codes: 0 success, 1 failure (including a failed or cancelled run with
--wait), 2 usage error, 3 missing or refused token.
`

// Env holds what commands read from the environment, the network, the file
// system and subprocesses. Zero fields get the process defaults.
type Env struct {
	Getenv func(string) string
	HTTP   *http.Client
	// Stdin is where ajs login reads the token and --input - reads inputs.
	Stdin io.Reader
	// ConfigDir returns the directory holding the credentials file.
	ConfigDir func() (string, error)
	// Exec runs a program and returns its standard output; its standard
	// error goes to stderr.
	Exec func(ctx context.Context, name string, args []string, stderr io.Writer) ([]byte, error)
	// Sleep waits between polls of --wait and --follow.
	Sleep func(ctx context.Context, d time.Duration) error
}

func (e Env) withDefaults() Env {
	if e.Getenv == nil {
		e.Getenv = os.Getenv
	}
	if e.HTTP == nil {
		e.HTTP = http.DefaultClient
	}
	if e.Stdin == nil {
		e.Stdin = os.Stdin
	}
	if e.ConfigDir == nil {
		getenv := e.Getenv
		e.ConfigDir = func() (string, error) { return defaultConfigDir(getenv) }
	}
	if e.Exec == nil {
		e.Exec = execCommand
	}
	if e.Sleep == nil {
		e.Sleep = sleep
	}
	return e
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// Run executes the CLI with args (without the program name) and returns the
// exit code.
func Run(args []string, stdout, stderr io.Writer, logger *slog.Logger) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	return RunContext(ctx, args, stdout, stderr, logger, Env{})
}

// RunEnv is Run with an explicit environment (tests).
func RunEnv(args []string, stdout, stderr io.Writer, logger *slog.Logger, env Env) int {
	return RunContext(context.Background(), args, stdout, stderr, logger, env)
}

// command is one API command: it gets its arguments after the command name.
type command func(ctx context.Context, c *cmdEnv, args []string) int

var commands = map[string]command{
	"login":         loginCmd,
	"logout":        logoutCmd,
	"deploy":        deployCmd,
	"run":           runCmd,
	"runs":          runsCmd,
	"status":        statusCmd,
	"logs":          logsCmd,
	"cancel":        cancelCmd,
	"retry":         retryCmd,
	"approve":       approveCmd,
	"reject":        rejectCmd,
	"event":         eventCmd,
	"explain":       explainCmd,
	"calendar":      calendarCmd,
	"notifications": notificationsCmd,
	"access":        accessCmd,
}

// RunContext is RunEnv with a context; cancelling it stops waits and
// follows.
func RunContext(ctx context.Context, args []string, stdout, stderr io.Writer, logger *slog.Logger, env Env) int {
	env = env.withDefaults()
	logger.Debug("starting", "version", version.Version, "args", len(args))
	if len(args) == 0 {
		_, _ = fmt.Fprint(stderr, usage)
		return exitUsage
	}
	switch args[0] {
	case "version", "--version":
		_, _ = fmt.Fprintf(stdout, "ajs %s\n", version.Version)
		return exitOK
	case "help", "-h", "--help":
		_, _ = fmt.Fprint(stdout, usage)
		return exitOK
	case "fga":
		return fgaCmd(ctx, args[1:], stdout, stderr, env)
	case "token":
		if len(args) < 2 || args[1] != "create" {
			_, _ = fmt.Fprint(stderr, "usage: ajs token create [flags]\n")
			return exitUsage
		}
		return tokenCreate(args[2:], stdout, stderr, env)
	}
	cmd, ok := commands[args[0]]
	if !ok {
		_, _ = fmt.Fprintf(stderr, "ajs: unknown command %q\n\n%s", args[0], usage)
		return exitUsage
	}
	return cmd(ctx, &cmdEnv{name: args[0], stdout: stdout, stderr: stderr, env: env, logger: logger}, args[1:])
}
