package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/trace"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/interceptor"
	temporallog "go.temporal.io/sdk/log"

	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/auth"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/fga"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/heartbeat"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/migrate"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/notify"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/runs"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/schedules"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/secretbox"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/sso"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/telemetry"
)

// Config is the API's runtime configuration, read from the environment.
type Config struct {
	DatabaseURL       string        // DATABASE_URL (required)
	Migrate           bool          // AJS_MIGRATE=up applies migrations at start
	TemporalAddress   string        // TEMPORAL_ADDRESS, default localhost:7233
	TemporalNamespace string        // TEMPORAL_NAMESPACE, default "default"
	TaskQueue         string        // TEMPORAL_TASK_QUEUE, default ajs-orchestrator
	MetricsPort       string        // METRICS_PORT, default 9090
	ReconcileInterval time.Duration // AJS_RECONCILE_INTERVAL, default 30s
	// FailureClassifierInterval is how often failed runs get their cause
	// stored (AJS_FAILURE_CLASSIFIER_INTERVAL, default 30s).
	FailureClassifierInterval time.Duration
	TaskQueueOverride         string // AJS_TASK_QUEUE_OVERRIDE (local development only)
	// Language model summaries of failure explanations, off by default:
	// AJS_EXPLAIN_LLM_SUMMARY=true, AJS_EXPLAIN_TASK_QUEUE (default
	// ajs-explain), AJS_EXPLAIN_TIMEOUT (default 30s).
	ExplainSummary      bool
	ExplainTaskQueue    string
	ExplainSummaryLimit time.Duration
	// Slack alerts: AJS_SECRET_KEY (base64 of 32 bytes; nil when unset),
	// AJS_UI_URL (links in messages, trailing slash trimmed) and
	// AJS_SLACK_URL_OVERRIDE (local stacks only: the sender posts to this
	// base with the stored URL's path).
	SecretKey        *secretbox.Box
	UIURL            string
	SlackURLOverride string
	// OpenFGA authorization: AJS_FGA_URL enables OpenFGA checks and AccessService.
	FGAURL       string
	FGAAPIToken  string
	FGAStoreID   string
	FGAStoreName string
	FGAModelID   string
	FGAAutoSync  bool
	// Google OIDC SSO: AJS_OIDC_GOOGLE_CLIENT_ID + SECRET + ALLOWED_DOMAINS.
	GoogleClientID       string
	GoogleClientSecret   string
	GoogleIssuerURL      string
	GoogleAllowedDomains []string
	SSODefaultNamespace  string
	SSOAdminEmails       []string
	SessionTTL           time.Duration
	SessionMaxAge        time.Duration
	TokenLoginEnabled    bool
}

