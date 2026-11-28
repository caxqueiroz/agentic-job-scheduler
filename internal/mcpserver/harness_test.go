package mcpserver_test

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/protobuf/types/known/structpb"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1/ajsv1connect"
	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/api"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/auth"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/inputschema"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/mcpserver"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/runs"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/testdb"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/tokens"
)

func TestMain(m *testing.M) { testdb.Main(m) }

// fakeLauncher accepts every start, like a healthy Temporal with no worker.
type fakeLauncher struct {
	mu        sync.Mutex
	workflows map[string]bool
	signals   []runs.ApprovalSignal
}

func (f *fakeLauncher) Start(_ context.Context, p runs.StartParams) (runs.StartResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.workflows[p.WorkflowID] = true
	return runs.StartResult{TemporalRunID: "t-" + p.RunID.String()}, nil
}

func (f *fakeLauncher) Describe(_ context.Context, id string) (runs.WorkflowInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.workflows[id] {
		return runs.WorkflowInfo{}, runs.ErrNotFound
	}
	return runs.WorkflowInfo{TemporalRunID: "t", Running: true}, nil
}

func (f *fakeLauncher) Cancel(context.Context, string) error { return nil }

func (f *fakeLauncher) Signal(_ context.Context, id string, sig runs.ApprovalSignal) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.workflows[id] {
		return runs.ErrNotFound
	}
	f.signals = append(f.signals, sig)
	return nil
}

func (f *fakeLauncher) SignalEvent(context.Context, string, runs.EventSignal) error { return nil }

// sent returns the approval signals sent so far.
func (f *fakeLauncher) sent() []runs.ApprovalSignal {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.signals)
}

// harness is the real API on Postgres, behind an httptest server.
type harness struct {
	t        *testing.T
	api      *httptest.Server
	pool     *pgxpool.Pool
	q        *db.Queries
	launcher *fakeLauncher
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	pool, err := pgxpool.New(context.Background(), testdb.New(t))
	if err != nil {
		t.Fatalf("pool: %v", err)
	}
	t.Cleanup(pool.Close)
	logger := slog.New(slog.DiscardHandler)
	launcher := &fakeLauncher{workflows: map[string]bool{}}
	svc := runs.NewService(db.New(pool), launcher, logger, runs.Config{})
	mux := http.NewServeMux()
	if err := api.Register(mux, api.Deps{Pool: pool, Runs: svc, Logger: logger}); err != nil {
		t.Fatalf("Register: %v", err)
	}
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return &harness{t: t, api: srv, pool: pool, q: db.New(pool), launcher: launcher}
}

// token mints a test token in namespace ns.
func (h *harness) token(ns string, scopes ...auth.Scope) string {
	h.t.Helper()
	_, secret, err := tokens.Bootstrap(context.Background(), h.pool, ns, "test", scopes)
	if err != nil {
		h.t.Fatalf("bootstrap token: %v", err)
	}
	return secret
}

type bearer string

func (b bearer) WrapUnary(next connect.UnaryFunc) connect.UnaryFunc {
	return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
		req.Header().Set("Authorization", "Bearer "+string(b))
		return next(ctx, req)
	}
}
func (b bearer) WrapStreamingClient(n connect.StreamingClientFunc) connect.StreamingClientFunc {
	return n
}
func (b bearer) WrapStreamingHandler(n connect.StreamingHandlerFunc) connect.StreamingHandlerFunc {
	return n
}

// deploy deploys job with an input schema that requires a string "topic"
// and two tasks, summarize after fetch.
func (h *harness) deploy(adminToken, job string) {
	h.t.Helper()
	h.deploySchema(adminToken, job, map[string]any{
		"type":       "object",
		"properties": map[string]any{"topic": map[string]any{"type": "string"}},
		"required":   []any{"topic"},
	})
}

// deploySchema deploys job with the given input schema value under the
// spec's inputSchema key, as `ajs spec` writes it; nil deploys a spec
// without one.
func (h *harness) deploySchema(adminToken, job string, inputSchema any) {
	h.deploySchemaKey(adminToken, job, inputschema.SpecKey, inputSchema)
}

