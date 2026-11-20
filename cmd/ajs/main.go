// Command ajs is the command line for the Agentic Job Scheduler.
package main

import (
	"os"

	"github.com/caxqueiroz/agentic-job-scheduler/internal/cli"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/logging"
)

func main() {
	level, err := logging.ParseLevel(os.Getenv("LOG_LEVEL"))
	logger := logging.New(os.Stderr, "ajs", level)
	if err != nil {
		logger.Warn("invalid LOG_LEVEL, using info", "error", err)
	}
	os.Exit(cli.Run(os.Args[1:], os.Stdout, os.Stderr, logger))
}
