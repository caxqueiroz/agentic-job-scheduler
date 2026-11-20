// Package cli implements the ajs command line. Later tickets add deploy, run,
// status and logs.
package cli

import (
	"fmt"
	"io"
	"log/slog"

	"github.com/caxqueiroz/agentic-job-scheduler/internal/version"
)

const usage = `usage: ajs <command>

commands:
  version   print the ajs version
  help      show this help
`

// Run executes the CLI with args (without the program name) and returns the
// exit code.
func Run(args []string, stdout, stderr io.Writer, logger *slog.Logger) int {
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
	default:
		_, _ = fmt.Fprintf(stderr, "ajs: unknown command %q\n\n%s", args[0], usage)
		return 2
	}
}
