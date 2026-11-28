package api_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/auth"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/runs"
)

func TestDeployAndReadJobs(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	c := h.clients(h.token("team-a", auth.ScopeAdmin))

	v1 := h.deploy(c, "summarise")
	v2 := h.deploy(c, "summarise")
	h.deploy(c, "classify")
	if v1.GetVersion() != 1 || v2.GetVersion() != 2 {
		t.Fatalf("versions = %d, %d, want 1, 2", v1.GetVersion(), v2.GetVersion())
	}
	if v1.GetSpecDigest() == "" || v1.GetSpec().GetFields()["tasks"] == nil {
		t.Fatalf("version lacks spec or digest: %v", v1)
	}

	job, err := c.jobs.GetJob(ctx, connect.NewRequest(&ajsv1.GetJobRequest{Name: "summarise"}))
	if err != nil || job.Msg.GetJob().GetLatestVersion() != 2 {
		t.Fatalf("GetJob = %v, %v; want latest 2", job, err)
	}

	// List jobs one per page.
	var names []string
	token := ""
	for {
		resp, err := c.jobs.ListJobs(ctx, connect.NewRequest(&ajsv1.ListJobsRequest{PageSize: 1, PageToken: token}))
		if err != nil {
			t.Fatalf("ListJobs: %v", err)
		}
		for _, j := range resp.Msg.GetJobs() {
			names = append(names, j.GetName())
		}
		if token = resp.Msg.GetNextPageToken(); token == "" {
			break
		}
	}
	if strings.Join(names, ",") != "classify,summarise" {
		t.Fatalf("jobs = %v", names)
	}

	vers, err := c.jobs.ListJobVersions(ctx, connect.NewRequest(&ajsv1.ListJobVersionsRequest{JobName: "summarise", PageSize: 1}))
	if err != nil || len(vers.Msg.GetVersions()) != 1 || vers.Msg.GetVersions()[0].GetVersion() != 2 || vers.Msg.GetNextPageToken() == "" {
		t.Fatalf("ListJobVersions page 1 = %v, %v", vers, err)
	}
	vers, err = c.jobs.ListJobVersions(ctx, connect.NewRequest(&ajsv1.ListJobVersionsRequest{
		JobName: "summarise", PageSize: 1, PageToken: vers.Msg.GetNextPageToken(),
	}))
	if err != nil || len(vers.Msg.GetVersions()) != 1 || vers.Msg.GetVersions()[0].GetVersion() != 1 || vers.Msg.GetNextPageToken() != "" {
		t.Fatalf("ListJobVersions page 2 = %v, %v", vers, err)
	}

	for _, tt := range []struct {
		version, want int32
	}{{0, 2}, {1, 1}, {2, 2}} {
		got, err := c.jobs.GetJobVersion(ctx, connect.NewRequest(&ajsv1.GetJobVersionRequest{JobName: "summarise", Version: tt.version}))
		if err != nil || got.Msg.GetVersion().GetVersion() != tt.want {
			t.Fatalf("GetJobVersion(%d) = %v, %v; want %d", tt.version, got, err, tt.want)
		}
	}
	_, err = c.jobs.GetJobVersion(ctx, connect.NewRequest(&ajsv1.GetJobVersionRequest{JobName: "summarise", Version: 3}))
	wantCode(t, err, connect.CodeNotFound)
	_, err = c.jobs.GetJob(ctx, connect.NewRequest(&ajsv1.GetJobRequest{Name: "missing"}))
	wantCode(t, err, connect.CodeNotFound)
	_, err = c.jobs.ListJobs(ctx, connect.NewRequest(&ajsv1.ListJobsRequest{PageToken: "%%%"}))
	wantCode(t, err, connect.CodeInvalidArgument)
}