// ConfigFromEnv reads Config from environment variables.
func ConfigFromEnv() (Config, error) {
	c := Config{
		DatabaseURL:               os.Getenv("DATABASE_URL"),
		Migrate:                   os.Getenv("AJS_MIGRATE") == "up",
		TemporalAddress:           envOr("TEMPORAL_ADDRESS", "localhost:7233"),
		TemporalNamespace:         envOr("TEMPORAL_NAMESPACE", "default"),
		TaskQueue:                 envOr("TEMPORAL_TASK_QUEUE", runs.DefaultTaskQueue),
		MetricsPort:               envOr("METRICS_PORT", "9090"),
		ReconcileInterval:         30 * time.Second,
		FailureClassifierInterval: 30 * time.Second,
		TaskQueueOverride:         os.Getenv("AJS_TASK_QUEUE_OVERRIDE"),
		ExplainTaskQueue:          envOr("AJS_EXPLAIN_TASK_QUEUE", runs.DefaultExplainTaskQueue),
		FGAAPIToken:               os.Getenv("AJS_FGA_API_TOKEN"),
		FGAStoreID:                os.Getenv("AJS_FGA_STORE_ID"),
		FGAStoreName:              envOr("AJS_FGA_STORE_NAME", fga.DefaultStoreName),
		FGAModelID:                os.Getenv("AJS_FGA_MODEL_ID"),
		GoogleClientID:            strings.TrimSpace(os.Getenv("AJS_OIDC_GOOGLE_CLIENT_ID")),
		GoogleClientSecret:        strings.TrimSpace(os.Getenv("AJS_OIDC_GOOGLE_CLIENT_SECRET")),
		GoogleIssuerURL:           envOr("AJS_OIDC_GOOGLE_ISSUER_URL", sso.GoogleIssuerURL),
		GoogleAllowedDomains:      splitCSV(os.Getenv("AJS_OIDC_GOOGLE_ALLOWED_DOMAINS")),
		SSODefaultNamespace:       envOr("AJS_SSO_DEFAULT_NAMESPACE", "default"),
		SSOAdminEmails:            splitCSV(os.Getenv("AJS_SSO_ADMIN_EMAILS")),
		SessionTTL:                DefaultSessionTTL,
		SessionMaxAge:             DefaultSessionMaxAge,
		TokenLoginEnabled:         true,
	}
	if c.DatabaseURL == "" {
		return Config{}, errors.New("DATABASE_URL is not set")
	}
	switch v := os.Getenv("AJS_EXPLAIN_LLM_SUMMARY"); v {
	case "", "false", "0":
	case "true", "1":
		c.ExplainSummary = true
	default:
		return Config{}, fmt.Errorf("invalid AJS_EXPLAIN_LLM_SUMMARY %q (true or false)", v)
	}
	if v := os.Getenv("AJS_EXPLAIN_TIMEOUT"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 {
			return Config{}, fmt.Errorf("invalid AJS_EXPLAIN_TIMEOUT %q", v)
		}
		c.ExplainSummaryLimit = d
	}
	if v := os.Getenv("AJS_RECONCILE_INTERVAL"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 {
			return Config{}, fmt.Errorf("invalid AJS_RECONCILE_INTERVAL %q", v)
		}
		c.ReconcileInterval = d
	}
	if v := os.Getenv("AJS_FAILURE_CLASSIFIER_INTERVAL"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 {
			return Config{}, fmt.Errorf("invalid AJS_FAILURE_CLASSIFIER_INTERVAL %q", v)
		}
		c.FailureClassifierInterval = d
	}
	if v := os.Getenv("AJS_SECRET_KEY"); v != "" {
		box, err := secretbox.ParseKey(v)
		if err != nil {
			// The value is never included in the error.
			return Config{}, fmt.Errorf("invalid AJS_SECRET_KEY: %w", err)
		}
		c.SecretKey = box
	}
	if v := os.Getenv("AJS_UI_URL"); v != "" {
		if !absoluteHTTPURL(v) {
			return Config{}, fmt.Errorf("invalid AJS_UI_URL %q", v)
		}
		c.UIURL = strings.TrimRight(v, "/")
	}
	if v := os.Getenv("AJS_SLACK_URL_OVERRIDE"); v != "" {
		if !absoluteHTTPURL(v) {
			return Config{}, fmt.Errorf("invalid AJS_SLACK_URL_OVERRIDE %q", v)
		}
		c.SlackURLOverride = v
	}
	if v := os.Getenv("AJS_FGA_URL"); v != "" {
		if !absoluteHTTPURL(v) {
			return Config{}, fmt.Errorf("invalid AJS_FGA_URL %q", v)
		}
		c.FGAURL = strings.TrimRight(v, "/")
	}
	autoSync, err := parseBoolEnv("AJS_FGA_AUTO_SYNC", false)
	if err != nil {
		return Config{}, err
	}
	c.FGAAutoSync = autoSync
	tokenLogin, err := parseBoolEnv("AJS_TOKEN_LOGIN_ENABLED", true)
	if err != nil {
		return Config{}, err
	}
	c.TokenLoginEnabled = tokenLogin
	if v := os.Getenv("AJS_SESSION_TTL"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 {
			return Config{}, fmt.Errorf("invalid AJS_SESSION_TTL %q", v)
		}
		c.SessionTTL = d
	}
	if v := os.Getenv("AJS_SESSION_MAX_AGE"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 {
			return Config{}, fmt.Errorf("invalid AJS_SESSION_MAX_AGE %q", v)
		}
		c.SessionMaxAge = d
	}
	if c.SessionMaxAge < c.SessionTTL {
		return Config{}, errors.New("AJS_SESSION_MAX_AGE must be >= AJS_SESSION_TTL")
	}
	if !absoluteHTTPURL(c.GoogleIssuerURL) {
		return Config{}, fmt.Errorf("invalid AJS_OIDC_GOOGLE_ISSUER_URL %q", c.GoogleIssuerURL)
	}
	if c.GoogleClientID != "" || c.GoogleClientSecret != "" {
		if c.GoogleClientID == "" || c.GoogleClientSecret == "" {
			return Config{}, errors.New("both AJS_OIDC_GOOGLE_CLIENT_ID and AJS_OIDC_GOOGLE_CLIENT_SECRET are required for Google SSO")
		}
		if len(c.GoogleAllowedDomains) == 0 {
			return Config{}, errors.New("AJS_OIDC_GOOGLE_ALLOWED_DOMAINS is required when Google SSO is enabled")
		}
		if c.SecretKey == nil {
			return Config{}, errors.New("AJS_SECRET_KEY is required when Google SSO is enabled")
		}
		if c.UIURL == "" {
			return Config{}, errors.New("AJS_UI_URL is required when Google SSO is enabled")
		}
		if c.FGAURL == "" {
			return Config{}, errors.New("AJS_FGA_URL is required when Google SSO is enabled")
		}
	}
	return c, nil
}

