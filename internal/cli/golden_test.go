package cli

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/explain"
)

var update = flag.Bool("update", false, "rewrite the golden files in testdata/golden")

// Synthetic, fixed data for the golden files.
var (
	goldenT0  = time.Date(2026, 3, 4, 9, 0, 0, 0, time.UTC)
	goldenRun = &ajsv1.Run{
		Id: "0b7f3f4e-8f3a-4c1e-9d55-2a0f6b1c2d3e", JobName: "digest", JobVersion: 3,
		Status: ajsv1.RunStatus_RUN_STATUS_FAILED, Trigger: ajsv1.RunTrigger_RUN_TRIGGER_SCHEDULE,
		Inputs:     mustStruct(map[string]any{"topic": "synthetic topic"}),
		WorkflowId: "run-0b7f3f4e-8f3a-4c1e-9d55-2a0f6b1c2d3e",
		CreatedAt:  at(0), StartedAt: at(time.Second), FinishedAt: at(95 * time.Second),
		Error: "task fetch failed",
	}
	goldenTaskRuns = []*ajsv1.TaskRun{
		{
			TaskId: "plan", Attempt: 1, Status: ajsv1.TaskRunStatus_TASK_RUN_STATUS_SUCCEEDED, StartedAt: at(time.Second), FinishedAt: at(3 * time.Second),
			Outputs: mustStruct(map[string]any{"steps": 2.0}), Model: "stub-model", Provider: "stub",
			Usage: &ajsv1.Usage{InputTokens: 12, OutputTokens: 4, CostPusd: 96_000_000, CostUsd: "0.000096", CostComplete: true},
		},
		{
			TaskId: "fetch_config", Attempt: 1, Status: ajsv1.TaskRunStatus_TASK_RUN_STATUS_SUCCEEDED,
			Outputs: mustStruct(map[string]any{"region": "synthetic"}), ReusedFromRunId: "9a8b7c6d-5e4f-4a3b-8c2d-1e0f9a8b7c6d",
		},
		{TaskId: "fetch", Attempt: 1, Status: ajsv1.TaskRunStatus_TASK_RUN_STATUS_FAILED, StartedAt: at(4 * time.Second), FinishedAt: at(34 * time.Second), Error: "rate limited by provider\n(429)", ErrorType: "RateLimited"},
		{TaskId: "fetch", Attempt: 2, Status: ajsv1.TaskRunStatus_TASK_RUN_STATUS_FAILED, StartedAt: at(40 * time.Second), FinishedAt: at(70 * time.Second), Error: "timeout after 30s", ErrorType: "Timeout"},
		{TaskId: "summarize", Attempt: 1, Status: ajsv1.TaskRunStatus_TASK_RUN_STATUS_SKIPPED},
	}
	// Totals of goldenTaskRuns; one model had no price.
	goldenUsage   = &ajsv1.Usage{InputTokens: 30, OutputTokens: 9, CostPusd: 96_000_000, CostUsd: "0.000096"}
	goldenRunning = &ajsv1.Run{
		Id: "5c2d8e1a-3b4f-4a6d-8e9f-0a1b2c3d4e5f", JobName: "weekly report", JobVersion: 1,
		Status: ajsv1.RunStatus_RUN_STATUS_RUNNING, CreatedAt: at(time.Minute), StartedAt: at(61 * time.Second),
	}
	// A run still going 40 minutes past its due time, and one that finished
	// 2 h 5 min past it.
	goldenLateRunning = &ajsv1.Run{
		Id: "7e1d4a90-2c3b-4f5a-9b6c-8d7e6f5a4b3c", JobName: "weekly report", JobVersion: 1,
		Status: ajsv1.RunStatus_RUN_STATUS_RUNNING, CreatedAt: at(0), StartedAt: at(time.Second),
		LateAt: at(time.Hour), LateBy: durationpb.New(40*time.Minute + 30*time.Second),
	}
	goldenLateDone = &ajsv1.Run{
		Id: "3a9c5e72-1b4d-4e8f-a0b2-c4d6e8f0a1b3", JobName: "digest", JobVersion: 3,
		Status: ajsv1.RunStatus_RUN_STATUS_SUCCEEDED, CreatedAt: at(0), StartedAt: at(time.Second), FinishedAt: at(3*time.Hour + 5*time.Minute),
		LateAt: at(time.Hour), LateBy: durationpb.New(2*time.Hour + 5*time.Minute),
	}
	goldenLogs = []*ajsv1.TaskLog{
		{TaskId: "fetch", Attempt: 1, TaskRowId: "fetch", Line: &ajsv1.LogLine{Seq: 0, Time: at(5 * time.Second), Level: ajsv1.LogLevel_LOG_LEVEL_INFO, Message: "fetching https://example.test/feed"}},
		{TaskId: "fetch", Attempt: 1, TaskRowId: "fetch", Line: &ajsv1.LogLine{Seq: 1, Time: at(34 * time.Second), Level: ajsv1.LogLevel_LOG_LEVEL_WARN, Message: "provider said 429"}},
		{TaskId: "items", ItemIndex: ptrInt32(2), Attempt: 1, TaskRowId: "items[2]", Line: &ajsv1.LogLine{Seq: 0, Time: at(36 * time.Second), Message: "item two"}},
		{TaskId: "fetch", Attempt: 2, TaskRowId: "fetch", Line: &ajsv1.LogLine{Seq: 0, Time: at(70 * time.Second), Level: ajsv1.LogLevel_LOG_LEVEL_ERROR, Message: "timeout after 30s"}},
	}
	goldenCalendar = &ajsv1.Calendar{
		Name: "br", WeekendDays: []ajsv1.Weekday{ajsv1.Weekday_WEEKDAY_SATURDAY, ajsv1.Weekday_WEEKDAY_SUNDAY},
		HolidaysThrough: "2026-12-31", CreatedAt: at(0), UpdatedAt: at(time.Hour),
		Holidays: []*ajsv1.Holiday{
			{Date: "2026-01-01", Name: "Synthetic New Year"},
			{Date: "2026-12-25", Name: "Synthetic Winter Day, observed"},
		},
	}
	goldenCalendarNew = &ajsv1.Calendar{
		Name: "gulf", WeekendDays: []ajsv1.Weekday{ajsv1.Weekday_WEEKDAY_FRIDAY, ajsv1.Weekday_WEEKDAY_SATURDAY},
		CreatedAt: at(0), UpdatedAt: at(0),
	}
	goldenNotifications = &ajsv1.NotificationSettings{
		SlackSet: true, SlackHost: "hooks.slack.com",
		Events: []string{"run_late", "run_failed", "calendar_coverage_ending"}, UpdatedAt: at(0),
	}
	goldenNotificationsFiltered = &ajsv1.NotificationSettings{
		SlackSet: true, SlackHost: "hooks.slack.com",
		Events: []string{"run_failed"}, Jobs: []string{"nightly-digest", "weekly-report"}, UpdatedAt: at(0),
	}
	goldenSchedule = &ajsv1.JobSchedule{
		JobName: "digest", JobVersion: 3, Timezone: "America/Sao_Paulo", Calendar: "br",
		BusinessDay: &ajsv1.BusinessDay{N: 1, At: "10:00"},
		Description: "1st business day of the month at 10:00 (America/Sao_Paulo, calendar br)",
		NextRunTimes: []*timestamppb.Timestamp{
			timestamppb.New(time.Date(2026, 12, 1, 13, 0, 0, 0, time.UTC)),
			timestamppb.New(time.Date(2027, 1, 4, 13, 0, 0, 0, time.UTC)),
			timestamppb.New(time.Date(2027, 2, 1, 13, 0, 0, 0, time.UTC)),
			timestamppb.New(time.Date(2027, 3, 1, 13, 0, 0, 0, time.UTC)),
		},
		CoverageWarning: "calendar br has holidays only through 2026-12-31; runs after that ignore holidays",
	}
	goldenVersion = &ajsv1.JobVersion{
		JobName: "digest", Version: 3, CodeRef: "registry.example/jobs:3",
		SpecDigest: "sha256:0000000000000000000000000000000000000000000000000000000000000000", CreatedAt: at(0),
	}
)

