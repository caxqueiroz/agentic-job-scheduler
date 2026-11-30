package mcpserver_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/protobuf/types/known/structpb"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1/ajsv1connect"
	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/auth"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/inputschema"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/mcpserver"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/tokens"
)

// TestToolsAgainstAPI calls every tool against the real API with a test
// token holding read, run and approve.
func TestToolsAgainstAPI(t *testing.T) {
	h := newHarness(t)
	h.deploy(h.token("team-a", auth.ScopeAdmin), "digest")
	cs := h.session(h.token("team-a", auth.ScopeRead, auth.ScopeRun, auth.ScopeApprove))

	var jobs mcpserver.ListJobsOutput
	mustOK(t, call(t, cs, mcpserver.ToolListJobs, map[string]any{"page_size": 10}, &jobs), "list_jobs")
	if len(jobs.Jobs) != 1 || jobs.Jobs[0].Name != "digest" || jobs.Jobs[0].LatestVersion != 1 {
		t.Fatalf("list_jobs = %+v", jobs)
	}

	var desc mcpserver.DescribeJobOutput
	mustOK(t, call(t, cs, mcpserver.ToolDescribeJob, map[string]any{"job_name": "digest"}, &desc), "describe_job")
	if schema, _ := desc.InputSchema.(map[string]any); desc.Version != 1 || schema["required"] == nil {
		t.Fatalf("describe_job input schema = %+v", desc)
	}
	if len(desc.Tasks) != 2 || desc.Tasks[1].TaskID != "summarize" || len(desc.Tasks[1].DependsOn) != 1 || desc.Tasks[1].DependsOn[0] != "fetch" {
		t.Fatalf("describe_job tasks = %+v", desc.Tasks)
	}

	var started mcpserver.RunOutput
	mustOK(t, call(t, cs, mcpserver.ToolStartRun, map[string]any{"job_name": "digest", "inputs": map[string]any{"topic": "synthetic"}}, &started), "start_run")
	runID := started.Run.RunID
	if runID == "" || started.Run.JobName != "digest" || started.Run.Inputs["topic"] != "synthetic" {
		t.Fatalf("start_run = %+v", started)
	}
	var trigger string
	if err := h.pool.QueryRow(context.Background(), "SELECT triggered_by FROM runs WHERE id = $1", runID).Scan(&trigger); err != nil {
		t.Fatalf("read trigger: %v", err)
	}
	if trigger != "agent" {
		t.Fatalf("run started over MCP has trigger %q, want agent", trigger)
	}

	var got mcpserver.GetRunOutput
	mustOK(t, call(t, cs, mcpserver.ToolGetRun, map[string]any{"run_id": runID}, &got), "get_run")
	if got.Run.RunID != runID || got.Run.Status == "" || got.TaskRuns == nil {
		t.Fatalf("get_run = %+v", got)
	}

	var listed mcpserver.ListRunsOutput
	mustOK(t, call(t, cs, mcpserver.ToolListRuns, map[string]any{
		"job_name": "digest", "statuses": []any{"pending", "running"}, "created_after": "2000-01-01T00:00:00Z",
	}, &listed), "list_runs")
	if len(listed.Runs) != 1 || listed.Runs[0].RunID != runID {
		t.Fatalf("list_runs = %+v", listed)
	}
	mustOK(t, call(t, cs, mcpserver.ToolListRuns, map[string]any{"statuses": []any{"failed"}}, &listed), "list_runs failed")
	if len(listed.Runs) != 0 {
		t.Fatalf("list_runs failed = %+v", listed)
	}

	// A run that is not late has neither late field, and the late filter drops it.
	if got.Run.Late || got.Run.LateBy != "" {
		t.Fatalf("get_run of a run that is not late = %+v", got.Run)
	}
	mustOK(t, call(t, cs, mcpserver.ToolListRuns, map[string]any{"late": true}, &listed), "list_runs late none")
	if len(listed.Runs) != 0 {
		t.Fatalf("list_runs late = %+v, want none", listed)
	}
	if _, err := h.pool.Exec(context.Background(), "UPDATE runs SET late_at = now() - interval '40 minutes' WHERE id = $1", runID); err != nil {
		t.Fatalf("mark late: %v", err)
	}
	mustOK(t, call(t, cs, mcpserver.ToolGetRun, map[string]any{"run_id": runID}, &got), "get_run late")
	if !got.Run.Late || got.Run.LateBy != "40 min" {
		t.Fatalf("get_run of a late run: late = %v, late_by = %q", got.Run.Late, got.Run.LateBy)
	}
	mustOK(t, call(t, cs, mcpserver.ToolListRuns, map[string]any{"late": true}, &listed), "list_runs late")
	if len(listed.Runs) != 1 || listed.Runs[0].RunID != runID || !listed.Runs[0].Late {
		t.Fatalf("list_runs late = %+v", listed)
	}

	var cancelled mcpserver.RunOutput
	mustOK(t, call(t, cs, mcpserver.ToolCancelRun, map[string]any{"run_id": runID}, &cancelled), "cancel_run")
	if cancelled.Run.Status != "cancelling" && cancelled.Run.Status != "cancelled" {
		t.Fatalf("cancel_run status = %q", cancelled.Run.Status)
	}

	// explain_failure on a run that did not fail, then on a failed one.
	var ex mcpserver.ExplainFailureOutput
	mustOK(t, call(t, cs, mcpserver.ToolExplainFailure, map[string]any{"run_id": runID}, &ex), "explain_failure")
	if ex.Source != "classified" || len(ex.FailedTasks) != 0 || !contains(ex.Summary, "not") {
		t.Fatalf("explain_failure (not failed) = %+v", ex)
	}
	mustOK(t, call(t, cs, mcpserver.ToolStartRun, map[string]any{"job_name": "digest", "inputs": map[string]any{"topic": "b"}}, &started), "start_run 2")
	h.failRun("team-a", started.Run.RunID)
	mustOK(t, call(t, cs, mcpserver.ToolExplainFailure, map[string]any{"run_id": started.Run.RunID}, &ex), "explain_failure failed")
	if ex.Status != "failed" || ex.RunError != "task fetch failed" || len(ex.FailedTasks) != 1 {
		t.Fatalf("explain_failure = %+v", ex)
	}
	ft := ex.FailedTasks[0]
	if ft.TaskID != "fetch" || ft.Attempts != 2 || ft.LastError != "timeout after 30s" || len(ft.History) != 2 {
		t.Fatalf("failed task = %+v", ft)
	}
	if !contains(ex.Summary, "fetch") || !contains(ex.Summary, "2 attempt") {
		t.Fatalf("summary = %q", ex.Summary)
	}

	// get_run lists approval steps, empty for a run without any.
	if got.Approvals == nil || len(got.Approvals) != 0 {
		t.Fatalf("get_run approvals = %#v, want []", got.Approvals)
	}
}

