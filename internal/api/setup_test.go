package api_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/api"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/auth"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/notify"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/secretbox"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/server"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/testdb"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/tokens"
)

// TestSetup runs the production wiring against a fresh database: migrations
// at start, authenticated Health, /metrics on its own listener, cleanup.
// Temporal is not contacted (the client connects lazily).
func TestSetup(t *testing.T) {
	dbURL := testdb.NewEmpty(t)
	t.Setenv("DATABASE_URL", dbURL)
	t.Setenv("AJS_MIGRATE", "up")
	t.Setenv("METRICS_PORT", "0")
	t.Setenv("TEMPORAL_ADDRESS", "127.0.0.1:1")
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", "")
	t.Setenv("AJS_SECRET_KEY", "")

	logs := &syncBuffer{}
	logger := slog.New(slog.NewJSONHandler(logs, nil))
	ctx, cancel := context.WithCancel(context.Background())
	mux := server.NewMux()
	cleanup, err := api.Setup(ctx, mux, logger)
	if err != nil {
		cancel()
		t.Fatalf("Setup: %v", err)
	}
	srv := httptest.NewServer(mux)
	defer func() {
		srv.Close()
		cancel()
		cleanup()
	}()

	// Migrations ran: a token can be minted.
	pool, err := pgxpool.New(context.Background(), dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	_, secret, err := tokens.Bootstrap(context.Background(), pool, "team-a", "t", []auth.Scope{auth.ScopeRead})
	if err != nil {
		t.Fatalf("bootstrap after migrate: %v", err)
	}

	h := &harness{t: t, srv: srv}
	_, err = h.clients("").health.Check(context.Background(), connect.NewRequest(&ajsv1.CheckRequest{}))
	wantCode(t, err, connect.CodeUnauthenticated)
	if _, err := h.clients(secret).health.Check(context.Background(), connect.NewRequest(&ajsv1.CheckRequest{})); err != nil {
		t.Fatalf("Check with token: %v", err)
	}
	resp, err := srv.Client().Get(srv.URL + "/healthz") //nolint:noctx // test
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("/healthz = %v, %v", resp, err)
	}
	_ = resp.Body.Close()

	metricsAddr := ""
	sc := bufio.NewScanner(strings.NewReader(logs.String()))
	for sc.Scan() {
		var rec struct {
			Msg  string `json:"msg"`
			Addr string `json:"metrics_addr"`
		}
		if json.Unmarshal(sc.Bytes(), &rec) == nil && rec.Msg == "api ready" {
			metricsAddr = rec.Addr
		}
	}
	if metricsAddr == "" {
		t.Fatalf("no metrics address logged: %s", logs.String())
	}
	if !strings.Contains(logs.String(), "slack alerts off: AJS_SECRET_KEY is not set") {
		t.Errorf("no slack alerts off log: %s", logs.String())
	}
	// The listener is on every interface ("[::]:port" or "0.0.0.0:port").
	// Dial loopback in its family: on macOS a dial to "[::]" can reach
	// another process (Docker's port proxy may hold the port on 127.0.0.1).
	mhost, mport, err := net.SplitHostPort(metricsAddr)
	if err != nil {
		t.Fatalf("metrics_addr %q: %v", metricsAddr, err)
	}
	if ip := net.ParseIP(mhost); ip != nil && ip.To4() != nil {
		metricsAddr = net.JoinHostPort("127.0.0.1", mport)
	} else {
		metricsAddr = net.JoinHostPort("::1", mport)
	}
	mresp, err := http.Get("http://" + metricsAddr + "/metrics") //nolint:noctx // test
	if err != nil {
		t.Fatalf("GET /metrics: %v", err)
	}
	body, _ := io.ReadAll(mresp.Body)
	_ = mresp.Body.Close()
	if mresp.StatusCode != http.StatusOK || !strings.Contains(string(body), "rpc_server_") {
		var names []string
		for line := range strings.SplitSeq(string(body), "\n") {
			if strings.HasPrefix(line, "# TYPE") && !strings.Contains(line, " go_") && !strings.Contains(line, " process_") {
				names = append(names, line)
			}
		}
		t.Fatalf("/metrics status %d lacks RPC metrics; non-runtime metrics: %v", mresp.StatusCode, names)
	}
	// The metrics listener does not serve the API.
	if r, err := http.Get("http://" + metricsAddr + "/ajs.v1.HealthService/Check"); err == nil { //nolint:noctx // test
		_ = r.Body.Close()
		if r.StatusCode != http.StatusNotFound {
			t.Fatalf("metrics port serves the API: HTTP %d", r.StatusCode)
		}
	}
}

// TestSetupSendsSlackAlerts: with AJS_SECRET_KEY set, Setup starts the
// sender, which posts a queued alert to AJS_SLACK_URL_OVERRIDE; cleanup
// waits for it to stop.
func TestSetupSendsSlackAlerts(t *testing.T) {
	posted := make(chan string, 1)
	slack := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case posted <- r.URL.Path:
		default:
		}
	}))
	defer slack.Close()

	key := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{3}, 32))
	dbURL := testdb.New(t)
	t.Setenv("DATABASE_URL", dbURL)
	t.Setenv("AJS_MIGRATE", "")
	t.Setenv("METRICS_PORT", "0")
	t.Setenv("TEMPORAL_ADDRESS", "127.0.0.1:1")
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", "")
	t.Setenv("AJS_SECRET_KEY", key)
	t.Setenv("AJS_SLACK_URL_OVERRIDE", slack.URL)

	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	box, err := secretbox.ParseKey(key)
	if err != nil {
		t.Fatal(err)
	}
	var nsID uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO namespaces (name) VALUES ('team-a') RETURNING id`).Scan(&nsID); err != nil {
		t.Fatal(err)
	}
	hook := "https://hooks.slack.com/services/T0000/B0000/XXXXXXXX"
	if _, err := pool.Exec(ctx, `INSERT INTO notification_settings (namespace_id, slack_url_sealed, slack_host, events)
		VALUES ($1, $2, 'hooks.slack.com', '{calendar_coverage_ending}')`, nsID, box.Seal([]byte(hook), notify.WebhookAAD(nsID))); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `WITH c AS (INSERT INTO calendars (namespace_id, name) VALUES ($1, 'de') RETURNING id)
		INSERT INTO notifications (namespace_id, event, dedupe_key, calendar_id)
		SELECT $1, 'calendar_coverage_ending', 'calendar_coverage_ending:' || c.id || ':none', c.id FROM c`, nsID); err != nil {
		t.Fatal(err)
	}

	logs := &syncBuffer{}
	runCtx, cancel := context.WithCancel(ctx)
	cleanup, err := api.Setup(runCtx, server.NewMux(), slog.New(slog.NewJSONHandler(logs, nil)))
	if err != nil {
		cancel()
		t.Fatalf("Setup: %v", err)
	}
	select {
	case path := <-posted:
		if path != "/services/T0000/B0000/XXXXXXXX" {
			t.Errorf("posted to %q", path)
		}
	case <-time.After(15 * time.Second):
		t.Error("no alert posted")
	}
	cancel()
	cleanup()
	if strings.Contains(logs.String(), "slack alerts off") || strings.Contains(logs.String(), "XXXXXXXX") {
		t.Errorf("logs: %s", logs.String())
	}
}
