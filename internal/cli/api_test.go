package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/api"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/auth"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/explain"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/runs"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/testdb"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/tokens"
)

// fakeLauncher accepts every start, like a healthy Temporal with no worker.
type fakeLauncher struct {
	mu        sync.Mutex
	workflows map[string]bool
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

func (f *fakeLauncher) Signal(context.Context, string, runs.ApprovalSignal) error { return nil }

// testAPI is the real API on Postgres, behind an httptest server.
type testAPI struct {
	t    *testing.T
	srv  *httptest.Server
	pool *pgxpool.Pool
	q    *db.Queries
}

func newTestAPI(t *testing.T) *testAPI {
	t.Helper()
	pool, err := pgxpool.New(context.Background(), testdb.New(t))
	if err != nil {
		t.Fatalf("pool: %v", err)
	}
	t.Cleanup(pool.Close)
	logger := slog.New(slog.DiscardHandler)
	svc := runs.NewService(db.New(pool), &fakeLauncher{workflows: map[string]bool{}}, logger, runs.Config{})
	mux := http.NewServeMux()
	if err := api.Register(mux, api.Deps{Pool: pool, Runs: svc, Logger: logger}); err != nil {
		t.Fatalf("Register: %v", err)
	}
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return &testAPI{t: t, srv: srv, pool: pool, q: db.New(pool)}
}

func (a *testAPI) token(ns string, scopes ...auth.Scope) string {
	a.t.Helper()
	_, secret, err := tokens.Bootstrap(context.Background(), a.pool, ns, "test", scopes)
	if err != nil {
		a.t.Fatalf("bootstrap token: %v", err)
	}
	return secret
}

// env is a test Env talking to the API; vars may set AJS_TOKEN.
func (a *testAPI) env(vars map[string]string) Env {
	all := map[string]string{"AJS_API_URL": a.srv.URL}
	for k, v := range vars {
		all[k] = v
	}
	e := testEnv(a.t, all)
	e.HTTP = a.srv.Client()
	return e
}

func (a *testAPI) namespaceID(ns string) uuid.UUID {
	a.t.Helper()
	n, err := a.q.EnsureNamespace(context.Background(), ns)
	if err != nil {
		a.t.Fatal(err)
	}
	return n.ID
}

// finish ends every unfinished run of ns as the orchestrator would. A
// failed run gets two failed attempts of task fetch.
func (a *testAPI) finish(ns, status string) {
	a.t.Helper()
	ctx := context.Background()
	nsID := a.namespaceID(ns)
	rows, err := a.pool.Query(ctx, "SELECT id FROM runs WHERE namespace_id = $1 AND finished_at IS NULL", nsID)
	if err != nil {
		a.t.Fatal(err)
	}
	var ids []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			a.t.Fatal(err)
		}
		ids = append(ids, id)
	}
	rows.Close()
	now := time.Now()
	at := pgtype.Timestamptz{Time: now, Valid: true}
	for _, id := range ids {
		var runErr pgtype.Text
		if status == "failed" {
			for i, e := range []string{"rate limited by provider", "timeout after 30s"} {
				if err := a.q.UpsertTaskRun(ctx, db.UpsertTaskRunParams{
					NamespaceID: nsID, RunID: id, TaskID: "fetch", Attempt: int32(i + 1), Status: "failed",
					StartedAt: at, FinishedAt: at, Error: pgtype.Text{String: e, Valid: true},
				}); err != nil {
					a.t.Fatal(err)
				}
			}
			runErr = pgtype.Text{String: "task fetch failed", Valid: true}
		}
		if _, err := a.q.OrchestratorFinishRun(ctx, db.OrchestratorFinishRunParams{
			NamespaceID: nsID, ID: id, Status: status, FinishedAt: now, Error: runErr,
		}); err != nil {
			a.t.Fatal(err)
		}
	}
}

func (a *testAPI) appendLog(ns, runID, task string, seq int, msg string) {
	a.t.Helper()
	lines, err := json.Marshal([]map[string]any{{"seq": seq, "logged_at": time.Now().UTC(), "level": "info", "message": msg}})
	if err != nil {
		a.t.Fatal(err)
	}
	if _, err := a.q.AppendTaskLogs(context.Background(), db.AppendTaskLogsParams{
		NamespaceID: a.namespaceID(ns), RunID: uuid.MustParse(runID), TaskID: task, Attempt: 1, Lines: lines,
	}); err != nil {
		a.t.Fatal(err)
	}
}

