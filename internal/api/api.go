// Package api implements the Connect-RPC services served by cmd/api.
package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"connectrpc.com/connect"
	"connectrpc.com/otelconnect"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1/ajsv1connect"
	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/auth"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/runs"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/telemetry"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/tokens"
)

// Deps are the API's dependencies.
type Deps struct {
	Pool   *pgxpool.Pool
	Runs   *runs.Service
	Logger *slog.Logger
	// Logs stores task log lines. Nil means Postgres (the Pool).
	Logs LogStore
	// TaskQueueOverride, when set, is the task queue GetTaskQueue returns for
	// every job (local development only; it must match the orchestrator's).
	TaskQueueOverride string
}

// Register mounts every API service on mux. Each call passes through, from
// outside in: OpenTelemetry, the RPC log line, authentication and scope
// checks, then the handler.
func Register(mux *http.ServeMux, d Deps) error {
	otelI, err := otelconnect.NewInterceptor()
	if err != nil {
		return fmt.Errorf("create otel interceptor: %w", err)
	}
	q := db.New(d.Pool)
	authI := auth.NewInterceptor(tokens.NewStore(q), Scopes, d.Logger)
	opts := connect.WithInterceptors(otelI, telemetry.NewLoggingInterceptor(d.Logger), authI)

	logs := d.Logs
	if logs == nil {
		logs = q
	}
	h := &handlers{
		pool: d.Pool, q: q, runs: d.Runs, logger: d.Logger, schemas: newSchemaCache(1024),
		logs: logs, taskQueueOverride: d.TaskQueueOverride,
	}
	for _, svc := range []func() (string, http.Handler){
		func() (string, http.Handler) { return ajsv1connect.NewHealthServiceHandler(HealthServer{}, opts) },
		func() (string, http.Handler) { return ajsv1connect.NewAuthServiceHandler(AuthServer{}, opts) },
		func() (string, http.Handler) { return ajsv1connect.NewJobServiceHandler(&JobServer{h}, opts) },
		func() (string, http.Handler) { return ajsv1connect.NewRunServiceHandler(&RunServer{h}, opts) },
		func() (string, http.Handler) { return ajsv1connect.NewTokenServiceHandler(&TokenServer{h}, opts) },
		func() (string, http.Handler) { return ajsv1connect.NewWorkerServiceHandler(&WorkerServer{h}, opts) },
	} {
		path, handler := svc()
		mux.Handle(path, handler)
		d.Logger.Info("registered service", "path", path)
	}
	return nil
}

// handlers holds what every service needs.
type handlers struct {
	pool    *pgxpool.Pool
	q       *db.Queries
	runs    *runs.Service
	logger  *slog.Logger
	schemas *schemaCache
	logs    LogStore
	// taskQueueOverride replaces every job's task queue when set.
	taskQueueOverride string
}

// principal returns the caller. The auth interceptor guarantees it is set;
// its absence is a wiring bug, reported as an internal error.
func principal(ctx context.Context) (auth.Principal, error) {
	p, ok := auth.FromContext(ctx)
	if !ok {
		return auth.Principal{}, connect.NewError(connect.CodeInternal, errors.New("no authenticated caller"))
	}
	return p, nil
}

// internalError logs err and returns a generic internal error, so database
// details never reach clients.
func (h *handlers) internalError(ctx context.Context, msg string, err error) error {
	h.logger.ErrorContext(ctx, msg, "error", err)
	return connect.NewError(connect.CodeInternal, errors.New(msg))
}

func invalidArgument(format string, args ...any) error {
	return connect.NewError(connect.CodeInvalidArgument, fmt.Errorf(format, args...))
}

func notFound(what string) error {
	return connect.NewError(connect.CodeNotFound, errors.New(what+" not found"))
}
