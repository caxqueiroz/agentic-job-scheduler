package api_test

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5/pgxpool"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/api"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/auth"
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