// linearSpec is the spec the Python SDK builds for testdata job "linear".
// The SDK writes the schema as "inputSchema" while the API validates
// inputs against "input_schema", so the test adds the latter to check that
// API validation errors reach the user.
func linearSpec(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile("../../testdata/jobspec/linear.json")
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	m["input_schema"] = m["inputSchema"]
	// A scheduled job's schema must accept empty inputs; these tests start
	// runs by hand, so the schedule goes.
	delete(m, "schedule")
	out, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// sdkExec stands in for the Python SDK: it records the command and prints
// the spec.
func sdkExec(spec []byte, got *[]string) func(context.Context, string, []string, io.Writer) ([]byte, error) {
	return func(_ context.Context, name string, args []string, _ io.Writer) ([]byte, error) {
		*got = append([]string{name}, args...)
		return spec, nil
	}
}

func mustCode(t *testing.T, what string, code, want int, stdout, stderr string) {
	t.Helper()
	if code != want {
		t.Fatalf("%s: code %d, want %d\nstdout: %s\nstderr: %s", what, code, want, stdout, stderr)
	}
}

func decode[T any](t *testing.T, what, s string) T {
	t.Helper()
	var v T
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		t.Fatalf("%s: decode %q: %v", what, s, err)
	}
	return v
}

const validInput = `{"url":"https://example.test/page"}`

