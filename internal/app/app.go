// Package app holds the start-up code shared by the long-running binaries:
// logger from the environment, signal handling and the HTTP server.
package app

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"

	"github.com/caxqueiroz/agentic-job-scheduler/internal/logging"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/server"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/version"
)

// Service describes a long-running binary.
type Service struct {
	// Name is the service name used in logs.
	Name string
	// DefaultPort is used when the PORT environment variable is empty.
	DefaultPort string
	// Register adds service routes to the mux. It may be nil.
	Register func(mux *http.ServeMux, logger *slog.Logger) error
	// Setup is like Register for services that hold resources or run
	// background work: ctx is cancelled when shutdown starts, and the
	// returned cleanup runs after the server has stopped. It may be nil.
	Setup func(ctx context.Context, mux *http.ServeMux, logger *slog.Logger) (cleanup func(), err error)
}

// Main runs s until SIGINT or SIGTERM and returns the process exit code.
func Main(s Service) int {
	level, err := logging.ParseLevel(os.Getenv("LOG_LEVEL"))
	logger := logging.New(os.Stdout, s.Name, level)
	if err != nil {
		logger.Warn("invalid LOG_LEVEL, using info", "error", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, s, logger); err != nil {
		logger.Error("exited with error", "error", err)
		return 1
	}
	logger.Info("stopped")
	return 0
}

func run(ctx context.Context, s Service, logger *slog.Logger) error {
	addr := server.Addr(os.Getenv("PORT"), s.DefaultPort)
	logger.Info("starting", "version", version.Version, "addr", addr)

	mux := server.NewMux()
	if s.Register != nil {
		if err := s.Register(mux, logger); err != nil {
			return fmt.Errorf("register routes: %w", err)
		}
	}
	if s.Setup == nil {
		return server.ListenAndRun(ctx, logger, addr, mux)
	}

	// Background work started by Setup gets its own context, cancelled as
	// soon as the server returns for any reason (shutdown or a listen
	// error), and only then is cleanup run, which may wait for that work.
	setupCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	cleanup, err := s.Setup(setupCtx, mux, logger)
	if err != nil {
		return fmt.Errorf("set up service: %w", err)
	}
	err = server.ListenAndRun(ctx, logger, addr, mux)
	cancel()
	if cleanup != nil {
		cleanup()
	}
	return err
}