func TestDeployValidation(t *testing.T) {
	h := newHarness(t)
	c := h.clients(h.token("team-a", auth.ScopeAdmin))

	var hits atomic.Int64
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte(`{"type":"string"}`))
	}))
	t.Cleanup(remote.Close)

	tests := []struct {
		name string
		req  *ajsv1.DeployJobVersionRequest
	}{
		{"bad name", &ajsv1.DeployJobVersionRequest{JobName: "../etc", Spec: spec(t), CodeRef: "img"}},
		{"empty name", &ajsv1.DeployJobVersionRequest{JobName: "", Spec: spec(t), CodeRef: "img"}},
		{"no code ref", &ajsv1.DeployJobVersionRequest{JobName: "j", Spec: spec(t)}},
		{"no spec", &ajsv1.DeployJobVersionRequest{JobName: "j", CodeRef: "img"}},
		{"invalid schema", &ajsv1.DeployJobVersionRequest{JobName: "j", CodeRef: "img",
			Spec: mustStruct(t, map[string]any{"input_schema": map[string]any{"type": 12.0}})}},
		{"remote ref", &ajsv1.DeployJobVersionRequest{JobName: "j", CodeRef: "img",
			Spec: mustStruct(t, map[string]any{"input_schema": map[string]any{"$ref": remote.URL + "/s.json"}})}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := c.jobs.DeployJobVersion(context.Background(), connect.NewRequest(tt.req))
			wantCode(t, err, connect.CodeInvalidArgument)
		})
	}
	if hits.Load() != 0 {
		t.Fatalf("remote schema server got %d requests, want 0", hits.Load())
	}
	var jobs int
	if err := h.pool.QueryRow(context.Background(), "SELECT count(*) FROM jobs").Scan(&jobs); err != nil || jobs != 0 {
		t.Fatalf("jobs created by invalid deploys = %d (%v), want 0", jobs, err)
	}
}

func TestDeployLateAfter(t *testing.T) {
	h := newHarness(t)
	c := h.clients(h.token("team-a", auth.ScopeAdmin))
	for _, tt := range []struct {
		name string
		late string
		run  string
		want string
	}{
		{"zero", "0s", "", "spec: late_after must be positive"},
		{"not shorter", "10800s", "7200s", "spec: late_after (3h) must be shorter than run_timeout (2h)"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			doc := map[string]any{"lateAfter": tt.late}
			if tt.run != "" {
				doc["runTimeout"] = tt.run
			}
			_, err := c.jobs.DeployJobVersion(context.Background(), connect.NewRequest(&ajsv1.DeployJobVersionRequest{
				JobName: "j", CodeRef: "img", Spec: mustStruct(t, doc)}))
			wantCode(t, err, connect.CodeInvalidArgument)
			if !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want it to contain %q", err, tt.want)
			}
		})
	}
}

// TestConcurrentDeploys: parallel deploys of one job get distinct,
// consecutive versions and latest_version matches the highest.
func TestConcurrentDeploys(t *testing.T) {
	h := newHarness(t)
	c := h.clients(h.token("team-a", auth.ScopeAdmin))
	const n = 20

	var wg sync.WaitGroup
	got := make([]*ajsv1.JobVersion, n)
	errs := make([]error, n)
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp, err := c.jobs.DeployJobVersion(context.Background(), connect.NewRequest(&ajsv1.DeployJobVersionRequest{
				JobName: "busy", CodeRef: "img", Spec: mustStruct(t, map[string]any{"caller": float64(i)}),
			}))
			errs[i] = err
			if err == nil {
				got[i] = resp.Msg.GetVersion()
			}
		}()
	}
	wg.Wait()

	seen := map[int32]int{}
	for i := range n {
		if errs[i] != nil {
			t.Fatalf("deploy %d: %v", i, errs[i])
		}
		seen[got[i].GetVersion()] = i
	}
	for v := int32(1); v <= n; v++ {
		caller, ok := seen[v]
		if !ok {
			t.Fatalf("version %d missing; got %v", v, seen)
		}
		stored, err := c.jobs.GetJobVersion(context.Background(), connect.NewRequest(&ajsv1.GetJobVersionRequest{JobName: "busy", Version: v}))
		if err != nil {
			t.Fatalf("GetJobVersion(%d): %v", v, err)
		}
		if int(stored.Msg.GetVersion().GetSpec().GetFields()["caller"].GetNumberValue()) != caller {
			t.Fatalf("version %d holds another caller's spec", v)
		}
	}
	job, err := c.jobs.GetJob(context.Background(), connect.NewRequest(&ajsv1.GetJobRequest{Name: "busy"}))
	if err != nil || job.Msg.GetJob().GetLatestVersion() != n {
		t.Fatalf("latest_version = %v (%v), want %d", job.Msg.GetJob().GetLatestVersion(), err, n)
	}
}

