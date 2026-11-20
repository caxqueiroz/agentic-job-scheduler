// Package cli implements the ajs command line. Later tickets add deploy, run,
// status and logs.
package cli

import (
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"

	"github.com/caxqueiroz/agentic-job-scheduler/internal/version"
)

const usage = `usage: ajs <command>

commands:
  token create  mint an API token (see: ajs token create -h)
  version       print the ajs version
  help          show this help
`

// Env holds what commands read from the environment and the network.
type Env struct {
	Getenv func(string) string
	HTTP   *http.Client
}

// Run executes the CLI with args (without the program name) and returns the
// exit code.
func Run(args []string, stdout, stderr io.Writer, logger *slog.Logger) int {
	return RunEnv(args, stdout, stderr, logger, Env{Getenv: os.Getenv, HTTP: http.DefaultClient})
}

// RunEnv is Run with an explicit environment (tests).
func RunEnv(args []string, stdout, stderr io.Writer, logger *slog.Logger, env Env) int {
	logger.Info("starting", "version", version.Version, "args", len(args))
	if len(args) == 0 {
		_, _ = fmt.Fprint(stderr, usage)
		return 2
	}
	switch args[0] {
	case "version", "--version":
		_, _ = fmt.Fprintf(stdout, "ajs %s\n", version.Version)
		return 0
	case "help", "-h", "--help":
		_, _ = fmt.Fprint(stdout, usage)
		return 0
	case "token":
		if len(args) < 2 || args[1] != "create" {
			_, _ = fmt.Fprint(stderr, "usage: ajs token create [flags]\n")
			return 2
		}
		return tokenCreate(args[2:], stdout, stderr, env)
	default:
		_, _ = fmt.Fprintf(stderr, "ajs: unknown command %q\n\n%s", args[0], usage)
		return 2
	}
}