// TestInputValidation checks that bad inputs are refused with
// invalid_argument before they reach the API.
func TestInputValidation(t *testing.T) {
	h := newHarness(t)
	h.deploy(h.token("team-a", auth.ScopeAdmin), "digest")
	cs := h.session(h.token("team-a", auth.ScopeAdmin))
	const id = "0b7e7c1e-9a49-4f7e-8a4b-3f0c6f2a9d11"

	for _, tc := range []struct {
		name string
		tool string
		args map[string]any
	}{
		{"missing job_name", mcpserver.ToolDescribeJob, map[string]any{}},
		{"blank job_name", mcpserver.ToolStartRun, map[string]any{"job_name": " "}},
		{"negative version", mcpserver.ToolDescribeJob, map[string]any{"job_name": "digest", "version": -1}},
		{"unknown field", mcpserver.ToolListJobs, map[string]any{"namespace": "team-b"}},
		{"page_size zero", mcpserver.ToolListJobs, map[string]any{"page_size": 0}},
		{"page_size too big", mcpserver.ToolListRuns, map[string]any{"page_size": 501}},
		{"unknown status", mcpserver.ToolListRuns, map[string]any{"statuses": []any{"done"}}},
		{"bad time", mcpserver.ToolListRuns, map[string]any{"created_after": "yesterday"}},
		{"bad run_id", mcpserver.ToolGetRun, map[string]any{"run_id": "run-1"}},
		{"missing run_id", mcpserver.ToolCancelRun, map[string]any{}},
		{"bad run_id explain", mcpserver.ToolExplainFailure, map[string]any{"run_id": "1"}},
		{"inputs not matching schema", mcpserver.ToolStartRun, map[string]any{"job_name": "digest", "inputs": map[string]any{"limit": 3}}},
		{"inputs not an object", mcpserver.ToolStartRun, map[string]any{"job_name": "digest", "inputs": "topic"}},
		{"logs missing task_id", mcpserver.ToolGetTaskLogs, map[string]any{"run_id": id}},
		{"logs attempt zero", mcpserver.ToolGetTaskLogs, map[string]any{"run_id": id, "task_id": "fetch", "attempt": 0}},
		{"logs limit too big", mcpserver.ToolGetTaskLogs, map[string]any{"run_id": id, "task_id": "fetch", "limit": 5000}},
		{"approve bad run_id", mcpserver.ToolApprove, map[string]any{"run_id": "x", "task_id": "review"}},
		{"approve missing task_id", mcpserver.ToolApprove, map[string]any{"run_id": id}},
		{"reject missing reason", mcpserver.ToolReject, map[string]any{"run_id": id, "task_id": "review"}},
		{"reject blank reason", mcpserver.ToolReject, map[string]any{"run_id": id, "task_id": "review", "reason": "   "}},
		{"logs limit above API page", mcpserver.ToolGetTaskLogs, map[string]any{"run_id": id, "task_id": "fetch", "limit": 501}},
		{"logs bad page_token", mcpserver.ToolGetTaskLogs, map[string]any{"run_id": id, "task_id": "fetch", "page_token": "not-a-token"}},
		{"approve comment over 4096 bytes", mcpserver.ToolApprove, map[string]any{"run_id": id, "task_id": "review", "comment": strings.Repeat("€", 2000)}},
		{"reject reason over 4096 bytes", mcpserver.ToolReject, map[string]any{"run_id": id, "task_id": "review", "reason": strings.Repeat("€", 2000)}},
		{"approve comment too long", mcpserver.ToolApprove, map[string]any{"run_id": id, "task_id": "review", "comment": strings.Repeat("a", 2001)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wantCode(t, call(t, cs, tc.tool, tc.args, nil), mcpserver.CodeInvalidArgument, tc.tool)
		})
	}
}