// deploySchemaKey is deploySchema with the spec key given: inputSchema or
// its proto name input_schema.
func (h *harness) deploySchemaKey(adminToken, job, key string, inputSchema any) {
	h.t.Helper()
	m := map[string]any{
		"tasks": []any{map[string]any{"id": "fetch"}, map[string]any{"id": "summarize"}},
		"edges": []any{map[string]any{"from": "fetch", "to": "summarize"}},
	}
	if inputSchema != nil {
		m[key] = inputSchema
	}
	spec, err := structpb.NewStruct(m)
	if err != nil {
		h.t.Fatal(err)
	}
	c := ajsv1connect.NewJobServiceClient(h.api.Client(), h.api.URL, connect.WithInterceptors(bearer(adminToken)))
	if _, err := c.DeployJobVersion(context.Background(), connect.NewRequest(&ajsv1.DeployJobVersionRequest{
		JobName: job, Spec: spec, CodeRef: "registry.example/jobs:1",
	})); err != nil {
		h.t.Fatalf("deploy %s: %v", job, err)
	}
}

// deployLinear deploys testdata's linear job spec, a spec the API can
// decode (unlike deploy's minimal one), as job, without its schedule.
func (h *harness) deployLinear(adminToken, job string) {
	h.t.Helper()
	b, err := os.ReadFile("../../testdata/jobspec/linear.json")
	if err != nil {
		h.t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		h.t.Fatal(err)
	}
	delete(m, "schedule")
	spec, err := structpb.NewStruct(m)
	if err != nil {
		h.t.Fatal(err)
	}
	c := ajsv1connect.NewJobServiceClient(h.api.Client(), h.api.URL, connect.WithInterceptors(bearer(adminToken)))
	if _, err := c.DeployJobVersion(context.Background(), connect.NewRequest(&ajsv1.DeployJobVersionRequest{
		JobName: job, Spec: spec, CodeRef: "registry.example/jobs:1",
	})); err != nil {
		h.t.Fatalf("deploy %s: %v", job, err)
	}
}

// failRun records a failed run in the index as the orchestrator would:
// fetch fails twice, the run fails.
func (h *harness) failRun(ns, runID string) {
	h.t.Helper()
	ctx := context.Background()
	n, err := h.q.EnsureNamespace(ctx, ns)
	if err != nil {
		h.t.Fatal(err)
	}
	id := uuid.MustParse(runID)
	now := time.Now()
	at := pgtype.Timestamptz{Time: now, Valid: true}
	for i, e := range []string{"rate limited by provider", "timeout after 30s"} {
		if _, err := h.q.UpsertTaskRun(ctx, db.UpsertTaskRunParams{
			NamespaceID: n.ID, RunID: id, TaskID: "fetch", Attempt: int32(i + 1), Status: "failed",
			StartedAt: at, FinishedAt: at, Error: pgtype.Text{String: e, Valid: true},
		}); err != nil {
			h.t.Fatal(err)
		}
	}
	if _, err := h.q.OrchestratorFinishRun(ctx, db.OrchestratorFinishRunParams{
		NamespaceID: n.ID, ID: id, Status: "failed", FinishedAt: now,
		Error: pgtype.Text{String: "task fetch failed", Valid: true},
	}); err != nil {
		h.t.Fatal(err)
	}
}

// namespaceID returns the ID of namespace ns.
func (h *harness) namespaceID(ns string) uuid.UUID {
	h.t.Helper()
	n, err := h.q.EnsureNamespace(context.Background(), ns)
	if err != nil {
		h.t.Fatal(err)
	}
	return n.ID
}

// approval records an approval step of a run as the orchestrator would.
// A decided step gets decider and comment.
func (h *harness) approval(ns, runID, taskID, status, decider, comment string) {
	h.t.Helper()
	p := db.UpsertApprovalParams{
		NamespaceID: h.namespaceID(ns), RunID: uuid.MustParse(runID), TaskID: taskID,
		Message: "Publish the synthetic digest?", Status: status, OnTimeout: "reject", RequestedAt: time.Now(),
	}
	if status != "waiting" {
		tokenID := uuid.New()
		p.DecidedByTokenID = &tokenID
		p.DecidedByName = pgtype.Text{String: decider, Valid: true}
		p.DecidedAt = pgtype.Timestamptz{Time: time.Now(), Valid: true}
		p.Comment = pgtype.Text{String: comment, Valid: comment != ""}
	}
	if err := h.q.UpsertApproval(context.Background(), p); err != nil {
		h.t.Fatalf("upsert approval: %v", err)
	}
}