func TestStartRun(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	admin := h.clients(h.token("team-a", auth.ScopeAdmin))
	runner := h.clients(h.token("team-a", auth.ScopeRun, auth.ScopeRead))
	h.deploy(admin, "summarise")
	h.deploy(admin, "summarise")

	run := h.start(runner, "summarise", map[string]any{"topic": "llamas", "limit": 3.0})
	if run.GetStatus() != ajsv1.RunStatus_RUN_STATUS_RUNNING || run.GetJobVersion() != 2 || run.GetWorkflowId() != "run-"+run.GetId() {
		t.Fatalf("run = %v", run)
	}
	if run.GetInputs().GetFields()["topic"].GetStringValue() != "llamas" {
		t.Fatalf("inputs not stored: %v", run.GetInputs())
	}
	if !h.launcher.workflows[run.GetWorkflowId()] {
		t.Fatal("workflow not started in Temporal")
	}

	pinned, err := runner.runs.StartRun(ctx, connect.NewRequest(&ajsv1.StartRunRequest{
		JobName: "summarise", Version: 1, Inputs: mustStruct(t, map[string]any{"topic": "x"}),
	}))
	if err != nil || pinned.Msg.GetRun().GetJobVersion() != 1 {
		t.Fatalf("pinned run = %v, %v", pinned, err)
	}

	for name, tt := range map[string]struct {
		req  *ajsv1.StartRunRequest
		code connect.Code
	}{
		"missing required input": {&ajsv1.StartRunRequest{JobName: "summarise", Inputs: mustStruct(t, map[string]any{})}, connect.CodeInvalidArgument},
		"no inputs":              {&ajsv1.StartRunRequest{JobName: "summarise"}, connect.CodeInvalidArgument},
		"wrong type":             {&ajsv1.StartRunRequest{JobName: "summarise", Inputs: mustStruct(t, map[string]any{"topic": 1.0})}, connect.CodeInvalidArgument},
		"unknown job":            {&ajsv1.StartRunRequest{JobName: "nope", Inputs: mustStruct(t, map[string]any{"topic": "x"})}, connect.CodeNotFound},
		"unknown version":        {&ajsv1.StartRunRequest{JobName: "summarise", Version: 9, Inputs: mustStruct(t, map[string]any{"topic": "x"})}, connect.CodeNotFound},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := runner.runs.StartRun(ctx, connect.NewRequest(tt.req))
			wantCode(t, err, tt.code)
		})
	}
	var count int
	if err := h.pool.QueryRow(ctx, "SELECT count(*) FROM runs").Scan(&count); err != nil || count != 2 {
		t.Fatalf("runs stored = %d (%v), want 2 (rejected requests store nothing)", count, err)
	}
}

func TestStartRunRejectedByTemporal(t *testing.T) {
	h := newHarness(t)
	admin := h.clients(h.token("team-a", auth.ScopeAdmin))
	h.deploy(admin, "summarise")
	h.launcher.startErr = runs.ErrRejected
	_, err := admin.runs.StartRun(context.Background(), connect.NewRequest(&ajsv1.StartRunRequest{
		JobName: "summarise", Inputs: mustStruct(t, map[string]any{"topic": "x"}),
	}))
	wantCode(t, err, connect.CodeFailedPrecondition)
	list, err := admin.runs.ListRuns(context.Background(), connect.NewRequest(&ajsv1.ListRunsRequest{}))
	if err != nil || len(list.Msg.GetRuns()) != 1 || list.Msg.GetRuns()[0].GetStatus() != ajsv1.RunStatus_RUN_STATUS_FAILED {
		t.Fatalf("runs = %v, %v; want one failed run", list, err)
	}
}

