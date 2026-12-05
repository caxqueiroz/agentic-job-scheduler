package api

import (
	"github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1/ajsv1connect"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/auth"
)

// Scopes maps every procedure to the scope it requires. A procedure that is
// not listed is denied. WebhookIngestService is not here: it does not take
// API tokens (see webhookAuth).
var Scopes = map[string]auth.Scope{
	ajsv1connect.HealthServiceCheckProcedure:         auth.ScopeRead,
	ajsv1connect.AuthServiceWhoAmIProcedure:          auth.ScopeRead,
	ajsv1connect.AuthServiceSwitchNamespaceProcedure: auth.ScopeRead,

	ajsv1connect.AccessServiceListNamespaceAccessProcedure: auth.ScopeAdmin,
	ajsv1connect.AccessServiceListKnownUsersProcedure:      auth.ScopeAdmin,
	ajsv1connect.AccessServiceGrantNamespaceRoleProcedure:  auth.ScopeAdmin,
	ajsv1connect.AccessServiceRevokeNamespaceRoleProcedure: auth.ScopeAdmin,
	ajsv1connect.AccessServiceDisableUserProcedure:         auth.ScopeAdmin,

	ajsv1connect.CalendarServiceListCalendarsProcedure:  auth.ScopeRead,
	ajsv1connect.CalendarServiceGetCalendarProcedure:    auth.ScopeRead,
	ajsv1connect.CalendarServiceCreateCalendarProcedure: auth.ScopeAdmin,
	ajsv1connect.CalendarServiceUpdateCalendarProcedure: auth.ScopeAdmin,
	ajsv1connect.CalendarServiceSetHolidaysProcedure:    auth.ScopeAdmin,
	ajsv1connect.CalendarServiceDeleteCalendarProcedure: auth.ScopeAdmin,

	ajsv1connect.InsightsServiceGetSystemHealthProcedure:  auth.ScopeRead,
	ajsv1connect.InsightsServiceListJobSummariesProcedure: auth.ScopeRead,
	ajsv1connect.InsightsServiceGetRunStatsProcedure:      auth.ScopeRead,
	ajsv1connect.InsightsServiceListSchedulesProcedure:    auth.ScopeRead,
	ajsv1connect.InsightsServiceGetTaskGridProcedure:      auth.ScopeRead,
	ajsv1connect.InsightsServiceGetTaskStatsProcedure:     auth.ScopeRead,
	ajsv1connect.InsightsServiceListJobFailuresProcedure:  auth.ScopeRead,
	ajsv1connect.InsightsServiceGetFailureStatsProcedure:  auth.ScopeRead,
	ajsv1connect.InsightsServiceGetJobStatsProcedure:      auth.ScopeRead,

	ajsv1connect.JobServiceDeployJobVersionProcedure: auth.ScopeAdmin,
	ajsv1connect.JobServiceListJobsProcedure:         auth.ScopeRead,
	ajsv1connect.JobServiceGetJobProcedure:           auth.ScopeRead,
	ajsv1connect.JobServiceListJobVersionsProcedure:  auth.ScopeRead,
	ajsv1connect.JobServiceGetJobVersionProcedure:    auth.ScopeRead,

	ajsv1connect.NotificationServiceSetSlackWebhookProcedure:         auth.ScopeAdmin,
	ajsv1connect.NotificationServiceGetNotificationSettingsProcedure: auth.ScopeAdmin,
	ajsv1connect.NotificationServiceDeleteSlackWebhookProcedure:      auth.ScopeAdmin,
	ajsv1connect.NotificationServiceSendTestNotificationProcedure:    auth.ScopeAdmin,

	ajsv1connect.RunServiceStartRunProcedure:          auth.ScopeRun,
	ajsv1connect.RunServiceListRunsProcedure:          auth.ScopeRead,
	ajsv1connect.RunServiceGetRunProcedure:            auth.ScopeRead,
	ajsv1connect.RunServiceCancelRunProcedure:         auth.ScopeRun,
	ajsv1connect.RunServiceListTaskLogsProcedure:      auth.ScopeRead,
	ajsv1connect.RunServiceExplainFailureProcedure:    auth.ScopeRead,
	ajsv1connect.RunServiceRetryRunProcedure:          auth.ScopeRun,
	ajsv1connect.RunServiceApproveProcedure:           auth.ScopeApprove,
	ajsv1connect.RunServiceRejectProcedure:            auth.ScopeApprove,
	ajsv1connect.RunServiceSendEventProcedure:         auth.ScopeRun,
	ajsv1connect.RunServiceListJobEventsProcedure:     auth.ScopeRead,
	ajsv1connect.RunServiceListJobEventWaitsProcedure: auth.ScopeRead,

	ajsv1connect.WorkerServiceGetTaskQueueProcedure:   auth.ScopeRun,
	ajsv1connect.WorkerServiceAppendTaskLogsProcedure: auth.ScopeRun,

	ajsv1connect.ScheduleServiceGetScheduleProcedure:    auth.ScopeRead,
	ajsv1connect.ScheduleServicePauseScheduleProcedure:  auth.ScopeRun,
	ajsv1connect.ScheduleServiceResumeScheduleProcedure: auth.ScopeRun,

	ajsv1connect.WebhookServiceCreateWebhookProcedure:      auth.ScopeAdmin,
	ajsv1connect.WebhookServiceGetWebhookProcedure:         auth.ScopeAdmin,
	ajsv1connect.WebhookServiceListWebhooksProcedure:       auth.ScopeAdmin,
	ajsv1connect.WebhookServiceDeleteWebhookProcedure:      auth.ScopeAdmin,
	ajsv1connect.WebhookServiceCreateEventWebhookProcedure: auth.ScopeAdmin,
	ajsv1connect.WebhookServiceGetEventWebhookProcedure:    auth.ScopeAdmin,
	ajsv1connect.WebhookServiceDeleteEventWebhookProcedure: auth.ScopeAdmin,

	ajsv1connect.TokenServiceCreateTokenProcedure: auth.ScopeAdmin,
	ajsv1connect.TokenServiceListTokensProcedure:  auth.ScopeAdmin,
	ajsv1connect.TokenServiceRevokeTokenProcedure: auth.ScopeAdmin,
}
