// Package api implements the Connect-RPC services served by cmd/api.
package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"connectrpc.com/connect"
	"connectrpc.com/otelconnect"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.opentelemetry.io/otel"

	"github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1/ajsv1connect"
	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/auth"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/notify"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/runs"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/schedules"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/secretbox"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/telemetry"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/tokens"
)

// Deps are the API's dependencies.
type Deps struct {
	Pool   *pgxpool.Pool
	Runs   *runs.Service
	Logger *slog.Logger
	// Schedules applies job schedules to Temporal. Nil leaves them unsynced
	// (tests that do not need Temporal).
	Schedules *schedules.Syncer
	// Logs stores task log lines. Nil means Postgres (the Pool).
	Logs LogStore
	// TaskQueueOverride, when set, is the task queue GetTaskQueue returns for
	// every job (local development only; it must match the orchestrator's).
	TaskQueueOverride string
	// Summaries turns on language model summaries of failure explanations.
	// The zero value leaves them off.
	Summaries SummaryConfig
	// Now is the clock for late_by on runs still going. Nil means time.Now.
	Now func() time.Time
	// SecretKey seals Slack webhook URLs (AJS_SECRET_KEY). Nil turns Slack
	// alerts off: setting a webhook is failed_precondition.
	SecretKey *secretbox.Box
	// UIURL is the UI's base URL for links in alerts (AJS_UI_URL); empty
	// leaves links out.
	UIURL string
	// Slack posts alerts. Tests set Override to a local server.
	Slack notify.Slack
	// NotifyMetrics counts alerts. Nil means instruments on the global
	// meter provider.
	NotifyMetrics *notify.Metrics
	// Temporal answers the health page's Temporal and worker checks. Nil
	// reports them unknown.
	Temporal TemporalHealth
	// OrchestratorTaskQueue is the queue the orchestrator polls.
	OrchestratorTaskQueue string
	// Authorizer checks and manages OpenFGA permissions for SSO sessions.
	// Nil disables SSO authorization and AccessService.
	Authorizer auth.Authorizer
	// Sessions resolves HttpOnly browser session cookies. When nil and
	// Authorizer is non-nil, a Postgres-backed SessionStore is created.
	Sessions auth.SessionStore
	// SessionTTL and SessionMaxAge bound browser SSO session lifetimes.
	SessionTTL    time.Duration
	SessionMaxAge time.Duration
	// SecureCookies uses __Host- cookie names and the Secure attribute.
	SecureCookies bool
	// AuthRoutes, when non-nil, mounts HTTP SSO routes (/auth/*) on mux.
	AuthRoutes func(mux *http.ServeMux)
}

// Register mounts every API service on mux. Each call passes through, from
// outside in: OpenTelemetry, the RPC log line, authentication and scope
// checks, then the handler.
func Register(mux *http.ServeMux, d Deps) error {
	h, err := newHandlers(d)
	if err != nil {
		return err
	}
	return h.register(mux)
}

// newHandlers builds what every service needs from d.
func newHandlers(d Deps) (*handlers, error) {
	q := db.New(d.Pool)
	logs := d.Logs
	if logs == nil {
		logs = q
	}
	if d.Summaries.Enabled && d.Summaries.Summarizer == nil {
		return nil, errors.New("failure summaries are enabled without a summarizer")
	}
	now := d.Now
	if now == nil {
		now = time.Now
	}
	notifyMetrics := d.NotifyMetrics
	if notifyMetrics == nil {
		var err error
		if notifyMetrics, err = notify.NewMetrics(otel.Meter(notify.MeterName)); err != nil {
			return nil, err
		}
	}
	sessions := d.Sessions
	if sessions == nil && d.Authorizer != nil {
		sessions = NewSessionStore(q, d.SessionTTL, d.SessionMaxAge, now)
	}
	return &handlers{
		pool: d.Pool, q: q, runs: d.Runs, logger: d.Logger, schemas: newSchemaCache(1024),
		logs: logs, taskQueueOverride: d.TaskQueueOverride, schedules: d.Schedules, summaries: d.Summaries, now: now,
		secretKey: d.SecretKey, slack: d.Slack, notifyMetrics: notifyMetrics,
		temporal: d.Temporal, orchestratorQueue: d.OrchestratorTaskQueue,
		authorizer: d.Authorizer, sessions: sessions, secureCookies: d.SecureCookies, authRoutes: d.AuthRoutes,
	}, nil
}

