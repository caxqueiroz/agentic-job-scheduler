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

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1/ajsv1connect"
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
	onSignal  func(ctx context.Context, workflowID string, sig runs.ApprovalSignal) error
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

// Signal hands an approval decision to onSignal; with none set, the
// decision is ignored, as by a workflow that has not applied it yet.
func (f *fakeLauncher) Signal(ctx context.Context, workflowID string, sig runs.ApprovalSignal) error {
	f.mu.Lock()
	h := f.onSignal
	f.mu.Unlock()
	if h == nil {
		return nil
	}
	return h(ctx, workflowID, sig)
}

// SignalEvent accepts every event.
func (f *fakeLauncher) SignalEvent(context.Context, string, runs.EventSignal) error { return nil }

// setOnSignal replaces the approval signal handler.
func (f *fakeLauncher) setOnSignal(h func(context.Context, string, runs.ApprovalSignal) error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.onSignal = h
}

// testAPI is the real API on Postgres, behind an httptest server.
type testAPI struct {
	t        *testing.T
	srv      *httptest.Server
	pool     *pgxpool.Pool
	q        *db.Queries
	launcher *fakeLauncher
}

// newTestAPI starts the API; opts adjust its dependencies.
func newTestAPI(t *testing.T, opts ...func(*api.Deps)) *testAPI {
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
	deps := api.Deps{Pool: pool, Runs: svc, Logger: logger}
	for _, o := range opts {
		o(&deps)
	}
	if err := api.Register(mux, deps); err != nil {
		t.Fatalf("Register: %v", err)
	}
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	a := &testAPI{t: t, srv: srv, pool: pool, q: db.New(pool), launcher: launcher}
	launcher.onSignal = func(ctx context.Context, workflowID string, sig runs.ApprovalSignal) error {
		return a.applyDecision(ctx, strings.TrimPrefix(workflowID, "run-"), sig)
	}
	return a
}

// applyDecision records sig as the run's workflow does: the first decision
// for a waiting approval wins.
func (a *testAPI) applyDecision(ctx context.Context, runID string, sig runs.ApprovalSignal) error {
	status := runs.ApprovalApproved
	if sig.Decision == runs.DecisionReject {
		status = runs.ApprovalRejected
	}
	_, err := a.pool.Exec(ctx, `UPDATE approvals SET status = $3, decided_by_name = $4, decided_by_token_id = $5::uuid,
			decided_at = $6, comment = $7, request_id = $8
		WHERE run_id = $1 AND task_id = $2 AND status = 'waiting'`,
		runID, sig.TaskID, status, sig.DecidedBy.Name, sig.DecidedBy.TokenID, sig.SubmittedAt, sig.Comment, sig.RequestID)
	return err
}