func at(d time.Duration) *timestamppb.Timestamp { return timestamppb.New(goldenT0.Add(d)) }

func ptrInt32(v int32) *int32 { return &v }

func mustStruct(m map[string]any) *structpb.Struct {
	s, err := structpb.NewStruct(m)
	if err != nil {
		panic(err)
	}
	return s
}

// TestGoldenOutput renders every output format from fixed data and compares
// it with testdata/golden. Run with -update to rewrite the files.
func TestGoldenOutput(t *testing.T) {
	runs := runsView{Runs: []runView{runFromProto(goldenRunning), runFromProto(goldenRun)}, NextPageToken: "page-2"}
	lateRuns := runsView{Runs: []runView{runFromProto(goldenLateRunning), runFromProto(goldenLateDone)}}
	lateStatus := statusFromProto(goldenLateRunning, nil, nil)
	lateDoneStatus := statusFromProto(goldenLateDone, nil, nil)
	status := statusFromProto(goldenRun, goldenTaskRuns, goldenUsage)
	expl := explain.FromProto(goldenRun, goldenTaskRuns)
	deploy := deployFromProto(goldenVersion, nil)
	deploySched := deployFromProto(goldenVersion, goldenSchedule)
	unavailable := deployFromProto(goldenVersion, &ajsv1.JobSchedule{Timezone: "UTC", Description: "Every day at 05:00 (UTC)", NextRunTimesUnavailable: true})
	deployPaused := deployFromProto(goldenVersion, &ajsv1.JobSchedule{
		Timezone: goldenSchedule.GetTimezone(), Description: goldenSchedule.GetDescription(),
		NextRunTimes: goldenSchedule.GetNextRunTimes(), Paused: true, PauseNote: "waiting for sign-off",
	})
	var logs []logView
	for _, l := range goldenLogs {
		logs = append(logs, logFromProto(l))
	}
	const (
		decRun = "0b7f3f4e-8f3a-4c1e-9d55-2a0f6b1c2d3e"
		ours   = "0190a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b"
		theirs = "0190a1b2-c3d4-7e5f-8a9b-ffffffffffff"
	)
	decided := func(status ajsv1.ApprovalStatus, requestID, comment string) *ajsv1.Approval {
		return &ajsv1.Approval{
			TaskId: "review", Status: status, Message: "Publish the synthetic digest?", RequestedAt: at(time.Second),
			OnTimeout: "reject", DecidedBy: "release bot", DecidedByTokenId: "7d3c1b2a-0e9f-4a8b-9c7d-6e5f4a3b2c1d",
			DecidedAt: at(2 * time.Minute), Comment: comment, RequestId: requestID,
		}
	}
	approved := decisionFromProto(decRun, "review", "approve", ours,
		decided(ajsv1.ApprovalStatus_APPROVAL_STATUS_APPROVED, ours, "numbers checked"))
	rejected := decisionFromProto(decRun, "review", "reject", ours,
		decided(ajsv1.ApprovalStatus_APPROVAL_STATUS_REJECTED, ours, "totals look wrong"))
	lost := decisionFromProto(decRun, "review", "approve", ours,
		decided(ajsv1.ApprovalStatus_APPROVAL_STATUS_REJECTED, theirs, "totals look wrong"))
	submitted := decisionFromProto(decRun, "review", "approve", ours, nil)
	submitted.Note = "reading the outcome needs scope read"

	sent := eventSendFromProto(&ajsv1.SendEventResponse{
		EventId:     "0190a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5c",
		DeliveredTo: []string{decRun, "5c2d8e1a-3b4f-4a6d-8e9f-0a1b2c3d4e5f"},
	})
	sentNone := eventSendFromProto(&ajsv1.SendEventResponse{EventId: "0190a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5c"})
	// 13:00 UTC is 10:00 in this zone.
	brt := time.FixedZone("BRT", -3*3600)
	eventStart := time.Date(2026, 12, 1, 13, 0, 0, 0, time.UTC)
	waitStatus := statusFromProto(goldenRunning, []*ajsv1.TaskRun{
		{TaskId: "close", Attempt: 1, Status: ajsv1.TaskRunStatus_TASK_RUN_STATUS_RUNNING, StartedAt: timestamppb.New(eventStart)},
	}, nil)
	waitStatus.setEventWaits([]*ajsv1.EventWait{{
		TaskId: "close", Name: "month_end_close", Status: ajsv1.EventWaitStatus_EVENT_WAIT_STATUS_WAITING,
		Since: timestamppb.New(eventStart), StartedAt: timestamppb.New(eventStart), Deadline: timestamppb.New(eventStart.Add(10 * time.Hour)),
	}, {
		TaskId: "earlier", Name: "month_end_close", Status: ajsv1.EventWaitStatus_EVENT_WAIT_STATUS_RECEIVED,
		Since: timestamppb.New(eventStart), StartedAt: timestamppb.New(eventStart), Deadline: timestamppb.New(eventStart.Add(10 * time.Hour)),
		ReceivedAt: timestamppb.New(eventStart.Add(time.Hour)), EventId: "0190a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5c",
	}}, brt)

	tests := []struct {
		name  string
		human func(*bytes.Buffer)
		json  any
	}{
		{"runs", func(b *bytes.Buffer) { writeRuns(b, runs) }, runs},
		{"runs_late", func(b *bytes.Buffer) { writeRuns(b, lateRuns) }, lateRuns},
		{"runs_empty", func(b *bytes.Buffer) { writeRuns(b, runsView{Runs: []runView{}}) }, runsView{Runs: []runView{}}},
		{"status", func(b *bytes.Buffer) { writeStatus(b, status) }, status},
		{"status_no_tasks", func(b *bytes.Buffer) { writeStatus(b, statusFromProto(goldenRunning, nil, nil)) }, statusFromProto(goldenRunning, nil, nil)},
		{"status_late", func(b *bytes.Buffer) { writeStatus(b, lateStatus) }, lateStatus},
		{"status_late_finished", func(b *bytes.Buffer) { writeStatus(b, lateDoneStatus) }, lateDoneStatus},
		{"explain", func(b *bytes.Buffer) { writeExplanation(b, expl) }, expl},
		{"explain_running", func(b *bytes.Buffer) {
			writeExplanation(b, explain.FromProto(goldenRunning, nil))
		}, explain.FromProto(goldenRunning, nil)},
		{"deploy", func(b *bytes.Buffer) { writeDeploy(b, deploy) }, deploy},
		{"deploy_paused", func(b *bytes.Buffer) { writeDeploy(b, deployPaused) }, deployPaused},
		{"deploy_schedule", func(b *bytes.Buffer) { writeDeploy(b, deploySched) }, deploySched},
		{"deploy_schedule_unavailable", func(b *bytes.Buffer) { writeDeploy(b, unavailable) }, nil},
		{"calendar_show", func(b *bytes.Buffer) { writeCalendar(b, calendarFromProto(goldenCalendar), true) }, calendarFromProto(goldenCalendar)},
		{"calendar_list", func(b *bytes.Buffer) {
			writeCalendars(b, calendarsView{Calendars: []calendarView{calendarFromProto(goldenCalendar), calendarFromProto(goldenCalendarNew)}})
		}, nil},
		{"notifications_show", func(b *bytes.Buffer) { writeNotifications(b, notificationsFromProto(goldenNotifications)) }, notificationsFromProto(goldenNotifications)},
		{"notifications_show_filtered", func(b *bytes.Buffer) {
			writeNotifications(b, notificationsFromProto(goldenNotificationsFiltered))
		}, notificationsFromProto(goldenNotificationsFiltered)},
		{"notifications_show_not_set", func(b *bytes.Buffer) {
			writeNotifications(b, notificationsFromProto(&ajsv1.NotificationSettings{}))
		}, notificationsFromProto(&ajsv1.NotificationSettings{})},
		{"notifications_test", func(b *bytes.Buffer) { writeTestNotification(b, testNotificationView{SlackStatus: 200}) }, testNotificationView{SlackStatus: 200}},
		{"approve", func(b *bytes.Buffer) { writeDecision(b, approved) }, approved},
		{"reject", func(b *bytes.Buffer) { writeDecision(b, rejected) }, rejected},
		{"approve_lost", func(b *bytes.Buffer) { writeDecision(b, lost) }, lost},
		{"approve_submitted", func(b *bytes.Buffer) { writeDecision(b, submitted) }, submitted},
		{"event_send", func(b *bytes.Buffer) { writeEventSend(b, sent) }, sent},
		{"event_send_none", func(b *bytes.Buffer) { writeEventSend(b, sentNone) }, sentNone},
		{"status_event_wait", func(b *bytes.Buffer) { writeStatus(b, waitStatus) }, waitStatus},
		{"logs", func(b *bytes.Buffer) {
			for _, l := range logs {
				writeLog(b, l)
			}
		}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var human bytes.Buffer
			tt.human(&human)
			compareGolden(t, tt.name+".txt", human.Bytes())
			if tt.json != nil {
				b, err := json.MarshalIndent(tt.json, "", "  ")
				if err != nil {
					t.Fatal(err)
				}
				compareGolden(t, tt.name+".json", append(b, '\n'))
			}
		})
	}

	// --json logs are JSON Lines.
	var lines bytes.Buffer
	for _, l := range logs {
		b, err := json.Marshal(l)
		if err != nil {
			t.Fatal(err)
		}
		lines.Write(append(b, '\n'))
	}
	compareGolden(t, "logs.jsonl", lines.Bytes())
}

func compareGolden(t *testing.T, name string, got []byte) {
	t.Helper()
	path := filepath.Join("testdata", "golden", name)
	if *update {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v (run go test ./internal/cli -run TestGoldenOutput -update)", path, err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("%s differs from the golden file:\n--- got ---\n%s\n--- want ---\n%s", name, got, want)
	}
}