// TestScopeRefusals checks that each tool respects the token's scopes and
// namespace.
func TestScopeRefusals(t *testing.T) {
	h := newHarness(t)
	h.deploy(h.token("team-a", auth.ScopeAdmin), "digest")
	runner := h.session(h.token("team-a", auth.ScopeRead, auth.ScopeRun))
	var started mcpserver.RunOutput
	mustOK(t, call(t, runner, mcpserver.ToolStartRun, map[string]any{"job_name": "digest", "inputs": map[string]any{"topic": "a"}}, &started), "start_run")
	runID := started.Run.RunID

	reader := h.session(h.token("team-a", auth.ScopeRead))
	runOnly := h.session(h.token("team-a", auth.ScopeRun))
	other := h.session(h.token("team-b", auth.ScopeAdmin))
	// The run has no approval task "review": a token the API lets through
	// gets not_found, one it refuses gets permission_denied.
	approveOnly := h.session(h.token("team-a", auth.ScopeApprove))

	for _, tc := range []struct {
		name string
		cs   *mcp.ClientSession
		tool string
		args map[string]any
		want mcpserver.Code
	}{
		{"read cannot start", reader, mcpserver.ToolStartRun, map[string]any{"job_name": "digest", "inputs": map[string]any{"topic": "a"}}, mcpserver.CodePermissionDenied},
		{"read cannot cancel", reader, mcpserver.ToolCancelRun, map[string]any{"run_id": runID}, mcpserver.CodePermissionDenied},
		{"run cannot list jobs", runOnly, mcpserver.ToolListJobs, map[string]any{}, mcpserver.CodePermissionDenied},
		{"run cannot describe", runOnly, mcpserver.ToolDescribeJob, map[string]any{"job_name": "digest"}, mcpserver.CodePermissionDenied},
		{"run cannot get run", runOnly, mcpserver.ToolGetRun, map[string]any{"run_id": runID}, mcpserver.CodePermissionDenied},
		{"run cannot list runs", runOnly, mcpserver.ToolListRuns, map[string]any{}, mcpserver.CodePermissionDenied},
		{"run cannot explain", runOnly, mcpserver.ToolExplainFailure, map[string]any{"run_id": runID}, mcpserver.CodePermissionDenied},
		{"run cannot read logs", runOnly, mcpserver.ToolGetTaskLogs, map[string]any{"run_id": runID, "task_id": "fetch"}, mcpserver.CodePermissionDenied},
		{"other namespace: get run", other, mcpserver.ToolGetRun, map[string]any{"run_id": runID}, mcpserver.CodeNotFound},
		{"other namespace: cancel", other, mcpserver.ToolCancelRun, map[string]any{"run_id": runID}, mcpserver.CodeNotFound},
		{"other namespace: explain", other, mcpserver.ToolExplainFailure, map[string]any{"run_id": runID}, mcpserver.CodeNotFound},
		{"other namespace: logs", other, mcpserver.ToolGetTaskLogs, map[string]any{"run_id": runID, "task_id": "fetch"}, mcpserver.CodeNotFound},
		{"other namespace: describe", other, mcpserver.ToolDescribeJob, map[string]any{"job_name": "digest"}, mcpserver.CodeNotFound},
		{"other namespace: start", other, mcpserver.ToolStartRun, map[string]any{"job_name": "digest", "inputs": map[string]any{"topic": "a"}}, mcpserver.CodeNotFound},
		{"read cannot approve", reader, mcpserver.ToolApprove, map[string]any{"run_id": runID, "task_id": "review"}, mcpserver.CodePermissionDenied},
		{"read cannot reject", reader, mcpserver.ToolReject, map[string]any{"run_id": runID, "task_id": "review", "reason": "no"}, mcpserver.CodePermissionDenied},
		{"run cannot approve", runOnly, mcpserver.ToolApprove, map[string]any{"run_id": runID, "task_id": "review"}, mcpserver.CodePermissionDenied},
		{"run cannot reject", runOnly, mcpserver.ToolReject, map[string]any{"run_id": runID, "task_id": "review", "reason": "no"}, mcpserver.CodePermissionDenied},
		{"approve scope: approve", approveOnly, mcpserver.ToolApprove, map[string]any{"run_id": runID, "task_id": "review"}, mcpserver.CodeNotFound},
		{"approve scope: reject", approveOnly, mcpserver.ToolReject, map[string]any{"run_id": runID, "task_id": "review", "reason": "no"}, mcpserver.CodeNotFound},
		{"approve scope cannot read logs", approveOnly, mcpserver.ToolGetTaskLogs, map[string]any{"run_id": runID, "task_id": "fetch"}, mcpserver.CodePermissionDenied},
		{"other namespace: approve", other, mcpserver.ToolApprove, map[string]any{"run_id": runID, "task_id": "review"}, mcpserver.CodeNotFound},
		{"other namespace: reject", other, mcpserver.ToolReject, map[string]any{"run_id": runID, "task_id": "review", "reason": "no"}, mcpserver.CodeNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wantCode(t, call(t, tc.cs, tc.tool, tc.args, nil), tc.want, tc.tool)
		})
	}

	// Another namespace sees none of team-a's jobs or runs.
	var jobs mcpserver.ListJobsOutput
	mustOK(t, call(t, other, mcpserver.ToolListJobs, map[string]any{}, &jobs), "list_jobs other")
	var runsOut mcpserver.ListRunsOutput
	mustOK(t, call(t, other, mcpserver.ToolListRuns, map[string]any{}, &runsOut), "list_runs other")
	if len(jobs.Jobs) != 0 || len(runsOut.Runs) != 0 {
		t.Fatalf("team-b sees jobs %+v runs %+v", jobs.Jobs, runsOut.Runs)
	}
}