func parseBoolEnv(key string, def bool) (bool, error) {
	switch v := os.Getenv(key); v {
	case "":
		return def, nil
	case "false", "0":
		return false, nil
	case "true", "1":
		return true, nil
	default:
		return false, fmt.Errorf("invalid %s %q (true or false)", key, v)
	}
}

func splitCSV(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var out []string
	for _, part := range strings.Split(raw, ",") {
		part = strings.ToLower(strings.TrimSpace(part))
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}

// absoluteHTTPURL reports whether s is an absolute http or https URL.
func absoluteHTTPURL(s string) bool {
	u, err := url.Parse(s)
	if err != nil {
		return false
	}
	return (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// temporalClientOptions are the API's Temporal client options. The tracing
// interceptor carries an RPC's trace into the workflows it starts (runs,
// retries, failure summaries).
func temporalClientOptions(cfg Config, logger *slog.Logger, tp trace.TracerProvider) (client.Options, error) {
	tr, err := telemetry.NewTemporalTracing(tp)
	if err != nil {
		return client.Options{}, err
	}
	return client.Options{
		HostPort:     cfg.TemporalAddress,
		Namespace:    cfg.TemporalNamespace,
		Logger:       temporallog.NewStructuredLogger(logger.With("component", "temporal")),
		Interceptors: []interceptor.ClientInterceptor{tr},
	}, nil
}

// Setup builds the API from the environment for app.Service: telemetry,
// migrations (opt-in), the database pool, the Temporal client, the
// services, the run and schedule reconcilers, the Slack alert sender (only
// with AJS_SECRET_KEY), the failure classifier and the metrics listener.
func Setup(ctx context.Context, mux *http.ServeMux, logger *slog.Logger) (func(), error) {
	cfg, err := ConfigFromEnv()
	if err != nil {
		return nil, err
	}
	tel, err := telemetry.Setup(ctx, "ajs-api")
	if err != nil {
		return nil, err
	}
	if cfg.Migrate {
		v, err := migrate.Up(ctx, cfg.DatabaseURL)
		if err != nil {
			return nil, err
		}
		logger.Info("migrations applied", "version", v)
	}
	pool, err := pgxpool.New(ctx, cfg.DatabaseURL)
	if err != nil {
		return nil, fmt.Errorf("open database pool: %w", err)
	}
	copts, err := temporalClientOptions(cfg, logger, otel.GetTracerProvider())
	if err != nil {
		pool.Close()
		return nil, err
	}
	tc, err := client.NewLazyClient(copts)
	if err != nil {
		pool.Close()
		return nil, fmt.Errorf("create temporal client: %w", err)
	}
	notifyMetrics, err := notify.NewMetrics(otel.Meter(notify.MeterName))
	if err != nil {
		tc.Close()
		pool.Close()
		return nil, err
	}
	slack := notify.Slack{Override: cfg.SlackURLOverride}
	launcher := runs.NewTemporalLauncher(tc, cfg.TaskQueue)
	beater := heartbeat.New(pool, logger)
	svc := runs.NewService(db.New(pool), launcher, logger, runs.Config{OnPass: beater.OnPass(heartbeat.RunReconciler)})
	syncer := schedules.NewSyncer(pool, schedules.NewTemporalScheduler(tc, cfg.TaskQueue), logger, schedules.Config{OnPass: beater.OnPass(heartbeat.ScheduleReconciler)})

	var authorizer auth.Authorizer
	if cfg.FGAURL != "" {
		fgaMetrics, err := fga.NewMetrics(otel.Meter(fga.MeterName))
		if err != nil {
			tc.Close()
			pool.Close()
			return nil, err
		}
		if cfg.FGAAPIToken == "" && !fga.IsLoopbackURL(cfg.FGAURL) {
			logger.Warn("openfga configured without AJS_FGA_API_TOKEN on a non-loopback URL", "fga_url", cfg.FGAURL)
		}
		fgaClient, err := fga.NewClient(fga.Config{
			BaseURL:  cfg.FGAURL,
			APIToken: cfg.FGAAPIToken,
			StoreID:  cfg.FGAStoreID,
			ModelID:  cfg.FGAModelID,
			Metrics:  fgaMetrics,
		})
		if err != nil {
			tc.Close()
			pool.Close()
			return nil, err
		}
		syncRes, err := fgaClient.SyncStoreAndModel(ctx, fga.SyncOptions{
			StoreName: cfg.FGAStoreName,
			AutoSync:  cfg.FGAAutoSync,
		})
		if err != nil {
			tc.Close()
			pool.Close()
			return nil, fmt.Errorf("sync openfga: %w", err)
		}
		logger.Info("openfga ready", "store_id", syncRes.StoreID, "model_id", syncRes.ModelID,
			"created_store", syncRes.CreatedStore, "created_model", syncRes.CreatedModel)
		authorizer = fgaClient
	}

	secureCookies := strings.HasPrefix(cfg.UIURL, "https://")
	var providers []*sso.OIDCProvider
	if cfg.GoogleClientID != "" {
		googleProv, err := sso.NewOIDCProvider(sso.OIDCConfig{
			ID:             "google",
			DisplayName:    "Google",
			IssuerURL:      cfg.GoogleIssuerURL,
			ClientID:       cfg.GoogleClientID,
			ClientSecret:   cfg.GoogleClientSecret,
			RedirectURL:    cfg.UIURL + "/auth/callback/google",
			AllowedDomains: cfg.GoogleAllowedDomains,
			RequireHD:      true,
		})
		if err != nil {
			tc.Close()
			pool.Close()
			return nil, fmt.Errorf("configure google oidc: %w", err)
		}
		providers = append(providers, googleProv)
		logger.Info("google oidc enabled", "allowed_domains_count", len(cfg.GoogleAllowedDomains),
			"default_namespace", cfg.SSODefaultNamespace, "secure_cookies", secureCookies)
	}
	ssoHandler := sso.NewHandler(sso.HandlerConfig{
		Providers:        providers,
		Store:            sso.NewPGStore(pool),
		Authorizer:       authorizer,
		SecretKey:        cfg.SecretKey,
		DefaultNamespace: cfg.SSODefaultNamespace,
		AdminEmails:      cfg.SSOAdminEmails,
		SessionTTL:       cfg.SessionTTL,
		SessionMaxAge:    cfg.SessionMaxAge,
		SecureCookies:    secureCookies,
		TokenLogin:       cfg.TokenLoginEnabled,
		Logger:           logger.With("component", "sso"),
	})

	h, err := newHandlers(Deps{
		Pool: pool, Runs: svc, Logger: logger, TaskQueueOverride: cfg.TaskQueueOverride, Schedules: syncer,
		Temporal: NewTemporalHealth(tc, time.Now), OrchestratorTaskQueue: cfg.TaskQueue,
		SecretKey: cfg.SecretKey, UIURL: cfg.UIURL, Slack: slack, NotifyMetrics: notifyMetrics,
		Authorizer: authorizer, SessionTTL: cfg.SessionTTL, SessionMaxAge: cfg.SessionMaxAge,
		SecureCookies: secureCookies, AuthRoutes: ssoHandler.Register,
		Summaries: SummaryConfig{
			Enabled: cfg.ExplainSummary, TaskQueue: cfg.ExplainTaskQueue, Timeout: cfg.ExplainSummaryLimit,
			Summarizer: launcher,
		},
	})
	if err == nil {
		err = h.register(mux)
	}
	if err != nil {
		tc.Close()
		pool.Close()
		return nil, err
	}

	metricsAddr, stopMetrics, err := tel.ServeMetrics(ctx, logger, cfg.MetricsPort, "9090")
	if err != nil {
		tc.Close()
		pool.Close()
		return nil, err
	}

	reconcilerDone := make(chan struct{})
	go func() {
		defer close(reconcilerDone)
		svc.RunReconciler(ctx, cfg.ReconcileInterval)
	}()
	scheduleReconcilerDone := make(chan struct{})
	go func() {
		defer close(scheduleReconcilerDone)
		syncer.RunReconciler(ctx, cfg.ReconcileInterval)
	}()
	senderDone := make(chan struct{})
	if cfg.SecretKey == nil {
		close(senderDone)
		logger.Info("slack alerts off: AJS_SECRET_KEY is not set")
	} else {
		sender := notify.NewSender(pool, cfg.SecretKey, slack, logger, notify.SenderConfig{
			UIURL: cfg.UIURL, Metrics: notifyMetrics, OnPass: beater.OnPass(heartbeat.SlackSender),
		})
		go func() {
			defer close(senderDone)
			sender.Run(ctx)
		}()
	}
	classifier := NewFailureClassifier(pool, h, logger.With("component", "failure_classifier"),
		FailureClassifierConfig{Interval: cfg.FailureClassifierInterval})
	classifierDone := make(chan struct{})
	go func() {
		defer close(classifierDone)
		classifier.Run(ctx)
	}()
	sessionCleanupDone := make(chan struct{})
	go func() {
		defer close(sessionCleanupDone)
		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		q := db.New(pool)
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				sweepCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
				if err := q.DeleteExpiredUserSessions(sweepCtx); err != nil && ctx.Err() == nil {
					logger.Warn("session cleanup failed", "error", err)
				}
				cancel()
			}
		}
	}()
	logger.Info("api ready", "temporal_address", cfg.TemporalAddress, "task_queue", cfg.TaskQueue,
		"metrics_addr", metricsAddr, "traces_exported", tel.TracesExported)

	return func() {
		<-reconcilerDone
		<-scheduleReconcilerDone
		<-senderDone
		<-classifierDone
		<-sessionCleanupDone
		ssoHandler.Close()
		stopMetrics()
		tc.Close()
		pool.Close()
		shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := tel.Shutdown(shutdownCtx); err != nil {
			logger.Warn("telemetry shutdown failed", "error", err)
		}
	}, nil
}
