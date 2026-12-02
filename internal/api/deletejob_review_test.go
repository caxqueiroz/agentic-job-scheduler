package api_test

import (
	"context"
	"net/http"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/auth"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/schedules"
)

// Deleting a job revokes every webhook it has, the run webhook and each
// event webhook, and nothing of another job; events can no longer reach it.
func TestDeleteJobRevokesEveryWebhook(t *testing.T) {
	ctx := context.Background()
	e := newWebhookEnv(t) // job "digest" with a run webhook
	closePath, closeSecret := e.createEventWebhook(t, "month_end_close")
	pingPath, pingSecret := e.createEventWebhook(t, "ping")
	e.h.deploy(e.admin, "other")
	other, err := e.admin.webhooks.CreateWebhook(ctx, connect.NewRequest(&ajsv1.CreateWebhookRequest{JobName: "other"}))
	if err != nil {
		t.Fatalf("CreateWebhook: %v", err)
	}
	before, err := e.admin.webhooks.ListWebhooks(ctx, connect.NewRequest(&ajsv1.ListWebhooksRequest{}))
	if err != nil || len(before.Msg.GetWebhooks()) != 4 {
		t.Fatalf("webhooks before = %v, %v; want 4", before, err)
	}

	if _, err := deleteJob(e.admin, "digest"); err != nil {
		t.Fatalf("DeleteJob: %v", err)
	}
	for _, hook := range []struct{ name, path, secret string }{
		{"run", e.path, e.secret},
		{"event month_end_close", closePath, closeSecret},
		{"event ping", pingPath, pingSecret},
	} {
		if r := e.h.post(hook.path, hook.secret, "application/json", []byte(`{}`)); r.status != http.StatusUnauthorized {
			t.Fatalf("%s webhook of a deleted job: %+v, want 401", hook.name, r)
		}
	}
	var revoked int
	if err := e.h.pool.QueryRow(ctx, `SELECT count(*) FROM job_webhooks w JOIN jobs j ON j.id = w.job_id
		WHERE j.name = 'digest' AND w.revoked_at IS NOT NULL`).Scan(&revoked); err != nil {
		t.Fatal(err)
	}
	if revoked != 3 {
		t.Fatalf("revoked webhooks of the deleted job = %d, want 3", revoked)
	}
	after, err := e.admin.webhooks.ListWebhooks(ctx, connect.NewRequest(&ajsv1.ListWebhooksRequest{}))
	if err != nil || len(after.Msg.GetWebhooks()) != 1 || after.Msg.GetWebhooks()[0].GetJobName() != "other" {
		t.Fatalf("webhooks after = %v, %v; want only other's", after, err)
	}
	// Another job's webhook still works.
	if r := e.h.post(other.Msg.GetWebhook().GetPath(), other.Msg.GetSecret(), "application/json", []byte(`{"topic": "x"}`)); r.status != http.StatusOK {
		t.Fatalf("other job's webhook: %+v", r)
	}
	// Events sent by the API no longer reach the deleted job.
	_, err = e.admin.runs.SendEvent(ctx, connect.NewRequest(&ajsv1.SendEventRequest{JobName: "digest", Name: "ping"}))
	wantCode(t, err, connect.CodeNotFound)

	// A redeploy of the name starts with no webhook; the old URLs stay dead.
	e.h.deploy(e.admin, "digest")
	if _, err := e.admin.webhooks.GetWebhook(ctx, connect.NewRequest(&ajsv1.GetWebhookRequest{JobName: "digest"})); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("GetWebhook after redeploy: %v, want not_found", err)
	}
	if r := e.h.post(e.path, e.secret, "application/json", []byte(`{"topic": "x"}`)); r.status != http.StatusUnauthorized {
		t.Fatalf("old run webhook after redeploy: %+v", r)
	}
}