// TestNoToken checks that a server without a valid token refuses every
// tool.
func TestNoToken(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	tok, secret, err := tokens.Bootstrap(ctx, h.pool, "team-a", "revoked", []auth.Scope{auth.ScopeAdmin})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.q.RevokeToken(ctx, db.RevokeTokenParams{NamespaceID: tok.NamespaceID, ID: tok.ID}); err != nil {
		t.Fatal(err)
	}
	const id = "0b7e7c1e-9a49-4f7e-8a4b-3f0c6f2a9d11"
	calls := []struct {
		tool string
		args map[string]any
	}{
		{mcpserver.ToolListJobs, map[string]any{}},
		{mcpserver.ToolGetTaskLogs, map[string]any{"run_id": id, "task_id": "fetch"}},
		{mcpserver.ToolApprove, map[string]any{"run_id": id, "task_id": "review"}},
		{mcpserver.ToolReject, map[string]any{"run_id": id, "task_id": "review", "reason": "no"}},
	}
	for name, token := range map[string]string{
		"no token":      "",
		"unknown token": "ajs_AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
		"revoked token": secret,
	} {
		cs := h.session(token)
		for _, c := range calls {
			wantCode(t, call(t, cs, c.tool, c.args, nil), mcpserver.CodeUnauthenticated, name+": "+c.tool)
		}
	}
}