func TestListRunsFilters(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	c := h.clients(h.token("team-a", auth.ScopeAdmin))
	h.deploy(c, "a")
	h.deploy(c, "b")
	var aRuns, bRuns []*ajsv1.Run
	for range 3 {
		aRuns = append(aRuns, h.start(c, "a", map[string]any{"topic": "x"}))
	}
	for range 2 {
		bRuns = append(bRuns, h.start(c, "b", map[string]any{"topic": "x"}))
	}
	// The orchestrator finished one run of a.
	if _, err := h.pool.Exec(ctx, "UPDATE runs SET status = 'succeeded' WHERE id = $1", aRuns[0].GetId()); err != nil {
		t.Fatal(err)
	}
	// Move one run of b into the past.
	past := time.Now().Add(-48 * time.Hour)
	if _, err := h.pool.Exec(ctx, "UPDATE runs SET created_at = $1 WHERE id = $2", past, bRuns[0].GetId()); err != nil {
		t.Fatal(err)
	}

	ids := func(req *ajsv1.ListRunsRequest) []string {
		t.Helper()
		var out []string
		for {
			resp, err := c.runs.ListRuns(ctx, connect.NewRequest(req))
			if err != nil {
				t.Fatalf("ListRuns: %v", err)
			}
			for _, r := range resp.Msg.GetRuns() {
				out = append(out, r.GetId())
			}
			if resp.Msg.GetNextPageToken() == "" {
				return out
			}
			req.PageToken = resp.Msg.GetNextPageToken()
		}
	}

	tests := []struct {
		name string
		req  *ajsv1.ListRunsRequest
		want int
	}{
		{"all", &ajsv1.ListRunsRequest{}, 5},
		{"all, paged by 2", &ajsv1.ListRunsRequest{PageSize: 2}, 5},
		{"job a", &ajsv1.ListRunsRequest{JobName: "a"}, 3},
		{"job b", &ajsv1.ListRunsRequest{JobName: "b"}, 2},
		{"succeeded", &ajsv1.ListRunsRequest{Statuses: []ajsv1.RunStatus{ajsv1.RunStatus_RUN_STATUS_SUCCEEDED}}, 1},
		{"running or succeeded", &ajsv1.ListRunsRequest{Statuses: []ajsv1.RunStatus{
			ajsv1.RunStatus_RUN_STATUS_RUNNING, ajsv1.RunStatus_RUN_STATUS_SUCCEEDED}}, 5},
		{"job a running", &ajsv1.ListRunsRequest{JobName: "a", Statuses: []ajsv1.RunStatus{ajsv1.RunStatus_RUN_STATUS_RUNNING}}, 2},
		{"created in the last day", &ajsv1.ListRunsRequest{CreatedAfter: timestamppb.New(time.Now().Add(-24 * time.Hour))}, 4},
		{"created before a day ago", &ajsv1.ListRunsRequest{CreatedBefore: timestamppb.New(time.Now().Add(-24 * time.Hour))}, 1},
		{"created in the future", &ajsv1.ListRunsRequest{CreatedAfter: timestamppb.New(time.Now().Add(time.Hour))}, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ids(tt.req)
			if len(got) != tt.want {
				t.Fatalf("got %d runs, want %d", len(got), tt.want)
			}
			seen := map[string]bool{}
			for _, id := range got {
				if seen[id] {
					t.Fatalf("run %s listed twice", id)
				}
				seen[id] = true
			}
		})
	}

	_, err := c.runs.ListRuns(ctx, connect.NewRequest(&ajsv1.ListRunsRequest{JobName: "missing"}))
	wantCode(t, err, connect.CodeNotFound)
	_, err = c.runs.ListRuns(ctx, connect.NewRequest(&ajsv1.ListRunsRequest{Statuses: []ajsv1.RunStatus{ajsv1.RunStatus_RUN_STATUS_UNSPECIFIED}}))
	wantCode(t, err, connect.CodeInvalidArgument)
	_, err = c.runs.ListRuns(ctx, connect.NewRequest(&ajsv1.ListRunsRequest{PageSize: -1}))
	wantCode(t, err, connect.CodeInvalidArgument)
}