// A deleted job's history stays exactly as it was, also once the name is
// deployed again: its runs, their task attempts and logs, its versions.
func TestDeletedJobHistoryIsPreserved(t *testing.T) {
	ctx := context.Background()
	h := newHarnessWith(t, &memScheduler{schedules: map[string]schedules.Wanted{}})
	admin := h.clients(h.token("team-a", auth.ScopeAdmin))
	run := h.failedPipeline(admin, "pipeline")

	snapshot := func() (*ajsv1.GetRunResponse, *ajsv1.ListTaskLogsResponse, *ajsv1.ExplainFailureResponse) {
		t.Helper()
		got, err := admin.runs.GetRun(ctx, connect.NewRequest(&ajsv1.GetRunRequest{RunId: run.GetId()}))
		if err != nil {
			t.Fatalf("GetRun: %v", err)
		}
		logs, err := admin.runs.ListTaskLogs(ctx, connect.NewRequest(&ajsv1.ListTaskLogsRequest{RunId: run.GetId()}))
		if err != nil {
			t.Fatalf("ListTaskLogs: %v", err)
		}
		expl, err := admin.runs.ExplainFailure(ctx, connect.NewRequest(&ajsv1.ExplainFailureRequest{RunId: run.GetId()}))
		if err != nil {
			t.Fatalf("ExplainFailure: %v", err)
		}
		return got.Msg, logs.Msg, expl.Msg
	}
	runBefore, logsBefore, explBefore := snapshot()
	if len(runBefore.GetTaskRuns()) != 4 || len(logsBefore.GetLogs()) == 0 {
		t.Fatalf("fixture: %d task runs, %d log lines", len(runBefore.GetTaskRuns()), len(logsBefore.GetLogs()))
	}
	var versions int
	if err := h.pool.QueryRow(ctx, "SELECT count(*) FROM job_versions v JOIN jobs j ON j.id = v.job_id WHERE j.name = 'pipeline'").Scan(&versions); err != nil {
		t.Fatal(err)
	}

	if _, err := deleteJob(admin, "pipeline"); err != nil {
		t.Fatalf("DeleteJob: %v", err)
	}
	h.deployPipeline(admin, "pipeline") // the name, deployed again

	runAfter, logsAfter, explAfter := snapshot()
	if !proto.Equal(runBefore, runAfter) {
		t.Fatalf("GetRun changed:\nbefore %v\nafter  %v", runBefore, runAfter)
	}
	if !proto.Equal(logsBefore, logsAfter) {
		t.Fatal("ListTaskLogs changed after the delete")
	}
	if !proto.Equal(explBefore, explAfter) {
		t.Fatalf("ExplainFailure changed:\nbefore %v\nafter  %v", explBefore, explAfter)
	}
	var oldVersions int
	if err := h.pool.QueryRow(ctx, `SELECT count(*) FROM job_versions v JOIN jobs j ON j.id = v.job_id
		WHERE j.name = 'pipeline' AND j.deleted_at IS NOT NULL`).Scan(&oldVersions); err != nil {
		t.Fatal(err)
	}
	if oldVersions != versions {
		t.Fatalf("deleted job's versions = %d, want the %d it had", oldVersions, versions)
	}
	// The old run still lists, among the namespace's runs, as before.
	all, err := admin.runs.ListRuns(ctx, connect.NewRequest(&ajsv1.ListRunsRequest{}))
	if err != nil || len(all.Msg.GetRuns()) != 1 || all.Msg.GetRuns()[0].GetId() != run.GetId() {
		t.Fatalf("ListRuns = %v, %v", all, err)
	}
}

// The Jobs list leaves deleted jobs out; a name deployed again is listed once.
func TestJobSummariesLeaveOutDeletedJobs(t *testing.T) {
	h := newHarnessWith(t, &memScheduler{schedules: map[string]schedules.Wanted{}})
	admin := h.clients(h.token("team-a", auth.ScopeAdmin))
	h.deploy(admin, "nightly")
	h.deploy(admin, "adhoc")
	if _, err := deleteJob(admin, "nightly"); err != nil {
		t.Fatalf("DeleteJob: %v", err)
	}
	names := func() []string {
		var out []string
		for _, j := range summaries(t, admin, &ajsv1.ListJobSummariesRequest{}).GetJobs() {
			out = append(out, j.GetName())
		}
		return out
	}
	if got := names(); len(got) != 1 || got[0] != "adhoc" {
		t.Fatalf("jobs after delete = %v, want [adhoc]", got)
	}
	h.deploy(admin, "nightly")
	if got := names(); len(got) != 2 || got[0] != "adhoc" || got[1] != "nightly" {
		t.Fatalf("jobs after redeploy = %v, want [adhoc nightly]", got)
	}
}

// A job deleted and deployed again with pause_schedule: the new job's
// schedule is created paused, under a new schedule ID, and the deleted
// job's Temporal Schedule is gone.
func TestPausedRedeployAfterDelete(t *testing.T) {
	ctx := context.Background()
	mem := &memScheduler{schedules: map[string]schedules.Wanted{}}
	h := newHarnessWith(t, mem)
	admin := h.clients(h.token("team-a", auth.ScopeAdmin))
	first := mustDeploy(t, admin, "nightly", scheduledSpec(t, map[string]any{"cron": "0 2 * * *"}))
	oldID := first.GetSchedule().GetTemporalScheduleId()
	if first.GetSchedule().GetPaused() {
		t.Fatal("the first deploy is not paused")
	}
	if _, err := deleteJob(admin, "nightly"); err != nil {
		t.Fatalf("DeleteJob: %v", err)
	}

	resp, err := deployPaused(t, admin, "nightly", scheduledSpec(t, map[string]any{"cron": "0 2 * * *"}), "after the move")
	if err != nil {
		t.Fatalf("paused redeploy: %v", err)
	}
	s := resp.GetSchedule()
	if !s.GetPaused() || s.GetPauseNote() != "after the move" || s.GetTemporalScheduleId() == oldID {
		t.Fatalf("schedule after a paused redeploy = %v", s)
	}
	if resp.GetVersion().GetVersion() != 2 {
		t.Fatalf("version = %d, want 2 (numbers continue after the deleted job's)", resp.GetVersion().GetVersion())
	}
	applied := mem.appliedTo(s.GetTemporalScheduleId())
	if len(applied) != 1 || !applied[0].Paused || applied[0].Note != "after the move" {
		t.Fatalf("applies of the new schedule = %+v, want one, paused", applied)
	}
	if _, ok := mem.get(oldID); ok {
		t.Fatal("the deleted job's Temporal Schedule is still there")
	}
	got, err := admin.schedules.GetSchedule(ctx, connect.NewRequest(&ajsv1.GetScheduleRequest{JobName: "nightly"}))
	if err != nil || !got.Msg.GetSchedule().GetPaused() {
		t.Fatalf("GetSchedule = %v, %v", got, err)
	}
}