// TestDescribeJobInputSchemaValues checks that describe_job and the job
// resource return every input schema value as deployed, including {} and
// the boolean schemas, under either of the spec's names for it.
func TestDescribeJobInputSchemaValues(t *testing.T) {
	h := newHarness(t)
	admin := h.token("team-a", auth.ScopeAdmin)
	object := map[string]any{"type": "object", "required": []any{"topic"}}
	cases := []struct {
		job    string
		key    string
		schema any
		want   string
	}{
		{"empty-object", inputschema.SpecKey, map[string]any{}, `{}`},
		{"bool-true", inputschema.SpecKey, true, `true`},
		{"bool-false", inputschema.SpecKey, false, `false`},
		{"camel-key", inputschema.SpecKey, object, `{"required":["topic"],"type":"object"}`},
		{"proto-key", inputschema.SpecKeyProto, object, `{"required":["topic"],"type":"object"}`},
	}
	for _, tc := range cases {
		h.deploySchemaKey(admin, tc.job, tc.key, tc.schema)
	}
	h.deploySchema(admin, "no-schema", nil)
	cs := h.session(h.token("team-a", auth.ScopeRead))
	ctx := context.Background()
	for _, tc := range cases {
		t.Run(tc.job, func(t *testing.T) {
			var out map[string]json.RawMessage
			mustOK(t, call(t, cs, mcpserver.ToolDescribeJob, map[string]any{"job_name": tc.job}, &out), "describe_job")
			if got := string(out["input_schema"]); got != tc.want {
				t.Fatalf("describe_job input_schema = %q, want %s", got, tc.want)
			}
			res, err := cs.ReadResource(ctx, &mcp.ReadResourceParams{URI: "ajs://jobs/" + tc.job})
			if err != nil {
				t.Fatalf("read resource: %v", err)
			}
			var doc map[string]json.RawMessage
			if err := json.Unmarshal([]byte(res.Contents[0].Text), &doc); err != nil {
				t.Fatal(err)
			}
			if got := string(doc["input_schema"]); got != tc.want {
				t.Fatalf("resource input_schema = %q, want %s", got, tc.want)
			}
		})
	}
	var out map[string]json.RawMessage
	mustOK(t, call(t, cs, mcpserver.ToolDescribeJob, map[string]any{"job_name": "no-schema"}, &out), "describe_job no-schema")
	if _, ok := out["input_schema"]; ok {
		t.Fatalf("job without an input schema: input_schema = %s", out["input_schema"])
	}
}

// TestRetryRun checks retry_run: a failed run is retried as a new run that
// points back to it, started by an agent; a run that has not failed or been
// cancelled is refused; scopes and namespaces apply.
func TestRetryRun(t *testing.T) {
	h := newHarness(t)
	h.deploy(h.token("team-a", auth.ScopeAdmin), "digest")
	cs := h.session(h.token("team-a", auth.ScopeRead, auth.ScopeRun))

	var failed mcpserver.RunOutput
	mustOK(t, call(t, cs, mcpserver.ToolStartRun, map[string]any{"job_name": "digest", "inputs": map[string]any{"topic": "a"}}, &failed), "start_run")
	h.failRun("team-a", failed.Run.RunID)

	var retried mcpserver.RunOutput
	mustOK(t, call(t, cs, mcpserver.ToolRetryRun, map[string]any{"run_id": failed.Run.RunID}, &retried), "retry_run")
	if retried.Run.RunID == "" || retried.Run.RunID == failed.Run.RunID {
		t.Fatalf("retry_run returned run %q, want a new run", retried.Run.RunID)
	}
	if retried.Run.RetryOfRunID != failed.Run.RunID || retried.Run.RetryFromTaskID != "" {
		t.Fatalf("retry_run = %+v, want a retry of %s from the start", retried.Run, failed.Run.RunID)
	}
	if retried.Run.JobName != "digest" || retried.Run.Trigger != "agent" {
		t.Fatalf("retry_run job %q trigger %q, want digest and agent", retried.Run.JobName, retried.Run.Trigger)
	}

	// get_run shows where a retry came from.
	var got mcpserver.GetRunOutput
	mustOK(t, call(t, cs, mcpserver.ToolGetRun, map[string]any{"run_id": retried.Run.RunID}, &got), "get_run retry")
	if got.Run.RetryOfRunID != failed.Run.RunID {
		t.Fatalf("get_run retry_of_run_id = %q, want %s", got.Run.RetryOfRunID, failed.Run.RunID)
	}

	// The retry is still running, so it cannot be retried.
	wantCode(t, call(t, cs, mcpserver.ToolRetryRun, map[string]any{"run_id": retried.Run.RunID}, nil),
		mcpserver.CodeFailedPrecondition, "retry_run of a running run")

	// from_task_id reaches the API: on a job it can read, a task that is not
	// in the job is refused with the API's reason.
	h.deployLinear(h.token("team-a", auth.ScopeAdmin), "linear")
	var linear mcpserver.RunOutput
	mustOK(t, call(t, cs, mcpserver.ToolStartRun, map[string]any{"job_name": "linear", "inputs": map[string]any{"url": "https://example.test/page"}}, &linear), "start_run linear")
	h.failRun("team-a", linear.Run.RunID)
	te := call(t, cs, mcpserver.ToolRetryRun, map[string]any{"run_id": linear.Run.RunID, "from_task_id": "nope"}, nil)
	wantCode(t, te, mcpserver.CodeInvalidArgument, "retry_run from an unknown task")
	if !contains(te.Error(), `from_task_id "nope" is not a task of this job version`) {
		t.Fatalf("retry_run from an unknown task: %v", te)
	}

	reader := h.session(h.token("team-a", auth.ScopeRead))
	other := h.session(h.token("team-b", auth.ScopeAdmin))
	wantCode(t, call(t, reader, mcpserver.ToolRetryRun, map[string]any{"run_id": failed.Run.RunID}, nil),
		mcpserver.CodePermissionDenied, "read cannot retry")
	wantCode(t, call(t, other, mcpserver.ToolRetryRun, map[string]any{"run_id": failed.Run.RunID}, nil),
		mcpserver.CodeNotFound, "other namespace: retry")

	for _, tc := range []struct {
		name string
		args map[string]any
	}{
		{"missing run_id", map[string]any{}},
		{"bad run_id", map[string]any{"run_id": "run-1"}},
		{"blank from_task_id", map[string]any{"run_id": failed.Run.RunID, "from_task_id": ""}},
		{"from_task_id with a leading space", map[string]any{"run_id": failed.Run.RunID, "from_task_id": " fetch"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wantCode(t, call(t, cs, mcpserver.ToolRetryRun, tc.args, nil), mcpserver.CodeInvalidArgument, "retry_run "+tc.name)
		})
	}
}