func TestGetRunWithTasks(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	c := h.clients(h.token("team-a", auth.ScopeAdmin))
	h.deploy(c, "a")
	run := h.start(c, "a", map[string]any{"topic": "x"})

	// The orchestrator records task attempts.
	for _, row := range []struct {
		task    string
		attempt int
		status  string
		err     string
	}{{"fetch", 1, "failed", "rate limited"}, {"fetch", 2, "succeeded", ""}, {"summarise", 1, "running", ""}} {
		if _, err := h.pool.Exec(ctx, `INSERT INTO task_runs (namespace_id, run_id, task_id, attempt, status, error)
			SELECT namespace_id, id, $2, $3, $4, NULLIF($5, '') FROM runs WHERE id = $1`,
			run.GetId(), row.task, row.attempt, row.status, row.err); err != nil {
			t.Fatal(err)
		}
	}
	resp, err := c.runs.GetRun(ctx, connect.NewRequest(&ajsv1.GetRunRequest{RunId: run.GetId()}))
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	tasks := resp.Msg.GetTaskRuns()
	if len(tasks) != 3 || tasks[0].GetError() != "rate limited" || tasks[1].GetStatus() != ajsv1.TaskRunStatus_TASK_RUN_STATUS_SUCCEEDED {
		t.Fatalf("task runs = %v", tasks)
	}
	if resp.Msg.GetRun().GetId() != run.GetId() {
		t.Fatalf("run = %v", resp.Msg.GetRun())
	}
	_, err = c.runs.GetRun(ctx, connect.NewRequest(&ajsv1.GetRunRequest{RunId: "not-a-uuid"}))
	wantCode(t, err, connect.CodeInvalidArgument)
	_, err = c.runs.GetRun(ctx, connect.NewRequest(&ajsv1.GetRunRequest{RunId: uuid.NewString()}))
	wantCode(t, err, connect.CodeNotFound)
}

func TestCancelRun(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	c := h.clients(h.token("team-a", auth.ScopeAdmin))
	h.deploy(c, "a")
	run := h.start(c, "a", map[string]any{"topic": "x"})

	resp, err := c.runs.CancelRun(ctx, connect.NewRequest(&ajsv1.CancelRunRequest{RunId: run.GetId()}))
	if err != nil {
		t.Fatalf("CancelRun: %v", err)
	}
	if resp.Msg.GetRun().GetStatus() != ajsv1.RunStatus_RUN_STATUS_CANCELLING || resp.Msg.GetRun().GetCancelRequestedAt() == nil {
		t.Fatalf("run = %v", resp.Msg.GetRun())
	}
	if len(h.launcher.cancels) != 1 || h.launcher.cancels[0] != run.GetWorkflowId() {
		t.Fatalf("cancels = %v", h.launcher.cancels)
	}
	// Cancelling again is allowed while the cancel is not confirmed.
	if _, err := c.runs.CancelRun(ctx, connect.NewRequest(&ajsv1.CancelRunRequest{RunId: run.GetId()})); err != nil {
		t.Fatalf("second CancelRun: %v", err)
	}

	// A finished run cannot be cancelled and keeps its status.
	done := h.start(c, "a", map[string]any{"topic": "x"})
	if _, err := h.pool.Exec(ctx, "UPDATE runs SET status = 'succeeded' WHERE id = $1", done.GetId()); err != nil {
		t.Fatal(err)
	}
	_, err = c.runs.CancelRun(ctx, connect.NewRequest(&ajsv1.CancelRunRequest{RunId: done.GetId()}))
	wantCode(t, err, connect.CodeFailedPrecondition)
	got, err := c.runs.GetRun(ctx, connect.NewRequest(&ajsv1.GetRunRequest{RunId: done.GetId()}))
	if err != nil || got.Msg.GetRun().GetStatus() != ajsv1.RunStatus_RUN_STATUS_SUCCEEDED {
		t.Fatalf("finished run = %v, %v", got, err)
	}

	_, err = c.runs.CancelRun(ctx, connect.NewRequest(&ajsv1.CancelRunRequest{RunId: uuid.NewString()}))
	wantCode(t, err, connect.CodeNotFound)
	_, err = c.runs.CancelRun(ctx, connect.NewRequest(&ajsv1.CancelRunRequest{RunId: "x"}))
	wantCode(t, err, connect.CodeInvalidArgument)
}