// taskRun records a running attempt of a task row ("fetch" or "fetch[1]").
func (h *harness) taskRun(ns, runID, taskRowID string, attempt int32) {
	h.t.Helper()
	if _, err := h.q.UpsertTaskRun(context.Background(), db.UpsertTaskRunParams{
		NamespaceID: h.namespaceID(ns), RunID: uuid.MustParse(runID), TaskID: taskRowID, Attempt: attempt,
		Status: "running", StartedAt: pgtype.Timestamptz{Time: time.Now(), Valid: true},
	}); err != nil {
		h.t.Fatalf("upsert task run: %v", err)
	}
}

// appendLogs stores n log lines "<prefix> <i>" of one task attempt through
// the worker API, as a worker with a run-scope token does.
func (h *harness) appendLogs(token, runID, taskID string, item *int32, attempt int32, prefix string, n int) {
	h.t.Helper()
	lines := make([]*ajsv1.LogLine, 0, n)
	for i := range n {
		level := ajsv1.LogLevel_LOG_LEVEL_INFO
		if i == 1 {
			level = ajsv1.LogLevel_LOG_LEVEL_WARN
		}
		lines = append(lines, &ajsv1.LogLine{Seq: int64(i), Level: level, Message: fmt.Sprintf("%s %d", prefix, i)})
	}
	c := ajsv1connect.NewWorkerServiceClient(h.api.Client(), h.api.URL, connect.WithInterceptors(bearer(token)))
	if _, err := c.AppendTaskLogs(context.Background(), connect.NewRequest(&ajsv1.AppendTaskLogsRequest{
		RunId: runID, TaskId: taskID, ItemIndex: item, Attempt: attempt, Lines: lines,
	})); err != nil {
		h.t.Fatalf("append logs: %v", err)
	}
}

// session connects an MCP client in memory to a server with a fixed token,
// the way stdio works.
func (h *harness) session(token string) *mcp.ClientSession {
	h.t.Helper()
	srv, err := mcpserver.New(mcpserver.Config{APIURL: h.api.URL, HTTPClient: h.api.Client(), Token: token})
	if err != nil {
		h.t.Fatalf("New: %v", err)
	}
	return connectInMemory(h.t, srv)
}

func connectInMemory(t *testing.T, srv *mcpserver.Server) *mcp.ClientSession {
	t.Helper()
	ctx := context.Background()
	ct, st := mcp.NewInMemoryTransports()
	ss, err := srv.MCP().Connect(ctx, st, nil)
	if err != nil {
		t.Fatalf("server connect: %v", err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}
	t.Cleanup(func() {
		_ = cs.Close()
		_ = ss.Close()
	})
	return cs
}

// call calls a tool and decodes its structured output into out (if not
// nil). It returns the tool error, or nil.
func call(t *testing.T, cs *mcp.ClientSession, tool string, args map[string]any, out any) *mcpserver.ToolError {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		t.Fatalf("%s: protocol error: %v", tool, err)
	}
	if res.IsError {
		text := ""
		if len(res.Content) > 0 {
			if tc, ok := res.Content[0].(*mcp.TextContent); ok {
				text = tc.Text
			}
		}
		te, ok := mcpserver.ParseToolError(text)
		if !ok {
			t.Fatalf("%s: tool error without a code: %q", tool, text)
		}
		return te
	}
	if out != nil {
		b, err := json.Marshal(res.StructuredContent)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(b, out); err != nil {
			t.Fatalf("%s: decode %s: %v", tool, b, err)
		}
	}
	return nil
}

func mustOK(t *testing.T, te *mcpserver.ToolError, what string) {
	t.Helper()
	if te != nil {
		t.Fatalf("%s: %v", what, te)
	}
}

func wantCode(t *testing.T, te *mcpserver.ToolError, code mcpserver.Code, what string) {
	t.Helper()
	if te == nil || te.Code != code {
		t.Fatalf("%s: err = %v, want code %s", what, te, code)
	}
}

func contains(s, sub string) bool { return strings.Contains(s, sub) }
