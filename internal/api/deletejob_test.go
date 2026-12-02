package api_test

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/auth"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/schedules"
)

func deleteJob(c clients, name string) (*ajsv1.DeleteJobResponse, error) {
	resp, err := c.jobs.DeleteJob(context.Background(), connect.NewRequest(&ajsv1.DeleteJobRequest{Name: name}))
	if err != nil {
		return nil, err
	}
	return resp.Msg, nil
}

// liveJobs returns the IDs of the live jobs named name in namespace ns.
func (h *harness) liveJobs(ns, name string) []uuid.UUID {
	h.t.Helper()
	rows, err := h.pool.Query(context.Background(),
		"SELECT id FROM jobs WHERE namespace_id = $1 AND name = $2 AND deleted_at IS NULL", h.namespaceUUID(ns), name)
	if err != nil {
		h.t.Fatal(err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		h.t.Fatal(err)
	}
	return ids
}

func TestDeleteJob(t *testing.T) {
	ctx := context.Background()
	mem := &memScheduler{schedules: map[string]schedules.Wanted{}}
	h := newHarnessWith(t, mem)
	admin := h.clients(h.token("team-a", auth.ScopeAdmin))
	runner := h.clients(h.token("team-a", auth.ScopeRun, auth.ScopeRead))

	dep := mustDeploy(t, admin, "nightly", scheduledSpec(t, map[string]any{"cron": "0 2 * * *"}))
	scheduleID := dep.GetSchedule().GetTemporalScheduleId()
	hook, err := admin.webhooks.CreateWebhook(ctx, connect.NewRequest(&ajsv1.CreateWebhookRequest{JobName: "nightly"}))
	if err != nil {
		t.Fatalf("CreateWebhook: %v", err)
	}
	run := h.start(runner, "nightly", map[string]any{})
	if _, err := h.pool.Exec(ctx, "UPDATE runs SET status = 'failed', finished_at = now() WHERE id = $1", run.GetId()); err != nil {
		t.Fatal(err)
	}
	oldJob := h.liveJobs("team-a", "nightly")

	// Scope admin only; another namespace does not see the job.
	_, err = deleteJob(runner, "nightly")
	wantCode(t, err, connect.CodePermissionDenied)
	_, err = deleteJob(h.clients(h.token("team-b", auth.ScopeAdmin)), "nightly")
	wantCode(t, err, connect.CodeNotFound)
	_, err = deleteJob(admin, "bad name!")
	wantCode(t, err, connect.CodeInvalidArgument)

	resp, err := deleteJob(admin, "nightly")
	if err != nil {
		t.Fatalf("DeleteJob: %v", err)
	}
	if resp.GetScheduleSyncPending() {
		t.Fatal("schedule removal pending with a working Temporal")
	}
	if _, ok := mem.get(scheduleID); ok {
		t.Fatal("the Temporal Schedule is still there")
	}

	// The job is gone from every job, schedule and run-start path.
	_, err = admin.jobs.GetJob(ctx, connect.NewRequest(&ajsv1.GetJobRequest{Name: "nightly"}))
	wantCode(t, err, connect.CodeNotFound)
	_, err = admin.jobs.ListJobVersions(ctx, connect.NewRequest(&ajsv1.ListJobVersionsRequest{JobName: "nightly"}))
	wantCode(t, err, connect.CodeNotFound)
	_, err = admin.jobs.GetJobVersion(ctx, connect.NewRequest(&ajsv1.GetJobVersionRequest{JobName: "nightly", Version: 1}))
	wantCode(t, err, connect.CodeNotFound)
	_, err = admin.schedules.GetSchedule(ctx, connect.NewRequest(&ajsv1.GetScheduleRequest{JobName: "nightly"}))
	wantCode(t, err, connect.CodeNotFound)
	_, err = runner.runs.StartRun(ctx, connect.NewRequest(&ajsv1.StartRunRequest{JobName: "nightly", Inputs: mustStruct(t, map[string]any{})}))
	wantCode(t, err, connect.CodeNotFound)
	list, err := admin.jobs.ListJobs(ctx, connect.NewRequest(&ajsv1.ListJobsRequest{}))
	if err != nil || len(list.Msg.GetJobs()) != 0 {
		t.Fatalf("ListJobs after delete = %v, %v", list, err)
	}
	if r := h.post(hook.Msg.GetWebhook().GetPath(), hook.Msg.GetSecret(), "application/json", []byte(`{}`)); r.status != http.StatusUnauthorized {
		t.Fatalf("webhook of a deleted job: %+v", r)
	}

	// Its runs stay readable, but cannot be retried.
	got, err := runner.runs.GetRun(ctx, connect.NewRequest(&ajsv1.GetRunRequest{RunId: run.GetId()}))
	if err != nil || got.Msg.GetRun().GetJobName() != "nightly" {
		t.Fatalf("GetRun of a deleted job's run: %v, %v", got, err)
	}
	all, err := runner.runs.ListRuns(ctx, connect.NewRequest(&ajsv1.ListRunsRequest{}))
	if err != nil || len(all.Msg.GetRuns()) != 1 {
		t.Fatalf("ListRuns after delete = %v, %v", all, err)
	}
	_, err = runner.runs.ListRuns(ctx, connect.NewRequest(&ajsv1.ListRunsRequest{JobName: "nightly"}))
	wantCode(t, err, connect.CodeNotFound)
	if _, err := runner.runs.ListTaskLogs(ctx, connect.NewRequest(&ajsv1.ListTaskLogsRequest{RunId: run.GetId()})); err != nil {
		t.Fatalf("ListTaskLogs of a deleted job's run: %v", err)
	}
	if _, err := runner.runs.ExplainFailure(ctx, connect.NewRequest(&ajsv1.ExplainFailureRequest{RunId: run.GetId()})); err != nil {
		t.Fatalf("ExplainFailure of a deleted job's run: %v", err)
	}
	_, err = runner.runs.RetryRun(ctx, connect.NewRequest(&ajsv1.RetryRunRequest{RunId: run.GetId()}))
	wantCode(t, err, connect.CodeFailedPrecondition)

	// Deleting again finds nothing.
	_, err = deleteJob(admin, "nightly")
	wantCode(t, err, connect.CodeNotFound)

	// The name is free: a deploy creates a new job, with a new schedule. Its
	// versions continue the deleted job's, so the old run's (name, version)
	// never names the new job's spec.
	again := mustDeploy(t, admin, "nightly", scheduledSpec(t, map[string]any{"cron": "0 3 * * *"}))
	if again.GetVersion().GetVersion() != 2 || again.GetSchedule().GetTemporalScheduleId() == scheduleID {
		t.Fatalf("redeploy = %v", again)
	}
	_, err = admin.jobs.GetJobVersion(ctx, connect.NewRequest(&ajsv1.GetJobVersionRequest{
		JobName: "nightly", Version: run.GetJobVersion(),
	}))
	wantCode(t, err, connect.CodeNotFound)
	if live := h.liveJobs("team-a", "nightly"); len(live) != 1 || live[0] == oldJob[0] {
		t.Fatalf("live jobs after redeploy = %v, old %v", live, oldJob)
	}
	if _, ok := mem.get(again.GetSchedule().GetTemporalScheduleId()); !ok {
		t.Fatal("the new job's schedule is not in Temporal")
	}
	// The old job's run is not the new job's.
	mine, err := runner.runs.ListRuns(ctx, connect.NewRequest(&ajsv1.ListRunsRequest{JobName: "nightly"}))
	if err != nil || len(mine.Msg.GetRuns()) != 0 {
		t.Fatalf("runs of the new job = %v, %v", mine, err)
	}
}

// With Temporal down the delete still succeeds; the reconciler removes the
// schedule later.
func TestDeleteJobWhenTemporalFails(t *testing.T) {
	ctx := context.Background()
	mem := &memScheduler{schedules: map[string]schedules.Wanted{}}
	h := newHarnessWith(t, mem)
	admin := h.clients(h.token("team-a", auth.ScopeAdmin))
	id := mustDeploy(t, admin, "nightly", scheduledSpec(t, map[string]any{"cron": "0 2 * * *"})).GetSchedule().GetTemporalScheduleId()

	mem.setErr(errors.New("temporal unavailable"))
	resp, err := deleteJob(admin, "nightly")
	if err != nil || !resp.GetScheduleSyncPending() {
		t.Fatalf("DeleteJob = %v, %v; want success with the removal pending", resp, err)
	}
	if _, err := admin.jobs.GetJob(ctx, connect.NewRequest(&ajsv1.GetJobRequest{Name: "nightly"})); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("GetJob after delete: %v", err)
	}
	if _, ok := mem.get(id); !ok {
		t.Fatal("schedule removed while Temporal was failing")
	}
	mem.setErr(nil)
	syncer := schedules.NewSyncer(h.pool, mem, h.logger(), schedules.Config{})
	if n, err := syncer.ReconcileOnce(ctx); err != nil || n != 1 {
		t.Fatalf("reconcile: %d, %v", n, err)
	}
	if _, ok := mem.get(id); ok {
		t.Fatal("the reconciler did not remove the schedule")
	}
}