func TestCommandsAgainstAPI(t *testing.T) {
	a := newTestAPI(t)
	admin := a.token("team-a", auth.ScopeAdmin)

	// Login reads the token from stdin and stores it; later commands use it.
	env := a.env(nil)
	env.Stdin = strings.NewReader(admin + "\n")
	code, stdout, stderr := runCLI(t, env, "login", "--api", a.srv.URL)
	mustCode(t, "login", code, 0, stdout, stderr)
	if !strings.Contains(stdout, "namespace team-a, scopes admin") || strings.Contains(stdout+stderr, admin) {
		t.Fatalf("login output %q / %q", stdout, stderr)
	}
	if c, err := loadCredentials(env); err != nil || c.Token != admin || c.APIURL != a.srv.URL {
		t.Fatalf("stored credentials = %+v, %v", c, err)
	}

	// Deploy runs the SDK and uploads the spec with the code reference.
	var sdkArgs []string
	env.Exec = sdkExec(linearSpec(t), &sdkArgs)
	code, stdout, stderr = runCLI(t, env, "deploy", "linear", "--code-ref", "registry.example/jobs:1", "--json")
	mustCode(t, "deploy", code, 0, stdout, stderr)
	dep := decode[deployView](t, "deploy", stdout)
	if dep.JobName != "linear" || dep.Version != 1 || dep.CodeRef != "registry.example/jobs:1" || dep.SpecDigest == "" {
		t.Fatalf("deploy = %+v", dep)
	}
	if strings.Join(sdkArgs, " ") != "python3 -m ajs.cli spec linear" {
		t.Fatalf("SDK command = %v", sdkArgs)
	}
	code, stdout, stderr = runCLI(t, env, "deploy", "linear", "--code-ref", "registry.example/jobs:2")
	mustCode(t, "deploy again", code, 0, stdout, stderr)
	if !strings.Contains(stdout, "Deployed linear version 2.") || !strings.Contains(stdout, "registry.example/jobs:2") {
		t.Fatalf("deploy human output %q", stdout)
	}

	// Run with inline inputs; the API validates them against the schema.
	code, stdout, stderr = runCLI(t, env, "run", "linear", "--input", validInput, "--json")
	mustCode(t, "run", code, 0, stdout, stderr)
	started := decode[runView](t, "run", stdout)
	if started.JobName != "linear" || started.JobVersion != 2 || started.Trigger != "manual" || started.Inputs["url"] != "https://example.test/page" {
		t.Fatalf("run = %+v", started)
	}
	code, stdout, stderr = runCLI(t, env, "run", "linear", "--version", "1", "--input", `{"url": 3}`)
	mustCode(t, "run with bad inputs", code, 1, stdout, stderr)
	if !strings.HasPrefix(stderr, "ajs run: ") {
		t.Fatalf("bad inputs stderr %q", stderr)
	}
	code, _, stderr = runCLI(t, env, "run", "nope", "--json")
	mustCode(t, "run unknown job", code, 1, "", stderr)
	if decode[map[string]map[string]string](t, "error", stderr)["error"]["code"] != "not_found" {
		t.Fatalf("unknown job stderr %q", stderr)
	}

	// Runs and status.
	code, stdout, stderr = runCLI(t, env, "runs", "--job", "linear", "--json")
	mustCode(t, "runs", code, 0, stdout, stderr)
	if rv := decode[runsView](t, "runs", stdout); len(rv.Runs) != 1 || rv.Runs[0].RunID != started.RunID {
		t.Fatalf("runs = %+v", rv)
	}
	code, stdout, stderr = runCLI(t, env, "runs", "--status", "succeeded")
	mustCode(t, "runs succeeded", code, 0, stdout, stderr)
	if strings.TrimSpace(stdout) != "No runs." {
		t.Fatalf("runs --status succeeded = %q", stdout)
	}
	code, stdout, stderr = runCLI(t, env, "status", started.RunID)
	mustCode(t, "status", code, 0, stdout, stderr)
	if !strings.Contains(stdout, "linear (version 2)") || !strings.Contains(stdout, started.RunID) {
		t.Fatalf("status = %q", stdout)
	}
	code, _, stderr = runCLI(t, env, "status", uuid.NewString())
	mustCode(t, "status of an unknown run", code, 1, "", stderr)

	// Logs, all and per task.
	a.appendLog("team-a", started.RunID, "fetch", 0, "fetching page")
	a.appendLog("team-a", started.RunID, "summarize", 0, "summarizing")
	code, stdout, stderr = runCLI(t, env, "logs", started.RunID)
	mustCode(t, "logs", code, 0, stdout, stderr)
	if !strings.Contains(stdout, "INFO  fetch#1 fetching page") || !strings.Contains(stdout, "summarize#1 summarizing") {
		t.Fatalf("logs = %q", stdout)
	}
	code, stdout, stderr = runCLI(t, env, "logs", started.RunID, "--task", "fetch", "--json")
	mustCode(t, "logs --task", code, 0, stdout, stderr)
	lines := strings.Split(strings.TrimSpace(stdout), "\n")
	if len(lines) != 1 || decode[logView](t, "log", lines[0]).Message != "fetching page" {
		t.Fatalf("logs --task fetch = %q", stdout)
	}

	// Explain a failed run.
	a.finish("team-a", "failed")
	code, stdout, stderr = runCLI(t, env, "explain", started.RunID)
	mustCode(t, "explain", code, 0, stdout, stderr)
	if !strings.Contains(stdout, "Task fetch failed after 2 attempt(s): timeout after 30s.") {
		t.Fatalf("explain = %q", stdout)
	}
	code, stdout, stderr = runCLI(t, env, "explain", started.RunID, "--json")
	mustCode(t, "explain --json", code, 0, stdout, stderr)
	if e := decode[explain.Explanation](t, "explain", stdout); e.Status != "failed" || len(e.FailedTasks) != 1 || e.Source != "classified" {
		t.Fatalf("explain --json = %+v", e)
	}

	// Cancel a running run.
	code, stdout, stderr = runCLI(t, env, "run", "linear", "--input", validInput, "--json")
	mustCode(t, "run to cancel", code, 0, stdout, stderr)
	toCancel := decode[runView](t, "run", stdout)
	code, stdout, stderr = runCLI(t, env, "cancel", toCancel.RunID)
	mustCode(t, "cancel", code, 0, stdout, stderr)
	if !strings.Contains(stdout, "Cancel requested for run "+toCancel.RunID) {
		t.Fatalf("cancel = %q", stdout)
	}

	// Another namespace sees none of it.
	other := a.env(map[string]string{"AJS_TOKEN": a.token("team-b", auth.ScopeAdmin)})
	code, _, stderr = runCLI(t, other, "status", started.RunID)
	mustCode(t, "status from another namespace", code, 1, "", stderr)

	// A bad token is refused with exit code 3.
	bad := a.env(map[string]string{"AJS_TOKEN": "ajs_not_a_token"})
	code, _, stderr = runCLI(t, bad, "runs")
	mustCode(t, "runs with a bad token", code, exitAuth, "", stderr)
}