func TestTokenService(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	admin := h.clients(h.token("team-a", auth.ScopeAdmin))

	created, err := admin.tokens.CreateToken(ctx, connect.NewRequest(&ajsv1.CreateTokenRequest{
		Name: "ci", Scopes: []ajsv1.Scope{ajsv1.Scope_SCOPE_RUN, ajsv1.Scope_SCOPE_READ, ajsv1.Scope_SCOPE_READ},
	}))
	if err != nil {
		t.Fatalf("CreateToken: %v", err)
	}
	if created.Msg.GetNamespace() != "team-a" || !strings.HasPrefix(created.Msg.GetSecret(), auth.TokenPrefix) {
		t.Fatalf("created = namespace %q", created.Msg.GetNamespace())
	}
	if got := created.Msg.GetToken().GetScopes(); len(got) != 2 || got[0] != ajsv1.Scope_SCOPE_READ || got[1] != ajsv1.Scope_SCOPE_RUN {
		t.Fatalf("scopes = %v, want [read run]", got)
	}

	// The secret is stored only as a hash.
	var stored int
	if err := h.pool.QueryRow(ctx, "SELECT count(*) FROM api_tokens WHERE token_hash = $1", auth.HashToken(created.Msg.GetSecret())).Scan(&stored); err != nil || stored != 1 {
		t.Fatalf("token by hash = %d (%v), want 1", stored, err)
	}

	ci := h.clients(created.Msg.GetSecret())
	if _, err := ci.jobs.ListJobs(ctx, connect.NewRequest(&ajsv1.ListJobsRequest{})); err != nil {
		t.Fatalf("new token cannot read: %v", err)
	}
	_, err = ci.tokens.ListTokens(ctx, connect.NewRequest(&ajsv1.ListTokensRequest{}))
	wantCode(t, err, connect.CodePermissionDenied)

	list, err := admin.tokens.ListTokens(ctx, connect.NewRequest(&ajsv1.ListTokensRequest{PageSize: 1}))
	if err != nil || len(list.Msg.GetTokens()) != 1 || list.Msg.GetNextPageToken() == "" {
		t.Fatalf("ListTokens page 1 = %v, %v", list, err)
	}
	if list.Msg.GetTokens()[0].GetLastUsedAt() == nil {
		t.Fatal("last_used_at not recorded for a used token")
	}

	if _, err := admin.tokens.RevokeToken(ctx, connect.NewRequest(&ajsv1.RevokeTokenRequest{Id: created.Msg.GetToken().GetId()})); err != nil {
		t.Fatalf("RevokeToken: %v", err)
	}
	_, err = ci.jobs.ListJobs(ctx, connect.NewRequest(&ajsv1.ListJobsRequest{}))
	wantCode(t, err, connect.CodeUnauthenticated)

	for name, req := range map[string]*ajsv1.CreateTokenRequest{
		"no name":           {Scopes: []ajsv1.Scope{ajsv1.Scope_SCOPE_READ}},
		"no scopes":         {Name: "x"},
		"unspecified scope": {Name: "x", Scopes: []ajsv1.Scope{ajsv1.Scope_SCOPE_UNSPECIFIED}},
		"unknown scope":     {Name: "x", Scopes: []ajsv1.Scope{ajsv1.Scope(99)}},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := admin.tokens.CreateToken(ctx, connect.NewRequest(req))
			wantCode(t, err, connect.CodeInvalidArgument)
		})
	}
}