func TestDeleteJobWithoutSchedule(t *testing.T) {
	mem := &memScheduler{schedules: map[string]schedules.Wanted{}}
	h := newHarnessWith(t, mem)
	admin := h.clients(h.token("team-a", auth.ScopeAdmin))
	h.deploy(admin, "adhoc")
	resp, err := deleteJob(admin, "adhoc")
	if err != nil || resp.GetScheduleSyncPending() {
		t.Fatalf("DeleteJob = %v, %v", resp, err)
	}
	mem.mu.Lock()
	defer mem.mu.Unlock()
	if len(mem.deleted) != 0 {
		t.Fatalf("deleted schedules %v for a job without one", mem.deleted)
	}
}

// waitBlocked waits until a session is blocked by the backend pid. A
// stuck wait fails the test rather than hanging it.
func (h *harness) waitBlocked(pid int32) {
	h.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		var blocked bool
		if err := h.pool.QueryRow(context.Background(),
			"SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE $1::int = ANY(pg_blocking_pids(pid)))", pid).Scan(&blocked); err != nil {
			h.t.Fatal(err)
		}
		if blocked {
			return
		}
		if time.Now().After(deadline) {
			h.t.Fatal("the deploy never waited for the delete's transaction")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestDeployRacesDelete runs a deploy while a delete of the same job holds
// the job's row, at the two points where the deploy can wait. Either way
// the deploy creates a new job, and the deleted one keeps its versions.
func TestDeployRacesDelete(t *testing.T) {
	tests := []struct {
		name string
		// deletedFirst sets deleted_at before the deploy starts: the deploy
		// waits in EnsureJob's unique check. Otherwise only the row lock is
		// held, EnsureJob sees a live job, and the deploy waits in LockJob,
		// whose row is gone when it wakes.
		deletedFirst bool
	}{
		{"deploy waits in LockJob", false},
		{"deploy waits in EnsureJob", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			h := newHarnessWith(t, &memScheduler{schedules: map[string]schedules.Wanted{}})
			admin := h.clients(h.token("team-a", auth.ScopeAdmin))
			nsID := h.namespaceUUID("team-a")
			h.deploy(admin, "nightly")
			h.deploy(admin, "nightly")

			// The delete side, held open by the test.
			tx, err := h.pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback(ctx) }()
			q := db.New(tx)
			old, err := q.LockJob(ctx, db.LockJobParams{NamespaceID: nsID, Name: "nightly"})
			if err != nil {
				t.Fatal(err)
			}
			markDeleted := func() {
				if n, err := q.MarkJobDeleted(ctx, db.MarkJobDeletedParams{NamespaceID: nsID, ID: old.ID}); err != nil || n != 1 {
					t.Fatalf("mark deleted: %d, %v", n, err)
				}
			}
			if tt.deletedFirst {
				markDeleted()
			}
			var pid int32
			if err := tx.QueryRow(ctx, "SELECT pg_backend_pid()").Scan(&pid); err != nil {
				t.Fatal(err)
			}

			type result struct {
				resp *ajsv1.DeployJobVersionResponse
				err  error
			}
			req := connect.NewRequest(&ajsv1.DeployJobVersionRequest{
				JobName: "nightly", Spec: spec(t), CodeRef: "registry.example/jobs:9",
			})
			done := make(chan result, 1)
			go func() {
				resp, err := admin.jobs.DeployJobVersion(ctx, req)
				if err != nil {
					done <- result{err: err}
					return
				}
				done <- result{resp: resp.Msg}
			}()
			h.waitBlocked(pid)
			if !tt.deletedFirst {
				markDeleted()
			}
			if err := tx.Commit(ctx); err != nil {
				t.Fatal(err)
			}

			var r result
			select {
			case r = <-done:
			case <-time.After(10 * time.Second):
				t.Fatal("the deploy did not finish")
			}
			if r.err != nil {
				t.Fatalf("deploy racing a delete: %v", r.err)
			}
			// The deleted job had versions 1 and 2; the new job goes on from there.
			if r.resp.GetVersion().GetVersion() != 3 {
				t.Fatalf("version = %d, want 3 of a new job", r.resp.GetVersion().GetVersion())
			}
			live := h.liveJobs("team-a", "nightly")
			if len(live) != 1 || live[0] == old.ID {
				t.Fatalf("live jobs = %v, old %v", live, old.ID)
			}
			var deleted bool
			var versions int
			if err := h.pool.QueryRow(ctx, `SELECT j.deleted_at IS NOT NULL, (SELECT count(*) FROM job_versions v WHERE v.job_id = j.id)
				FROM jobs j WHERE j.id = $1`, old.ID).Scan(&deleted, &versions); err != nil {
				t.Fatal(err)
			}
			if !deleted || versions != 2 {
				t.Fatalf("old job: deleted %v, %d versions; want deleted with 2", deleted, versions)
			}
		})
	}
}