func TestRunWait(t *testing.T) {
	a := newTestAPI(t)
	env := a.env(map[string]string{"AJS_TOKEN": a.token("team-a", auth.ScopeAdmin)})
	var sdkArgs []string
	env.Exec = sdkExec(linearSpec(t), &sdkArgs)
	code, stdout, stderr := runCLI(t, env, "deploy", "linear", "--code-ref", "registry.example/jobs:1")
	mustCode(t, "deploy", code, 0, stdout, stderr)

	tests := []struct {
		name     string
		finishAs string // how the run ends at the first poll; "" never
		args     []string
		wantCode int
		want     string
	}{
		{name: "succeeded", finishAs: "succeeded", wantCode: 0, want: "Status:   succeeded"},
		{name: "failed", finishAs: "failed", wantCode: 1, want: "Task fetch failed after 2 attempt(s): timeout after 30s."},
		{name: "cancelled", finishAs: "cancelled", wantCode: 1, want: "Status:   cancelled"},
		{name: "json failed", finishAs: "failed", args: []string{"--json"}, wantCode: 1, want: `"status": "failed"`},
		{name: "timeout", args: []string{"--timeout", "1h"}, wantCode: 1, want: "stopped waiting for run"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			polls := 0
			env.Sleep = func(context.Context, time.Duration) error {
				polls++
				if tt.finishAs == "" {
					return context.DeadlineExceeded
				}
				a.finish("team-a", tt.finishAs)
				return nil
			}
			args := append([]string{"run", "linear", "--input", validInput, "--wait", "--poll", "10ms"}, tt.args...)
			code, stdout, stderr := runCLI(t, env, args...)
			mustCode(t, "run --wait", code, tt.wantCode, stdout, stderr)
			if !strings.Contains(stdout+stderr, tt.want) {
				t.Fatalf("output lacks %q\nstdout: %s\nstderr: %s", tt.want, stdout, stderr)
			}
			if polls != 1 {
				t.Fatalf("polls = %d, want 1", polls)
			}
		})
	}
}

func TestLogsFollow(t *testing.T) {
	a := newTestAPI(t)
	env := a.env(map[string]string{"AJS_TOKEN": a.token("team-a", auth.ScopeAdmin)})
	var sdkArgs []string
	env.Exec = sdkExec(linearSpec(t), &sdkArgs)
	code, stdout, stderr := runCLI(t, env, "deploy", "linear", "--code-ref", "registry.example/jobs:1")
	mustCode(t, "deploy", code, 0, stdout, stderr)
	code, stdout, stderr = runCLI(t, env, "run", "linear", "--input", validInput, "--json")
	mustCode(t, "run", code, 0, stdout, stderr)
	runID := decode[runView](t, "run", stdout).RunID

	a.appendLog("team-a", runID, "fetch", 0, "line one")
	polls := 0
	env.Sleep = func(context.Context, time.Duration) error {
		polls++
		switch polls {
		case 1:
			// New lines arrive, one before the old line in API order.
			a.appendLog("team-a", runID, "fetch", 1, "line two")
			a.appendLog("team-a", runID, "a_first", 0, "earlier task")
		case 2:
			a.appendLog("team-a", runID, "fetch", 2, "last line")
			a.finish("team-a", "succeeded")
		}
		return nil
	}
	code, stdout, stderr = runCLI(t, env, "logs", runID, "--follow", "--poll", "10ms")
	mustCode(t, "logs --follow", code, 0, stdout, stderr)
	for _, want := range []string{"line one", "line two", "earlier task", "last line"} {
		if n := strings.Count(stdout, want); n != 1 {
			t.Fatalf("%q printed %d times in\n%s", want, n, stdout)
		}
	}
	if polls != 2 {
		t.Fatalf("polls = %d, want 2", polls)
	}

	// Stopping a follow (Ctrl-C) of a running run ends it quietly, after
	// printing what is there.
	code, stdout, stderr = runCLI(t, env, "run", "linear", "--input", validInput, "--json")
	mustCode(t, "second run", code, 0, stdout, stderr)
	running := decode[runView](t, "run", stdout).RunID
	a.appendLog("team-a", running, "fetch", 0, "still going")
	env.Sleep = func(context.Context, time.Duration) error { return context.Canceled }
	code, stdout, stderr = runCLI(t, env, "logs", running, "--follow")
	mustCode(t, "stopped follow", code, 0, stdout, stderr)
	if !strings.Contains(stdout, "still going") || stderr != "" {
		t.Fatalf("stopped follow: stdout %q, stderr %q", stdout, stderr)
	}
}