// TestNamespaceIsolation: a token can never read or change another
// namespace's jobs, versions, runs or tokens.
func TestNamespaceIsolation(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	a := h.clients(h.token("team-a", auth.ScopeAdmin))
	b := h.clients(h.token("team-b", auth.ScopeAdmin))

	h.deploy(b, "secret-job")
	h.deploy(b, "shared")
	h.deploy(b, "shared")
	h.deploy(a, "shared")
	bRun := h.start(b, "secret-job", map[string]any{"topic": "b-only"})
	bTok, err := b.tokens.CreateToken(ctx, connect.NewRequest(&ajsv1.CreateTokenRequest{Name: "b", Scopes: []ajsv1.Scope{ajsv1.Scope_SCOPE_READ}}))
	if err != nil {
		t.Fatal(err)
	}

	notFound := map[string]func() error{
		"GetJob": func() error {
			_, err := a.jobs.GetJob(ctx, connect.NewRequest(&ajsv1.GetJobRequest{Name: "secret-job"}))
			return err
		},
		"GetJobVersion": func() error {
			_, err := a.jobs.GetJobVersion(ctx, connect.NewRequest(&ajsv1.GetJobVersionRequest{JobName: "secret-job", Version: 1}))
			return err
		},
		"GetJobVersion of a same-named job's other version": func() error {
			_, err := a.jobs.GetJobVersion(ctx, connect.NewRequest(&ajsv1.GetJobVersionRequest{JobName: "shared", Version: 2}))
			return err
		},
		"ListJobVersions": func() error {
			_, err := a.jobs.ListJobVersions(ctx, connect.NewRequest(&ajsv1.ListJobVersionsRequest{JobName: "secret-job"}))
			return err
		},
		"ListRuns by job": func() error {
			_, err := a.runs.ListRuns(ctx, connect.NewRequest(&ajsv1.ListRunsRequest{JobName: "secret-job"}))
			return err
		},
		"StartRun": func() error {
			_, err := a.runs.StartRun(ctx, connect.NewRequest(&ajsv1.StartRunRequest{JobName: "secret-job", Inputs: mustStruct(t, map[string]any{"topic": "x"})}))
			return err
		},
		"GetRun": func() error {
			_, err := a.runs.GetRun(ctx, connect.NewRequest(&ajsv1.GetRunRequest{RunId: bRun.GetId()}))
			return err
		},
		"CancelRun": func() error {
			_, err := a.runs.CancelRun(ctx, connect.NewRequest(&ajsv1.CancelRunRequest{RunId: bRun.GetId()}))
			return err
		},
		"RevokeToken": func() error {
			_, err := a.tokens.RevokeToken(ctx, connect.NewRequest(&ajsv1.RevokeTokenRequest{Id: bTok.Msg.GetToken().GetId()}))
			return err
		},
	}
	for name, f := range notFound {
		t.Run(name, func(t *testing.T) { wantCode(t, f(), connect.CodeNotFound) })
	}

	jobs, err := a.jobs.ListJobs(ctx, connect.NewRequest(&ajsv1.ListJobsRequest{}))
	if err != nil || len(jobs.Msg.GetJobs()) != 1 || jobs.Msg.GetJobs()[0].GetLatestVersion() != 1 {
		t.Fatalf("A's jobs = %v, %v; want only its own 'shared' at version 1", jobs, err)
	}
	runList, err := a.runs.ListRuns(ctx, connect.NewRequest(&ajsv1.ListRunsRequest{}))
	if err != nil || len(runList.Msg.GetRuns()) != 0 {
		t.Fatalf("A's runs = %v, %v; want none", runList, err)
	}
	toks, err := a.tokens.ListTokens(ctx, connect.NewRequest(&ajsv1.ListTokensRequest{}))
	if err != nil || len(toks.Msg.GetTokens()) != 1 {
		t.Fatalf("A's tokens = %d, %v; want only its own", len(toks.Msg.GetTokens()), err)
	}

	// B's data is untouched.
	got, err := b.runs.GetRun(ctx, connect.NewRequest(&ajsv1.GetRunRequest{RunId: bRun.GetId()}))
	if err != nil || got.Msg.GetRun().GetStatus() != ajsv1.RunStatus_RUN_STATUS_RUNNING {
		t.Fatalf("B's run = %v, %v", got, err)
	}
	if len(h.launcher.cancels) != 0 {
		t.Fatalf("cancels sent to Temporal = %v, want none", h.launcher.cancels)
	}
	if _, err := h.clients(bTok.Msg.GetSecret()).jobs.ListJobs(ctx, connect.NewRequest(&ajsv1.ListJobsRequest{})); err != nil {
		t.Fatalf("B's token was revoked by A: %v", err)
	}
}

// TestLogs: every RPC writes one line with the procedure and caller IDs;
// tokens and input values never appear.
func TestLogs(t *testing.T) {
	h := newHarness(t)
	secret := h.token("team-a", auth.ScopeAdmin)
	c := h.clients(secret)
	h.deploy(c, "a")
	h.start(c, "a", map[string]any{"topic": "very-private-input-value"})
	_, _ = c.runs.StartRun(context.Background(), connect.NewRequest(&ajsv1.StartRunRequest{
		JobName: "a", Inputs: mustStruct(t, map[string]any{"topic": 42.0, "extra-private-key": "zzz-private"}),
	}))
	_, _ = h.clients("").jobs.ListJobs(context.Background(), connect.NewRequest(&ajsv1.ListJobsRequest{}))

	logs := h.logs.String()
	for _, forbidden := range []string{secret, "very-private-input-value", "zzz-private"} {
		if strings.Contains(logs, forbidden) {
			t.Errorf("logs contain %q", forbidden)
		}
	}
	for _, want := range []string{
		`"procedure":"/ajs.v1.RunService/StartRun"`, `"namespace_id":`, `"token_id":`,
		`"code":"invalid_argument"`, `"code":"unauthenticated"`, `"duration_ms":`,
	} {
		if !strings.Contains(logs, want) {
			t.Errorf("logs lack %s", want)
		}
	}
}
