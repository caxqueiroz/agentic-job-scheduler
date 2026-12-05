package api_test

import (
	"context"
	"testing"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"google.golang.org/protobuf/reflect/protoreflect"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/api"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/auth"
)

var files = []protoreflect.FileDescriptor{
	ajsv1.File_ajs_v1_access_proto,
	ajsv1.File_ajs_v1_auth_proto,
	ajsv1.File_ajs_v1_calendar_proto,
	ajsv1.File_ajs_v1_health_proto,
	ajsv1.File_ajs_v1_insights_proto,
	ajsv1.File_ajs_v1_job_proto,
	ajsv1.File_ajs_v1_notification_proto,
	ajsv1.File_ajs_v1_run_proto,
	ajsv1.File_ajs_v1_token_proto,
	ajsv1.File_ajs_v1_schedule_proto,
	ajsv1.File_ajs_v1_webhook_proto,
	ajsv1.File_ajs_v1_worker_proto,
}

// tokenless are procedures that take a webhook secret, not an API token.
var tokenless = map[string]bool{"/ajs.v1.WebhookIngestService/Deliver": true, "/ajs.v1.WebhookIngestService/DeliverEvent": true}

func allProcedures() []string {
	var out []string
	for _, f := range files {
		for i := range f.Services().Len() {
			svc := f.Services().Get(i)
			for j := range svc.Methods().Len() {
				if tokenless["/"+string(svc.FullName())+"/"+string(svc.Methods().Get(j).Name())] {
					continue
				}
				out = append(out, "/"+string(svc.FullName())+"/"+string(svc.Methods().Get(j).Name()))
			}
		}
	}
	return out
}

func TestScopeTableCoversEveryProcedure(t *testing.T) {
	procs := allProcedures()
	for _, p := range procs {
		if _, ok := api.Scopes[p]; !ok {
			t.Errorf("procedure %s has no scope entry (it would be denied)", p)
		}
	}
	if len(api.Scopes) != len(procs) {
		t.Errorf("scope table has %d entries, services define %d procedures", len(api.Scopes), len(procs))
	}
}

// call invokes one procedure with a minimal request.
type call func(ctx context.Context, c clients) error