// register mounts every API service on mux, served by h.
func (h *handlers) register(mux *http.ServeMux) error {
	otelI, err := otelconnect.NewInterceptor()
	if err != nil {
		return fmt.Errorf("create otel interceptor: %w", err)
	}
	authI := auth.NewInterceptor(tokens.NewStore(h.q), Scopes, h.logger)
	if h.sessions != nil {
		authI.WithSSO(h.sessions, h.authorizer, h.secureCookies,
			ajsv1connect.AuthServiceWhoAmIProcedure,
			ajsv1connect.AuthServiceSwitchNamespaceProcedure,
		)
	}
	opts := connect.WithInterceptors(otelI, telemetry.NewLoggingInterceptor(h.logger), authI)

	for _, svc := range []func() (string, http.Handler){
		func() (string, http.Handler) { return ajsv1connect.NewHealthServiceHandler(HealthServer{}, opts) },
		func() (string, http.Handler) { return ajsv1connect.NewAuthServiceHandler(&AuthServer{h}, opts) },
		func() (string, http.Handler) { return ajsv1connect.NewAccessServiceHandler(&AccessServer{h}, opts) },
		func() (string, http.Handler) { return ajsv1connect.NewCalendarServiceHandler(&CalendarServer{h}, opts) },
		func() (string, http.Handler) { return ajsv1connect.NewInsightsServiceHandler(&InsightsServer{h}, opts) },
		func() (string, http.Handler) { return ajsv1connect.NewJobServiceHandler(&JobServer{h}, opts) },
		func() (string, http.Handler) {
			return ajsv1connect.NewNotificationServiceHandler(&NotificationServer{h}, opts)
		},
		func() (string, http.Handler) { return ajsv1connect.NewRunServiceHandler(&RunServer{h}, opts) },
		func() (string, http.Handler) { return ajsv1connect.NewTokenServiceHandler(&TokenServer{h}, opts) },
		func() (string, http.Handler) { return ajsv1connect.NewScheduleServiceHandler(&ScheduleServer{h}, opts) },
		func() (string, http.Handler) { return ajsv1connect.NewWebhookServiceHandler(&WebhookServer{h}, opts) },
		func() (string, http.Handler) { return ajsv1connect.NewWorkerServiceHandler(&WorkerServer{h}, opts) },
	} {
		path, handler := svc()
		mux.Handle(path, handler)
		h.logger.Info("registered service", "path", path)
	}

	// Webhook calls carry a webhook secret instead of an API token: they get
	// their own chain, and the secret is checked before the body is read.
	ingestOpts := connect.WithHandlerOptions(
		connect.WithInterceptors(otelI, telemetry.NewLoggingInterceptor(h.logger)),
		connect.WithReadMaxBytes(maxInputBytes),
	)
	path, ingest := ajsv1connect.NewWebhookIngestServiceHandler(&WebhookIngestServer{h}, ingestOpts)
	ingest = h.webhookAuth(ingest)
	mux.Handle(path, ingest)
	mux.Handle("POST "+WebhookPathPrefix+"{namespace}/{webhook_id}", webhookAlias(ingest))
	mux.Handle("POST "+WebhookPathPrefix+"{namespace}/events/{webhook_id}", eventWebhookAlias(ingest))
	h.logger.Info("registered service", "path", path, "alias", WebhookPathPrefix+"{namespace}/{webhook_id}")
	if h.authRoutes != nil {
		h.authRoutes(mux)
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
	// schedules may be nil.
	schedules *schedules.Syncer
	logs      LogStore
	// taskQueueOverride replaces every job's task queue when set.
	taskQueueOverride string
	summaries         SummaryConfig
	// now is the clock for late_by.
	now func() time.Time
	// secretKey may be nil (Slack alerts off).
	secretKey     *secretbox.Box
	slack         notify.Slack
	notifyMetrics *notify.Metrics
	// temporal may be nil.
	temporal          TemporalHealth
	orchestratorQueue string
	authorizer        auth.Authorizer
	sessions          auth.SessionStore
	secureCookies     bool
	authRoutes        func(mux *http.ServeMux)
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