// waitingApproval records a waiting approval step of run, as the
// orchestrator does when the run reaches the approval task.
func (a *testAPI) waitingApproval(runID, taskID string) {
	a.t.Helper()
	if _, err := a.pool.Exec(context.Background(), `INSERT INTO approvals (namespace_id, run_id, task_id, message, status, on_timeout, requested_at)
		SELECT namespace_id, id, $2, 'Publish the synthetic digest?', 'waiting', 'reject', now() FROM runs WHERE id = $1`, runID, taskID); err != nil {
		a.t.Fatal(err)
	}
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
				if _, err := a.q.UpsertTaskRun(ctx, db.UpsertTaskRunParams{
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
	// One spelling only: protojson refuses a spec that has both.
	delete(m, "inputSchema")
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

	// --late keeps only runs that went past late_after, and shows by how much.
	code, stdout, stderr = runCLI(t, env, "runs", "--late")
	mustCode(t, "runs --late before", code, 0, stdout, stderr)
	if strings.TrimSpace(stdout) != "No runs." {
		t.Fatalf("runs --late = %q, want no runs", stdout)
	}
	if _, err := a.pool.Exec(context.Background(), "UPDATE runs SET late_at = now() - interval '40 minutes' WHERE id = $1", started.RunID); err != nil {
		t.Fatalf("mark late: %v", err)
	}
	code, stdout, stderr = runCLI(t, env, "runs", "--late", "--json")
	mustCode(t, "runs --late", code, 0, stdout, stderr)
	if rv := decode[runsView](t, "runs --late", stdout); len(rv.Runs) != 1 || rv.Runs[0].RunID != started.RunID || rv.Runs[0].LateBy != "40 min" {
		t.Fatalf("runs --late = %+v", rv)
	}
	code, stdout, stderr = runCLI(t, env, "status", started.RunID)
	mustCode(t, "status late", code, 0, stdout, stderr)
	if !strings.Contains(stdout, "Late by:  40 min") {
		t.Fatalf("status of a late run = %q", stdout)
	}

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

// TestDeployPaused checks that --paused and --pause-note reach the API and
// that the deploy shows the paused schedule, also when the job was deleted
// and is deployed again.
func TestDeployPaused(t *testing.T) {
	a := newTestAPI(t)
	token := a.token("team-a", auth.ScopeAdmin)
	env := a.env(map[string]string{"AJS_TOKEN": token})
	spec := []byte(`{"name":"nightly","tasks":[{"id":"fetch"}],"schedule":{"cron":"0 2 * * *"}}`)
	var sdkArgs []string
	env.Exec = sdkExec(spec, &sdkArgs)

	code, stdout, stderr := runCLI(t, env, "deploy", "nightly", "--code-ref", "registry.example/jobs:1",
		"--paused", "--pause-note", "waiting for sign-off", "--json")
	mustCode(t, "deploy --paused", code, 0, stdout, stderr)
	dep := decode[deployView](t, "deploy --paused", stdout)
	if s := dep.Schedule; s == nil || !s.Paused || s.PauseNote != "waiting for sign-off" || s.Description == "" {
		t.Fatalf("deploy = %+v, schedule %+v", dep, dep.Schedule)
	}

	// A plain deploy keeps the pause and says so.
	code, stdout, stderr = runCLI(t, env, "deploy", "nightly", "--code-ref", "registry.example/jobs:2")
	mustCode(t, "deploy", code, 0, stdout, stderr)
	if !strings.Contains(stdout, "State:    paused") || !strings.Contains(stdout, "Next:     none while paused") {
		t.Fatalf("deploy human output %q", stdout)
	}

	// Delete the job (there is no CLI command for it), resume nothing, and
	// deploy the name again with --paused: the new job's schedule starts
	// paused, and its versions continue after the deleted job's.
	jobs := ajsv1connect.NewJobServiceClient(a.srv.Client(), a.srv.URL)
	del := connect.NewRequest(&ajsv1.DeleteJobRequest{Name: "nightly"})
	del.Header().Set("Authorization", "Bearer "+token)
	if _, err := jobs.DeleteJob(context.Background(), del); err != nil {
		t.Fatalf("DeleteJob: %v", err)
	}
	code, stdout, stderr = runCLI(t, env, "deploy", "nightly", "--code-ref", "registry.example/jobs:3",
		"--paused", "--pause-note", "redeployed", "--json")
	mustCode(t, "redeploy --paused", code, 0, stdout, stderr)
	dep = decode[deployView](t, "redeploy --paused", stdout)
	if s := dep.Schedule; dep.Version != 3 || s == nil || !s.Paused || s.PauseNote != "redeployed" {
		t.Fatalf("redeploy = %+v, schedule %+v", dep, dep.Schedule)
	}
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
// and decisions against the real API: applied decisions print who decided,
// a decision that loses (even to the same token) says who won, the
// polling branches report a submitted decision, and refusals keep their
// codes. Each case runs once for people and once with --json, each on a
// fresh run waiting on approval task "review".
func TestApproveReject(t *testing.T) {
	a := newTestAPI(t)
	admin := a.token("team-a", auth.ScopeAdmin)
	adminEnv := a.env(map[string]string{"AJS_TOKEN": admin})
	var sdkArgs []string
	adminEnv.Exec = sdkExec(linearSpec(t), &sdkArgs)
	code, stdout, stderr := runCLI(t, adminEnv, "deploy", "linear", "--code-ref", "registry.example/jobs:1")
	mustCode(t, "deploy", code, 0, stdout, stderr)
	newRun := func(t *testing.T) string {
		t.Helper()
		code, stdout, stderr := runCLI(t, adminEnv, "run", "linear", "--input", validInput, "--json")
		mustCode(t, "run", code, 0, stdout, stderr)
		id := decode[runView](t, "run", stdout).RunID
		a.waitingApproval(id, "review")
		return id
	}
	tokens := map[string]string{
		"admin":        admin,
		"approve+read": a.token("team-a", auth.ScopeApprove, auth.ScopeRead),
		"read":         a.token("team-a", auth.ScopeRead),
		"approve only": a.token("team-a", auth.ScopeApprove),
	}
	applyNow := a.launcher.onSignal
	// held keeps the last signal a test did not apply yet.
	var held runs.ApprovalSignal
	holdSignal := func(_ context.Context, _ string, sig runs.ApprovalSignal) error {
		held = sig
		return nil
	}
	var sleeps int

	tests := []struct {
		name  string
		token string
		args  func(runID string) []string
		// setup runs before the command, on the fresh run.
		setup    func(t *testing.T, runID string, env *Env)
		wantCode int
		// human: substrings of stdout+stderr without --json.
		human []string
		// view checks the --json view on stdout; nil wants no view.
		view func(t *testing.T, v decisionView)
		// errCode is the --json error code on stderr; "" wants no error.
		errCode string
	}{
		{
			name: "approve with comment", token: "admin",
			args:  func(r string) []string { return []string{"approve", r, "review", "--comment", "looks right"} },
			human: []string{"Approved task review of run", "Decided by: test (token ", "Comment:    looks right", "Request:    "},
			view: func(t *testing.T, v decisionView) {
				if v.Status != "approved" || !v.Applied || v.Decision != "approve" || v.DecidedBy != "test" ||
					v.DecidedByTokenID == "" || v.DecidedAt == "" || v.Comment != "looks right" || v.RequestID == "" || v.AppliedRequestID != "" {
					t.Fatalf("view %+v", v)
				}
			},
		},
		{
			name: "approve with approve and read", token: "approve+read",
			args:  func(r string) []string { return []string{"approve", r, "review"} },
			human: []string{"Approved task review of run", "Decided by: test (token "},
			view: func(t *testing.T, v decisionView) {
				if v.Status != "approved" || !v.Applied || v.Comment != "" {
					t.Fatalf("view %+v", v)
				}
			},
		},
		{
			name: "reject with reason", token: "approve+read",
			args:  func(r string) []string { return []string{"reject", r, "review", "--reason", "numbers look wrong"} },
			human: []string{"Rejected task review of run", "Decided by: test (token ", "Comment:    numbers look wrong"},
			view: func(t *testing.T, v decisionView) {
				if v.Status != "rejected" || !v.Applied || v.Decision != "reject" || v.Comment != "numbers look wrong" {
					t.Fatalf("view %+v", v)
				}
			},
		},
		{
			// The same token submits a competing reject that the run
			// applies first: only the request id tells them apart.
			name: "lost to a competing decision of the same token", token: "admin",
			args: func(r string) []string { return []string{"approve", r, "review"} },
			setup: func(_ *testing.T, _ string, _ *Env) {
				a.launcher.setOnSignal(func(ctx context.Context, wf string, sig runs.ApprovalSignal) error {
					other := sig
					other.RequestID, other.Decision, other.Comment = "req-competing", runs.DecisionReject, "competing"
					if err := applyNow(ctx, wf, other); err != nil {
						return err
					}
					return applyNow(ctx, wf, sig)
				})
			},
			wantCode: exitFail,
			human: []string{"was not decided by this approve: already rejected by test", "(request req-competing)",
				"approve was not applied: already rejected by test"},
			view: func(t *testing.T, v decisionView) {
				if v.Status != "rejected" || v.Applied || v.DecidedBy != "test" || v.AppliedRequestID != "req-competing" ||
					v.RequestID == "req-competing" || v.Comment != "competing" {
					t.Fatalf("view %+v", v)
				}
			},
			errCode: "decision_lost",
		},
		{
			name: "applied after a delay", token: "admin",
			args: func(r string) []string { return []string{"reject", r, "review", "--reason", "late"} },
			setup: func(t *testing.T, runID string, env *Env) {
				a.launcher.setOnSignal(holdSignal)
				env.Sleep = func(ctx context.Context, d time.Duration) error {
					sleeps++
					if d != approvalPoll {
						t.Errorf("poll interval %v", d)
					}
					if sleeps == 2 {
						return a.applyDecision(ctx, runID, held)
					}
					return nil
				}
			},
			human: []string{"Rejected task review of run", "Comment:    late"},
			view: func(t *testing.T, v decisionView) {
				if v.Status != "rejected" || !v.Applied || sleeps != 2 {
					t.Fatalf("view %+v after %d sleeps", v, sleeps)
				}
			},
		},
		{
			name: "not applied before the wait ends", token: "admin",
			args: func(r string) []string { return []string{"approve", r, "review"} },
			setup: func(_ *testing.T, _ string, env *Env) {
				a.launcher.setOnSignal(holdSignal)
				env.Sleep = func(context.Context, time.Duration) error { sleeps++; return nil }
			},
			human: []string{"Submitted approve for task review of run", "the run has not applied it yet", "run the same command again later"},
			view: func(t *testing.T, v decisionView) {
				if v.Status != "submitted" || v.Applied || v.RequestID == "" || v.DecidedBy != "" ||
					sleeps != int(approvalWait/approvalPoll) {
					t.Fatalf("view %+v after %d sleeps", v, sleeps)
				}
			},
		},
		{
			name: "stopped while waiting", token: "admin",
			args: func(r string) []string { return []string{"approve", r, "review"} },
			setup: func(_ *testing.T, _ string, env *Env) {
				a.launcher.setOnSignal(holdSignal)
				env.Sleep = func(context.Context, time.Duration) error { return context.Canceled }
			},
			human: []string{"Submitted approve for task review of run", "Outcome not known: stopped waiting"},
			view: func(t *testing.T, v decisionView) {
				if v.Status != "submitted" || v.RequestID == "" || !strings.Contains(v.Note, "stopped waiting") {
					t.Fatalf("view %+v", v)
				}
			},
		},
		{
			name: "approve without read", token: "approve only",
			args:  func(r string) []string { return []string{"approve", r, "review"} },
			human: []string{"Submitted approve for task review of run", "reading the outcome needs scope read"},
			view: func(t *testing.T, v decisionView) {
				if v.Status != "submitted" || v.RequestID == "" || v.Note != "reading the outcome needs scope read" {
					t.Fatalf("view %+v", v)
				}
			},
		},
		{
			name: "already decided names who decided", token: "approve+read",
			args: func(r string) []string { return []string{"reject", r, "review", "--reason", "too late"} },
			setup: func(t *testing.T, runID string, _ *Env) {
				code, stdout, stderr := runCLI(t, adminEnv, "approve", runID, "review")
				mustCode(t, "first approve", code, 0, stdout, stderr)
			},
			wantCode: exitFail,
			human:    []string{"is not waiting for a decision: already approved by test at "},
			errCode:  "failed_precondition",
		},
		{
			name: "unknown task", token: "admin",
			args:     func(r string) []string { return []string{"approve", r, "publish"} },
			wantCode: exitFail, human: []string{"approval task"}, errCode: "not_found",
		},
		{
			name: "unknown run", token: "admin",
			args:     func(string) []string { return []string{"approve", uuid.NewString(), "review"} },
			wantCode: exitFail, human: []string{"run"}, errCode: "not_found",
		},
		{
			name: "approve needs scope approve", token: "read",
			args:     func(r string) []string { return []string{"approve", r, "review"} },
			wantCode: exitAuth, human: []string{`token lacks scope "approve"`}, errCode: "permission_denied",
		},
		{
			name: "reject needs scope approve", token: "read",
			args:     func(r string) []string { return []string{"reject", r, "review", "--reason", "no"} },
			wantCode: exitAuth, human: []string{`token lacks scope "approve"`}, errCode: "permission_denied",
		},
	}
	for _, tt := range tests {
		for _, asJSON := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s json=%v", tt.name, asJSON), func(t *testing.T) {
				t.Cleanup(func() { a.launcher.setOnSignal(applyNow) })
				sleeps, held = 0, runs.ApprovalSignal{}
				runID := newRun(t)
				env := a.env(map[string]string{"AJS_TOKEN": tokens[tt.token]})
				if tt.setup != nil {
					tt.setup(t, runID, &env)
				}
				args := tt.args(runID)
				if asJSON {
					args = append(args, "--json")
				}
				code, stdout, stderr := runCLI(t, env, args...)
				mustCode(t, args[0], code, tt.wantCode, stdout, stderr)
				if !asJSON {
					for _, want := range tt.human {
						if !strings.Contains(stdout+stderr, want) {
							t.Fatalf("output lacks %q:\nstdout %q\nstderr %q", want, stdout, stderr)
						}
					}
					if (tt.view == nil) != (stdout == "") {
						t.Fatalf("stdout %q", stdout)
					}
					return
				}
				if tt.view != nil {
					v := decode[decisionView](t, "decision", stdout)
					if v.RunID != runID || v.TaskID != "review" {
						t.Fatalf("view %+v", v)
					}
					tt.view(t, v)
				} else if stdout != "" {
					t.Fatalf("stdout %q", stdout)
				}
				if tt.errCode == "" {
					if stderr != "" {
						t.Fatalf("stderr %q", stderr)
					}
					return
				}
				if got := decode[map[string]map[string]string](t, "error", stderr)["error"]["code"]; got != tt.errCode {
					t.Fatalf("json error code = %q, want %q", got, tt.errCode)
				}
			})
		}
	}
}

// fakeRunService accepts decisions but cannot read runs.
type fakeRunService struct {
	ajsv1connect.UnimplementedRunServiceHandler
}

func (fakeRunService) Approve(context.Context, *connect.Request[ajsv1.ApproveRequest]) (*connect.Response[ajsv1.ApproveResponse], error) {
	return connect.NewResponse(&ajsv1.ApproveResponse{RequestId: "req-synthetic-7"}), nil
}

func (fakeRunService) GetRun(context.Context, *connect.Request[ajsv1.GetRunRequest]) (*connect.Response[ajsv1.GetRunResponse], error) {
	return nil, connect.NewError(connect.CodeUnavailable, errors.New("index is down"))
}

// stallingRunService accepts decisions, then never answers GetRun until
// the caller gives up.
type stallingRunService struct {
	ajsv1connect.UnimplementedRunServiceHandler
}

func (stallingRunService) Reject(context.Context, *connect.Request[ajsv1.RejectRequest]) (*connect.Response[ajsv1.RejectResponse], error) {
	return connect.NewResponse(&ajsv1.RejectResponse{RequestId: "req-synthetic-8"}), nil
}

func (stallingRunService) GetRun(ctx context.Context, _ *connect.Request[ajsv1.GetRunRequest]) (*connect.Response[ajsv1.GetRunResponse], error) {
	<-ctx.Done()
	return nil, connect.NewError(connect.CodeCanceled, ctx.Err())
}

// TestApproveWaitBoundsStalledReads checks that approvalWait bounds the
// whole wait: a GetRun that never answers ends in submitted, not a hang.
func TestApproveWaitBoundsStalledReads(t *testing.T) {
	old := approvalWait
	approvalWait = 100 * time.Millisecond
	t.Cleanup(func() { approvalWait = old })
	mux := http.NewServeMux()
	mux.Handle(ajsv1connect.NewRunServiceHandler(stallingRunService{}))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	env := testEnv(t, map[string]string{"AJS_API_URL": srv.URL, "AJS_TOKEN": "synthetic-token"})
	env.HTTP = srv.Client()
	runID := uuid.NewString()

	for _, asJSON := range []bool{false, true} {
		args := []string{"reject", runID, "review", "--reason", "synthetic"}
		if asJSON {
			args = append(args, "--json")
		}
		start := time.Now()
		code, stdout, stderr := runCLI(t, env, args...)
		if took := time.Since(start); took > 10*time.Second {
			t.Fatalf("json=%v: took %v", asJSON, took)
		}
		mustCode(t, "reject", code, exitOK, stdout, stderr)
		if stderr != "" {
			t.Fatalf("json=%v: stderr %q", asJSON, stderr)
		}
		if !asJSON {
			if !strings.Contains(stdout, "Submitted reject for task review of run "+runID+" (request req-synthetic-8).") ||
				!strings.Contains(stdout, "the run has not applied it yet") {
				t.Fatalf("stdout %q", stdout)
			}
			continue
		}
		v := decode[decisionView](t, "decision", stdout)
		if v.Status != "submitted" || v.RequestID != "req-synthetic-8" || !strings.Contains(v.Note, "has not applied it yet") {
			t.Fatalf("view %+v", v)
		}
	}
}

// TestApproveOutcomeUnreadable checks that a failure to read the outcome
// still says the decision was submitted, with its request id.
func TestApproveOutcomeUnreadable(t *testing.T) {
	mux := http.NewServeMux()
	mux.Handle(ajsv1connect.NewRunServiceHandler(fakeRunService{}))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	env := testEnv(t, map[string]string{"AJS_API_URL": srv.URL, "AJS_TOKEN": "synthetic-token"})
	env.HTTP = srv.Client()
	runID := uuid.NewString()

	code, stdout, stderr := runCLI(t, env, "approve", runID, "review")
	mustCode(t, "approve", code, exitFail, stdout, stderr)
	if stdout != "" || !strings.Contains(stderr, "approve was submitted (request req-synthetic-7), but reading the outcome failed") ||
		!strings.Contains(stderr, "index is down") {
		t.Fatalf("stdout %q, stderr %q", stdout, stderr)
	}
	code, stdout, stderr = runCLI(t, env, "approve", runID, "review", "--json")
	mustCode(t, "approve --json", code, exitFail, stdout, stderr)
	if got := decode[map[string]map[string]string](t, "error", stderr)["error"]["code"]; got != "unavailable" {
		t.Fatalf("json error code = %q", got)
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

// TestRetry checks ajs retry against the API: a failed run is retried as a
// new manual run that points back to it, --wait follows the retry, and the
// API's refusals reach the user.
func TestRetry(t *testing.T) {
	a := newTestAPI(t)
	env := a.env(map[string]string{"AJS_TOKEN": a.token("team-a", auth.ScopeAdmin)})
	var sdkArgs []string
	env.Exec = sdkExec(linearSpec(t), &sdkArgs)
	code, stdout, stderr := runCLI(t, env, "deploy", "linear", "--code-ref", "registry.example/jobs:1")
	mustCode(t, "deploy", code, 0, stdout, stderr)

	code, stdout, stderr = runCLI(t, env, "run", "linear", "--input", validInput, "--json")
	mustCode(t, "run", code, 0, stdout, stderr)
	failed := decode[runView](t, "run", stdout).RunID
	a.finish("team-a", "failed")

	// Retry the whole run.
	code, stdout, stderr = runCLI(t, env, "retry", failed, "--json")
	mustCode(t, "retry --json", code, 0, stdout, stderr)
	retry := decode[runView](t, "retry", stdout)
	if retry.RunID == "" || retry.RunID == failed || retry.RetryOfRunID != failed || retry.RetryFromTaskID != "" {
		t.Fatalf("retry = %+v, want a new run retrying %s from the start", retry, failed)
	}
	if retry.Trigger != "manual" || retry.JobName != "linear" {
		t.Fatalf("retry trigger %q job %q, want manual and linear", retry.Trigger, retry.JobName)
	}
	code, stdout, stderr = runCLI(t, env, "status", retry.RunID)
	mustCode(t, "status of the retry", code, 0, stdout, stderr)
	if !strings.Contains(stdout, "Retry of: run "+failed) {
		t.Fatalf("status of the retry lacks its source:\n%s", stdout)
	}

	// A run still going cannot be retried; the API's reason is shown.
	code, stdout, stderr = runCLI(t, env, "retry", retry.RunID)
	mustCode(t, "retry of a running run", code, 1, stdout, stderr)
	if !strings.Contains(stderr, "only a failed or cancelled run can be retried") {
		t.Fatalf("retry of a running run: stderr %q", stderr)
	}

	// A task that is not in the job is refused.
	a.finish("team-a", "failed")
	code, _, stderr = runCLI(t, env, "retry", retry.RunID, "--from", "nope")
	if code == 0 || !strings.Contains(stderr, `from_task_id "nope" is not a task of this job version`) {
		t.Fatalf("retry --from nope: code %d, stderr %q", code, stderr)
	}

	// Human output, then --wait until the retry succeeds.
	code, stdout, stderr = runCLI(t, env, "retry", failed)
	mustCode(t, "retry", code, 0, stdout, stderr)
	if !strings.Contains(stdout, "as a retry of run "+failed) {
		t.Fatalf("retry = %q", stdout)
	}
	a.finish("team-a", "cancelled")
	env.Sleep = func(context.Context, time.Duration) error {
		a.finish("team-a", "succeeded")
		return nil
	}
	code, stdout, stderr = runCLI(t, env, "retry", failed, "--wait", "--poll", "10ms")
	mustCode(t, "retry --wait", code, 0, stdout, stderr)
	if !strings.Contains(stdout, "Status:   succeeded") || !strings.Contains(stderr, "as a retry of run "+failed) {
		t.Fatalf("retry --wait\nstdout: %s\nstderr: %s", stdout, stderr)
	}

	// Another namespace cannot see the run to retry it.
	other := a.env(map[string]string{"AJS_TOKEN": a.token("team-b", auth.ScopeAdmin)})
	code, stdout, stderr = runCLI(t, other, "retry", failed)
	mustCode(t, "retry from another namespace", code, 1, stdout, stderr)
}