var calls = map[string]call{
	"/ajs.v1.CalendarService/ListCalendars": func(ctx context.Context, c clients) error {
		_, err := c.calendars.ListCalendars(ctx, connect.NewRequest(&ajsv1.ListCalendarsRequest{}))
		return err
	},
	"/ajs.v1.CalendarService/GetCalendar": func(ctx context.Context, c clients) error {
		_, err := c.calendars.GetCalendar(ctx, connect.NewRequest(&ajsv1.GetCalendarRequest{Name: "none"}))
		return err
	},
	"/ajs.v1.CalendarService/CreateCalendar": func(ctx context.Context, c clients) error {
		_, err := c.calendars.CreateCalendar(ctx, connect.NewRequest(&ajsv1.CreateCalendarRequest{}))
		return err
	},
	"/ajs.v1.CalendarService/UpdateCalendar": func(ctx context.Context, c clients) error {
		_, err := c.calendars.UpdateCalendar(ctx, connect.NewRequest(&ajsv1.UpdateCalendarRequest{Name: "none"}))
		return err
	},
	"/ajs.v1.CalendarService/SetHolidays": func(ctx context.Context, c clients) error {
		_, err := c.calendars.SetHolidays(ctx, connect.NewRequest(&ajsv1.SetHolidaysRequest{Name: "none"}))
		return err
	},
	"/ajs.v1.CalendarService/DeleteCalendar": func(ctx context.Context, c clients) error {
		_, err := c.calendars.DeleteCalendar(ctx, connect.NewRequest(&ajsv1.DeleteCalendarRequest{Name: "none"}))
		return err
	},
	"/ajs.v1.NotificationService/SetSlackWebhook": func(ctx context.Context, c clients) error {
		_, err := c.notifications.SetSlackWebhook(ctx, connect.NewRequest(&ajsv1.SetSlackWebhookRequest{}))
		return err
	},
	"/ajs.v1.NotificationService/GetNotificationSettings": func(ctx context.Context, c clients) error {
		_, err := c.notifications.GetNotificationSettings(ctx, connect.NewRequest(&ajsv1.GetNotificationSettingsRequest{}))
		return err
	},
	"/ajs.v1.NotificationService/DeleteSlackWebhook": func(ctx context.Context, c clients) error {
		_, err := c.notifications.DeleteSlackWebhook(ctx, connect.NewRequest(&ajsv1.DeleteSlackWebhookRequest{}))
		return err
	},
	"/ajs.v1.NotificationService/SendTestNotification": func(ctx context.Context, c clients) error {
		_, err := c.notifications.SendTestNotification(ctx, connect.NewRequest(&ajsv1.SendTestNotificationRequest{}))
		return err
	},
	"/ajs.v1.HealthService/Check": func(ctx context.Context, c clients) error {
		_, err := c.health.Check(ctx, connect.NewRequest(&ajsv1.CheckRequest{}))
		return err
	},
	"/ajs.v1.AuthService/WhoAmI": func(ctx context.Context, c clients) error {
		_, err := c.auth.WhoAmI(ctx, connect.NewRequest(&ajsv1.WhoAmIRequest{}))
		return err
	},
	"/ajs.v1.AuthService/SwitchNamespace": func(ctx context.Context, c clients) error {
		_, err := c.auth.SwitchNamespace(ctx, connect.NewRequest(&ajsv1.SwitchNamespaceRequest{Namespace: "none"}))
		return err
	},
	"/ajs.v1.AccessService/ListNamespaceAccess": func(ctx context.Context, c clients) error {
		_, err := c.access.ListNamespaceAccess(ctx, connect.NewRequest(&ajsv1.ListNamespaceAccessRequest{}))
		return err
	},
	"/ajs.v1.AccessService/ListKnownUsers": func(ctx context.Context, c clients) error {
		_, err := c.access.ListKnownUsers(ctx, connect.NewRequest(&ajsv1.ListKnownUsersRequest{}))
		return err
	},
	"/ajs.v1.AccessService/GrantNamespaceRole": func(ctx context.Context, c clients) error {
		_, err := c.access.GrantNamespaceRole(ctx, connect.NewRequest(&ajsv1.GrantNamespaceRoleRequest{}))
		return err
	},
	"/ajs.v1.AccessService/RevokeNamespaceRole": func(ctx context.Context, c clients) error {
		_, err := c.access.RevokeNamespaceRole(ctx, connect.NewRequest(&ajsv1.RevokeNamespaceRoleRequest{}))
		return err
	},
	"/ajs.v1.AccessService/DisableUser": func(ctx context.Context, c clients) error {
		_, err := c.access.DisableUser(ctx, connect.NewRequest(&ajsv1.DisableUserRequest{}))
		return err
	},
	"/ajs.v1.JobService/DeployJobVersion": func(ctx context.Context, c clients) error {
		_, err := c.jobs.DeployJobVersion(ctx, connect.NewRequest(&ajsv1.DeployJobVersionRequest{}))
		return err
	},
	"/ajs.v1.JobService/ListJobs": func(ctx context.Context, c clients) error {
		_, err := c.jobs.ListJobs(ctx, connect.NewRequest(&ajsv1.ListJobsRequest{}))
		return err
	},
	"/ajs.v1.JobService/GetJob": func(ctx context.Context, c clients) error {
		_, err := c.jobs.GetJob(ctx, connect.NewRequest(&ajsv1.GetJobRequest{Name: "none"}))
		return err
	},
	"/ajs.v1.JobService/ListJobVersions": func(ctx context.Context, c clients) error {
		_, err := c.jobs.ListJobVersions(ctx, connect.NewRequest(&ajsv1.ListJobVersionsRequest{JobName: "none"}))
		return err
	},
	"/ajs.v1.JobService/GetJobVersion": func(ctx context.Context, c clients) error {
		_, err := c.jobs.GetJobVersion(ctx, connect.NewRequest(&ajsv1.GetJobVersionRequest{JobName: "none"}))
		return err
	},
	"/ajs.v1.RunService/StartRun": func(ctx context.Context, c clients) error {
		_, err := c.runs.StartRun(ctx, connect.NewRequest(&ajsv1.StartRunRequest{JobName: "none"}))
		return err
	},
	"/ajs.v1.RunService/ListRuns": func(ctx context.Context, c clients) error {
		_, err := c.runs.ListRuns(ctx, connect.NewRequest(&ajsv1.ListRunsRequest{}))
		return err
	},
	"/ajs.v1.RunService/GetRun": func(ctx context.Context, c clients) error {
		_, err := c.runs.GetRun(ctx, connect.NewRequest(&ajsv1.GetRunRequest{RunId: uuid.NewString()}))
		return err
	},
	"/ajs.v1.RunService/CancelRun": func(ctx context.Context, c clients) error {
		_, err := c.runs.CancelRun(ctx, connect.NewRequest(&ajsv1.CancelRunRequest{RunId: uuid.NewString()}))
		return err
	},
	"/ajs.v1.InsightsService/GetSystemHealth": func(ctx context.Context, c clients) error {
		_, err := c.insights.GetSystemHealth(ctx, connect.NewRequest(&ajsv1.GetSystemHealthRequest{}))
		return err
	},
	"/ajs.v1.InsightsService/ListJobSummaries": func(ctx context.Context, c clients) error {
		_, err := c.insights.ListJobSummaries(ctx, connect.NewRequest(&ajsv1.ListJobSummariesRequest{}))
		return err
	},
	"/ajs.v1.InsightsService/GetRunStats": func(ctx context.Context, c clients) error {
		_, err := c.insights.GetRunStats(ctx, connect.NewRequest(&ajsv1.GetRunStatsRequest{}))
		return err
	},
	"/ajs.v1.InsightsService/ListSchedules": func(ctx context.Context, c clients) error {
		_, err := c.insights.ListSchedules(ctx, connect.NewRequest(&ajsv1.ListSchedulesRequest{}))
		return err
	},
	"/ajs.v1.InsightsService/GetTaskGrid": func(ctx context.Context, c clients) error {
		_, err := c.insights.GetTaskGrid(ctx, connect.NewRequest(&ajsv1.GetTaskGridRequest{JobName: "none"}))
		return err
	},
	"/ajs.v1.InsightsService/GetTaskStats": func(ctx context.Context, c clients) error {
		_, err := c.insights.GetTaskStats(ctx, connect.NewRequest(&ajsv1.GetTaskStatsRequest{JobName: "none"}))
		return err
	},
	"/ajs.v1.InsightsService/ListJobFailures": func(ctx context.Context, c clients) error {
		_, err := c.insights.ListJobFailures(ctx, connect.NewRequest(&ajsv1.ListJobFailuresRequest{JobName: "none"}))
		return err
	},
	"/ajs.v1.InsightsService/GetFailureStats": func(ctx context.Context, c clients) error {
		_, err := c.insights.GetFailureStats(ctx, connect.NewRequest(&ajsv1.GetFailureStatsRequest{}))
		return err
	},
	"/ajs.v1.InsightsService/GetJobStats": func(ctx context.Context, c clients) error {
		_, err := c.insights.GetJobStats(ctx, connect.NewRequest(&ajsv1.GetJobStatsRequest{}))
		return err
	},
	"/ajs.v1.ScheduleService/GetSchedule": func(ctx context.Context, c clients) error {
		_, err := c.schedules.GetSchedule(ctx, connect.NewRequest(&ajsv1.GetScheduleRequest{JobName: "none"}))
		return err
	},
	"/ajs.v1.ScheduleService/PauseSchedule": func(ctx context.Context, c clients) error {
		_, err := c.schedules.PauseSchedule(ctx, connect.NewRequest(&ajsv1.PauseScheduleRequest{JobName: "none"}))
		return err
	},
	"/ajs.v1.ScheduleService/ResumeSchedule": func(ctx context.Context, c clients) error {
		_, err := c.schedules.ResumeSchedule(ctx, connect.NewRequest(&ajsv1.ResumeScheduleRequest{JobName: "none"}))
		return err
	},
	"/ajs.v1.WebhookService/CreateWebhook": func(ctx context.Context, c clients) error {
		_, err := c.webhooks.CreateWebhook(ctx, connect.NewRequest(&ajsv1.CreateWebhookRequest{JobName: "none"}))
		return err
	},
	"/ajs.v1.WebhookService/GetWebhook": func(ctx context.Context, c clients) error {
		_, err := c.webhooks.GetWebhook(ctx, connect.NewRequest(&ajsv1.GetWebhookRequest{JobName: "none"}))
		return err
	},
	"/ajs.v1.WebhookService/CreateEventWebhook": func(ctx context.Context, c clients) error {
		_, err := c.webhooks.CreateEventWebhook(ctx, connect.NewRequest(&ajsv1.CreateEventWebhookRequest{JobName: "none", EventName: "e"}))
		return err
	},
	"/ajs.v1.WebhookService/GetEventWebhook": func(ctx context.Context, c clients) error {
		_, err := c.webhooks.GetEventWebhook(ctx, connect.NewRequest(&ajsv1.GetEventWebhookRequest{JobName: "none", EventName: "e"}))
		return err
	},
	"/ajs.v1.WebhookService/DeleteEventWebhook": func(ctx context.Context, c clients) error {
		_, err := c.webhooks.DeleteEventWebhook(ctx, connect.NewRequest(&ajsv1.DeleteEventWebhookRequest{JobName: "none", EventName: "e"}))
		return err
	},
	"/ajs.v1.WebhookService/DeleteWebhook": func(ctx context.Context, c clients) error {
		_, err := c.webhooks.DeleteWebhook(ctx, connect.NewRequest(&ajsv1.DeleteWebhookRequest{JobName: "none"}))
		return err
	},
	"/ajs.v1.RunService/ListTaskLogs": func(ctx context.Context, c clients) error {
		_, err := c.runs.ListTaskLogs(ctx, connect.NewRequest(&ajsv1.ListTaskLogsRequest{RunId: uuid.NewString()}))
		return err
	},
	"/ajs.v1.RunService/Approve": func(ctx context.Context, c clients) error {
		_, err := c.runs.Approve(ctx, connect.NewRequest(&ajsv1.ApproveRequest{RunId: uuid.NewString(), TaskId: "review"}))
		return err
	},
	"/ajs.v1.RunService/Reject": func(ctx context.Context, c clients) error {
		_, err := c.runs.Reject(ctx, connect.NewRequest(&ajsv1.RejectRequest{RunId: uuid.NewString(), TaskId: "review"}))
		return err
	},
	"/ajs.v1.RunService/SendEvent": func(ctx context.Context, c clients) error {
		_, err := c.runs.SendEvent(ctx, connect.NewRequest(&ajsv1.SendEventRequest{JobName: "nojob", Name: "e"}))
		return err
	},
	"/ajs.v1.RunService/ListJobEvents": func(ctx context.Context, c clients) error {
		_, err := c.runs.ListJobEvents(ctx, connect.NewRequest(&ajsv1.ListJobEventsRequest{JobName: "none"}))
		return err
	},
	"/ajs.v1.RunService/ListJobEventWaits": func(ctx context.Context, c clients) error {
		_, err := c.runs.ListJobEventWaits(ctx, connect.NewRequest(&ajsv1.ListJobEventWaitsRequest{JobName: "none"}))
		return err
	},
	"/ajs.v1.WebhookService/ListWebhooks": func(ctx context.Context, c clients) error {
		_, err := c.webhooks.ListWebhooks(ctx, connect.NewRequest(&ajsv1.ListWebhooksRequest{JobName: "none"}))
		return err
	},
	"/ajs.v1.RunService/ExplainFailure": func(ctx context.Context, c clients) error {
		_, err := c.runs.ExplainFailure(ctx, connect.NewRequest(&ajsv1.ExplainFailureRequest{RunId: uuid.NewString()}))
		return err
	},
	"/ajs.v1.RunService/RetryRun": func(ctx context.Context, c clients) error {
		_, err := c.runs.RetryRun(ctx, connect.NewRequest(&ajsv1.RetryRunRequest{RunId: uuid.NewString()}))
		return err
	},
	"/ajs.v1.WorkerService/GetTaskQueue": func(ctx context.Context, c clients) error {
		_, err := c.worker.GetTaskQueue(ctx, connect.NewRequest(&ajsv1.GetTaskQueueRequest{JobName: "none"}))
		return err
	},
	"/ajs.v1.WorkerService/AppendTaskLogs": func(ctx context.Context, c clients) error {
		_, err := c.worker.AppendTaskLogs(ctx, connect.NewRequest(&ajsv1.AppendTaskLogsRequest{
			RunId: uuid.NewString(), TaskId: "t", Attempt: 1,
		}))
		return err
	},
	"/ajs.v1.TokenService/CreateToken": func(ctx context.Context, c clients) error {
		_, err := c.tokens.CreateToken(ctx, connect.NewRequest(&ajsv1.CreateTokenRequest{}))
		return err
	},
	"/ajs.v1.TokenService/ListTokens": func(ctx context.Context, c clients) error {
		_, err := c.tokens.ListTokens(ctx, connect.NewRequest(&ajsv1.ListTokensRequest{}))
		return err
	},
	"/ajs.v1.TokenService/RevokeToken": func(ctx context.Context, c clients) error {
		_, err := c.tokens.RevokeToken(ctx, connect.NewRequest(&ajsv1.RevokeTokenRequest{Id: uuid.NewString()}))
		return err
	},
}