func TestDescribeJobSchedule(t *testing.T) {
	h := newHarness(t)
	admin := h.token("team-a", auth.ScopeAdmin)
	ctx := context.Background()
	cals := ajsv1connect.NewCalendarServiceClient(h.api.Client(), h.api.URL, connect.WithInterceptors(bearer(admin)))
	if _, err := cals.CreateCalendar(ctx, connect.NewRequest(&ajsv1.CreateCalendarRequest{Name: "br"})); err != nil {
		t.Fatal(err)
	}
	spec, err := structpb.NewStruct(map[string]any{
		"tasks":    []any{map[string]any{"id": "fetch"}},
		"schedule": map[string]any{"timezone": "America/Sao_Paulo", "calendar": "br", "businessDay": map[string]any{"n": 1, "at": "10:00"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	jobs := ajsv1connect.NewJobServiceClient(h.api.Client(), h.api.URL, connect.WithInterceptors(bearer(admin)))
	if _, err := jobs.DeployJobVersion(ctx, connect.NewRequest(&ajsv1.DeployJobVersionRequest{JobName: "reports", Spec: spec, CodeRef: "registry.example/jobs:1"})); err != nil {
		t.Fatal(err)
	}
	h.deploySchema(admin, "manual", nil)

	cs := h.session(h.token("team-a", auth.ScopeRead))
	var out struct {
		Schedule *struct {
			Description     string   `json:"description"`
			NextRunTimes    []string `json:"next_run_times"`
			CoverageWarning string   `json:"coverage_warning"`
		} `json:"schedule"`
	}
	mustOK(t, call(t, cs, mcpserver.ToolDescribeJob, map[string]any{"job_name": "reports"}, &out), "describe_job")
	if out.Schedule == nil || out.Schedule.Description != "1st business day of the month at 10:00 (America/Sao_Paulo, calendar br)" ||
		out.Schedule.CoverageWarning != "calendar br has no holidays entered; runs ignore holidays" {
		t.Fatalf("describe_job schedule = %+v", out.Schedule)
	}
	var raw map[string]json.RawMessage
	mustOK(t, call(t, cs, mcpserver.ToolDescribeJob, map[string]any{"job_name": "manual"}, &raw), "describe_job")
	if _, ok := raw["schedule"]; ok {
		t.Fatalf("a job without a schedule has a schedule: %s", raw["schedule"])
	}
}