// TestApproveReject covers both refusals of approve and reject: a token
// without scope approve, and, with the scope, approvals not being available
// until AJS-07.
func TestApproveReject(t *testing.T) {
	a := newTestAPI(t)
	runID := uuid.NewString()
	tokensByCase := map[string]string{
		"admin":        a.token("team-a", auth.ScopeAdmin),
		"approve+read": a.token("team-a", auth.ScopeApprove, auth.ScopeRead),
		"read":         a.token("team-a", auth.ScopeRead),
		"approve only": a.token("team-a", auth.ScopeApprove),
	}
	tests := []struct {
		token        string
		cmd          []string
		wantCode     int
		wantErr      string
		wantJSONCode string
	}{
		{"admin", []string{"approve", runID, "review"}, exitFail, "approve is not available yet (AJS-07)", "not_available"},
		{"admin", []string{"reject", runID, "review", "--reason", "numbers look wrong"}, exitFail, "reject is not available yet (AJS-07)", "not_available"},
		{"approve+read", []string{"approve", runID, "review", "--comment", "ok"}, exitFail, "approve is not available yet (AJS-07)", "not_available"},
		{"approve+read", []string{"reject", runID, "review", "--reason", "no"}, exitFail, "reject is not available yet (AJS-07)", "not_available"},
		{"read", []string{"approve", runID, "review"}, exitAuth, `token lacks scope "approve"`, "permission_denied"},
		{"read", []string{"reject", runID, "review", "--reason", "no"}, exitAuth, `token lacks scope "approve"`, "permission_denied"},
		{"approve only", []string{"approve", runID, "review"}, exitAuth, `token lacks scope "read"`, "permission_denied"},
		{"approve only", []string{"reject", runID, "review", "--reason", "no"}, exitAuth, `token lacks scope "read"`, "permission_denied"},
	}
	for _, tt := range tests {
		t.Run(fmt.Sprintf("%s %s", tt.token, tt.cmd[0]), func(t *testing.T) {
			env := a.env(map[string]string{"AJS_TOKEN": tokensByCase[tt.token]})
			code, stdout, stderr := runCLI(t, env, tt.cmd...)
			mustCode(t, tt.cmd[0], code, tt.wantCode, stdout, stderr)
			if stdout != "" || !strings.Contains(stderr, tt.wantErr) {
				t.Fatalf("stdout %q, stderr %q; want error %q", stdout, stderr, tt.wantErr)
			}
			code, _, stderr = runCLI(t, env, append(tt.cmd, "--json")...)
			mustCode(t, tt.cmd[0]+" --json", code, tt.wantCode, "", stderr)
			if got := decode[map[string]map[string]string](t, "error", stderr)["error"]["code"]; got != tt.wantJSONCode {
				t.Fatalf("json error code = %q, want %q", got, tt.wantJSONCode)
			}
		})
	}
}

// TestLoginRefusesBadToken checks nothing is stored for a token the API
// does not know.
func TestLoginRefusesBadToken(t *testing.T) {
	a := newTestAPI(t)
	env := a.env(nil)
	env.Stdin = strings.NewReader("ajs_unknown\n")
	code, stdout, stderr := runCLI(t, env, "login")
	mustCode(t, "login", code, exitAuth, stdout, stderr)
	if c, err := loadCredentials(env); err != nil || c != nil {
		t.Fatalf("credentials after a refused login = %+v, %v", c, err)
	}

	// A valid token without scope read is still stored.
	env.Stdin = strings.NewReader(a.token("team-a", auth.ScopeRun) + "\n")
	code, stdout, stderr = runCLI(t, env, "login")
	mustCode(t, "login without read", code, 0, stdout, stderr)
	if !strings.Contains(stdout, "no scope read") {
		t.Fatalf("login without read: %q", stdout)
	}
	if _, err := loadCredentials(env); err != nil {
		t.Fatal(errors.Unwrap(err))
	}
}