// TestScopeEnforcement calls every procedure with no token, a malformed
// token, a revoked token and a token of each scope.
func TestScopeEnforcement(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()

	byScope := map[auth.Scope]string{}
	for _, s := range auth.AllScopes {
		byScope[s] = h.token("team-a", s)
	}
	revoked := h.token("team-a", auth.ScopeAdmin)
	if _, err := h.pool.Exec(ctx, "UPDATE api_tokens SET revoked_at = now() WHERE token_hash = $1", auth.HashToken(revoked)); err != nil {
		t.Fatal(err)
	}

	for _, proc := range allProcedures() {
		c, ok := calls[proc]
		if !ok {
			t.Fatalf("no test call for %s", proc)
		}
		need := api.Scopes[proc]
		t.Run(proc, func(t *testing.T) {
			wantCode(t, c(ctx, h.clients("")), connect.CodeUnauthenticated)
			wantCode(t, c(ctx, h.clients("ajs_not-a-real-token")), connect.CodeUnauthenticated)
			wantCode(t, c(ctx, h.clients(revoked)), connect.CodeUnauthenticated)
			for _, s := range auth.AllScopes {
				err := c(ctx, h.clients(byScope[s]))
				allowed := s == need || s == auth.ScopeAdmin
				code := connect.CodeOf(err)
				denied := err != nil && (code == connect.CodePermissionDenied || code == connect.CodeUnauthenticated)
				if allowed && denied {
					t.Errorf("scope %s: denied (%v), want allowed", s, err)
				}
				if !allowed && (!denied || code != connect.CodePermissionDenied) {
					t.Errorf("scope %s: err = %v, want permission denied", s, err)
				}
			}
		})
	}
}

func TestHealthCheckProtocols(t *testing.T) {
	h := newHarness(t)
	tok := h.token("team-a", auth.ScopeRead)
	for name, opts := range map[string][]connect.ClientOption{
		"connect":  nil,
		"grpc-web": {connect.WithGRPCWeb()},
		"json":     {connect.WithProtoJSON()},
	} {
		t.Run(name, func(t *testing.T) {
			c := h.clients(tok, opts...)
			resp, err := c.health.Check(context.Background(), connect.NewRequest(&ajsv1.CheckRequest{}))
			if err != nil {
				t.Fatalf("Check: %v", err)
			}
			if resp.Msg.GetStatus() != ajsv1.CheckResponse_STATUS_SERVING || resp.Msg.GetVersion() == "" {
				t.Fatalf("response = %v", resp.Msg)
			}
		})
	}
}
