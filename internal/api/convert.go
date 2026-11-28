package api

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/auth"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/explain"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/runs"
)

func ts(t time.Time) *timestamppb.Timestamp { return timestamppb.New(t) }

func optTS(t pgtype.Timestamptz) *timestamppb.Timestamp {
	if !t.Valid {
		return nil
	}
	return timestamppb.New(t.Time)
}

func jsonToStruct(b []byte) (*structpb.Struct, error) {
	s := &structpb.Struct{}
	if err := protojson.Unmarshal(b, s); err != nil {
		return nil, fmt.Errorf("decode stored json: %w", err)
	}
	return s, nil
}

func jobToProto(j db.Job) *ajsv1.Job {
	return &ajsv1.Job{
		Name:          j.Name,
		LatestVersion: j.LatestVersion,
		CreatedAt:     ts(j.CreatedAt),
		UpdatedAt:     ts(j.UpdatedAt),
	}
}

func versionToProto(jobName string, v db.JobVersion) (*ajsv1.JobVersion, error) {
	spec, err := jsonToStruct(v.Spec)
	if err != nil {
		return nil, err
	}
	return &ajsv1.JobVersion{
		JobName:    jobName,
		Version:    v.Version,
		Spec:       spec,
		CodeRef:    v.CodeRef,
		SpecDigest: hex.EncodeToString(v.SpecDigest),
		CreatedAt:  ts(v.CreatedAt),
	}, nil
}

var runStatusToProto = map[string]ajsv1.RunStatus{
	runs.StatusPending:    ajsv1.RunStatus_RUN_STATUS_PENDING,
	runs.StatusRunning:    ajsv1.RunStatus_RUN_STATUS_RUNNING,
	runs.StatusCancelling: ajsv1.RunStatus_RUN_STATUS_CANCELLING,
	runs.StatusSucceeded:  ajsv1.RunStatus_RUN_STATUS_SUCCEEDED,
	runs.StatusFailed:     ajsv1.RunStatus_RUN_STATUS_FAILED,
	runs.StatusCancelled:  ajsv1.RunStatus_RUN_STATUS_CANCELLED,
}

var runStatusFromProto = func() map[ajsv1.RunStatus]string {
	m := map[ajsv1.RunStatus]string{}
	for k, v := range runStatusToProto {
		m[v] = k
	}
	return m
}()

var runTriggerToProto = map[string]ajsv1.RunTrigger{
	runs.TriggerManual:   ajsv1.RunTrigger_RUN_TRIGGER_MANUAL,
	runs.TriggerSchedule: ajsv1.RunTrigger_RUN_TRIGGER_SCHEDULE,
	runs.TriggerWebhook:  ajsv1.RunTrigger_RUN_TRIGGER_WEBHOOK,
	runs.TriggerAgent:    ajsv1.RunTrigger_RUN_TRIGGER_AGENT,
	runs.TriggerAPI:      ajsv1.RunTrigger_RUN_TRIGGER_API,
}

var runTriggerFromProto = func() map[ajsv1.RunTrigger]string {
	m := map[ajsv1.RunTrigger]string{}
	for k, v := range runTriggerToProto {
		m[v] = k
	}
	return m
}()

var taskStatusToProto = map[string]ajsv1.TaskRunStatus{
	"pending":   ajsv1.TaskRunStatus_TASK_RUN_STATUS_PENDING,
	"running":   ajsv1.TaskRunStatus_TASK_RUN_STATUS_RUNNING,
	"succeeded": ajsv1.TaskRunStatus_TASK_RUN_STATUS_SUCCEEDED,
	"failed":    ajsv1.TaskRunStatus_TASK_RUN_STATUS_FAILED,
	"cancelled": ajsv1.TaskRunStatus_TASK_RUN_STATUS_CANCELLED,
	"skipped":   ajsv1.TaskRunStatus_TASK_RUN_STATUS_SKIPPED,
	"waiting":   ajsv1.TaskRunStatus_TASK_RUN_STATUS_WAITING,
}

var approvalStatusToProto = map[string]ajsv1.ApprovalStatus{
	runs.ApprovalWaiting:   ajsv1.ApprovalStatus_APPROVAL_STATUS_WAITING,
	runs.ApprovalApproved:  ajsv1.ApprovalStatus_APPROVAL_STATUS_APPROVED,
	runs.ApprovalRejected:  ajsv1.ApprovalStatus_APPROVAL_STATUS_REJECTED,
	runs.ApprovalTimedOut:  ajsv1.ApprovalStatus_APPROVAL_STATUS_TIMED_OUT,
	runs.ApprovalCancelled: ajsv1.ApprovalStatus_APPROVAL_STATUS_CANCELLED,
}

// picoPerUSD is the number of pico-USD in one USD.
const picoPerUSD = 1_000_000_000_000

// formatUSD writes a pico-USD amount as an exact decimal USD string, with no
// trailing zeros: 67_500_000 is "0.0000675", 3*picoPerUSD is "3".
func formatUSD(pusd int64) string {
	sign := ""
	if pusd < 0 {
		sign, pusd = "-", -pusd
	}
	whole, frac := pusd/picoPerUSD, pusd%picoPerUSD
	if frac == 0 {
		return sign + strconv.FormatInt(whole, 10)
	}
	f := strings.TrimRight(fmt.Sprintf("%012d", frac), "0")
	return sign + strconv.FormatInt(whole, 10) + "." + f
}

func usageToProto(in, out, cost int64, complete bool) *ajsv1.Usage {
	return &ajsv1.Usage{
		InputTokens: in, OutputTokens: out, CostPusd: cost, CostUsd: formatUSD(cost), CostComplete: complete,
	}
}

func approvalToProto(a db.Approval) *ajsv1.Approval {
	out := &ajsv1.Approval{
		TaskId:      a.TaskID,
		Status:      approvalStatusToProto[a.Status],
		Message:     a.Message,
		RequestedAt: ts(a.RequestedAt),
		ExpiresAt:   optTS(a.ExpiresAt),
		OnTimeout:   a.OnTimeout,
		DecidedBy:   a.DecidedByName.String,
		DecidedAt:   optTS(a.DecidedAt),
		Comment:     a.Comment.String,
		RequestId:   a.RequestID.String,
	}
	if a.DecidedByTokenID != nil {
		out.DecidedByTokenId = a.DecidedByTokenID.String()
	}
	return out
}

var eventWaitStatusToProto = map[string]ajsv1.EventWaitStatus{
	runs.EventWaiting:   ajsv1.EventWaitStatus_EVENT_WAIT_STATUS_WAITING,
	runs.EventReceived:  ajsv1.EventWaitStatus_EVENT_WAIT_STATUS_RECEIVED,
	runs.EventTimedOut:  ajsv1.EventWaitStatus_EVENT_WAIT_STATUS_TIMED_OUT,
	runs.EventCancelled: ajsv1.EventWaitStatus_EVENT_WAIT_STATUS_CANCELLED,
}

func eventWaitToProto(w db.ListRunEventWaitsRow) *ajsv1.EventWait {
	out := &ajsv1.EventWait{
		TaskId:     w.TaskID,
		Name:       w.Name,
		Status:     eventWaitStatusToProto[w.Status],
		Since:      ts(w.Since),
		StartedAt:  ts(w.StartedAt),
		Deadline:   ts(w.Deadline),
		ReceivedAt: optTS(w.ReceivedAt),
	}
	if w.EventID != nil {
		out.EventId = w.EventID.String()
	}
	return out
}

// runRow is the shape shared by GetRunRow and ListRunsRow.
type runRow struct {
	db.Run
	JobName    string
	JobVersion int32
}

func fromGetRow(r db.GetRunRow) runRow {
	return runRow{Run: db.Run{
		ID: r.ID, NamespaceID: r.NamespaceID, JobID: r.JobID, JobVersionID: r.JobVersionID, Status: r.Status,
		Inputs: r.Inputs, WorkflowID: r.WorkflowID, TemporalRunID: r.TemporalRunID, StartAttempts: r.StartAttempts,
		LastStartAttemptAt: r.LastStartAttemptAt, CancelRequestedAt: r.CancelRequestedAt, LastCheckedAt: r.LastCheckedAt,
		CreatedAt: r.CreatedAt, StartedAt: r.StartedAt, FinishedAt: r.FinishedAt, Error: r.Error,
		TriggeredBy: r.TriggeredBy, RetryOfRunID: r.RetryOfRunID, RetryFromTaskID: r.RetryFromTaskID, LateAt: r.LateAt,
	}, JobName: r.JobName, JobVersion: r.JobVersion}
}

func fromListRow(r db.ListRunsRow) runRow {
	return runRow{Run: db.Run{
		ID: r.ID, NamespaceID: r.NamespaceID, JobID: r.JobID, JobVersionID: r.JobVersionID, Status: r.Status,
		Inputs: r.Inputs, WorkflowID: r.WorkflowID, TemporalRunID: r.TemporalRunID, StartAttempts: r.StartAttempts,
		LastStartAttemptAt: r.LastStartAttemptAt, CancelRequestedAt: r.CancelRequestedAt, LastCheckedAt: r.LastCheckedAt,
		CreatedAt: r.CreatedAt, StartedAt: r.StartedAt, FinishedAt: r.FinishedAt, Error: r.Error,
		TriggeredBy: r.TriggeredBy, RetryOfRunID: r.RetryOfRunID, RetryFromTaskID: r.RetryFromTaskID, LateAt: r.LateAt,
	}, JobName: r.JobName, JobVersion: r.JobVersion}
}

// runToProto builds a Run; now is the clock for late_by of a run still going.
func runToProto(r runRow, now time.Time) (*ajsv1.Run, error) {
	inputs, err := jsonToStruct(r.Inputs)
	if err != nil {
		return nil, err
	}
	out := &ajsv1.Run{
		Id:                r.ID.String(),
		JobName:           r.JobName,
		JobVersion:        r.JobVersion,
		Status:            runStatusToProto[r.Status],
		Inputs:            inputs,
		WorkflowId:        r.WorkflowID,
		CreatedAt:         ts(r.CreatedAt),
		StartedAt:         optTS(r.StartedAt),
		FinishedAt:        optTS(r.FinishedAt),
		CancelRequestedAt: optTS(r.CancelRequestedAt),
		Error:             r.Error.String,
		Trigger:           runTriggerToProto[r.TriggeredBy],
		RetryFromTaskId:   r.RetryFromTaskID.String,
	}
	if r.RetryOfRunID != nil {
		out.RetryOfRunId = r.RetryOfRunID.String()
	}
	if by, late := runs.LateDuration(r.LateAt, r.FinishedAt, now); late {
		out.LateAt = optTS(r.LateAt)
		out.LateBy = durationpb.New(by)
	}
	return out, nil
}

func taskRunToProto(t db.TaskRun) (*ajsv1.TaskRun, error) {
	out := &ajsv1.TaskRun{
		TaskId:     t.TaskID,
		Attempt:    t.Attempt,
		Status:     taskStatusToProto[t.Status],
		StartedAt:  optTS(t.StartedAt),
		FinishedAt: optTS(t.FinishedAt),
		Error:      t.Error.String,
		ErrorType:  t.ErrorType.String,
		Model:      t.Model.String,
		Provider:   t.Provider.String,
	}
	if t.ReusedFromRunID != nil {
		out.ReusedFromRunId = t.ReusedFromRunID.String()
	}
	if t.LlmCalls != nil {
		out.Usage = usageToProto(t.InputTokens, t.OutputTokens, t.CostPusd.Int64, t.CostComplete)
	}
	if len(t.Outputs) > 0 {
		outputs, err := jsonToStruct(t.Outputs)
		if err != nil {
			return nil, err
		}
		out.Outputs = outputs
	}
	if len(t.Inputs) > 0 {
		inputs, err := redactedInputs(t.Inputs)
		if err != nil {
			return nil, err
		}
		out.Inputs = inputs
	}
	return out, nil
}

// redactedInputs decodes a task attempt's recorded inputs and redacts them
// like the failure explanation does. JSON null decodes to no inputs.
func redactedInputs(raw []byte) (*structpb.Struct, error) {
	var args map[string]any
	if err := json.Unmarshal(raw, &args); err != nil {
		return nil, fmt.Errorf("decode task inputs: %w", err)
	}
	if args == nil {
		return nil, nil
	}
	s, err := structpb.NewStruct(explain.RedactMap(args))
	if err != nil {
		return nil, fmt.Errorf("encode task inputs: %w", err)
	}
	return s, nil
}

var scopeToProto = map[auth.Scope]ajsv1.Scope{
	auth.ScopeRead:    ajsv1.Scope_SCOPE_READ,
	auth.ScopeRun:     ajsv1.Scope_SCOPE_RUN,
	auth.ScopeApprove: ajsv1.Scope_SCOPE_APPROVE,
	auth.ScopeAdmin:   ajsv1.Scope_SCOPE_ADMIN,
}

var scopeFromProto = func() map[ajsv1.Scope]auth.Scope {
	m := map[ajsv1.Scope]auth.Scope{}
	for k, v := range scopeToProto {
		m[v] = k
	}
	return m
}()

func tokenToProto(t db.ApiToken) *ajsv1.Token {
	scopes := make([]ajsv1.Scope, 0, len(t.Scopes))
	for _, s := range t.Scopes {
		scopes = append(scopes, scopeToProto[auth.Scope(s)])
	}
	return &ajsv1.Token{
		Id:         t.ID.String(),
		Name:       t.Name,
		Scopes:     scopes,
		CreatedAt:  ts(t.CreatedAt),
		LastUsedAt: optTS(t.LastUsedAt),
		RevokedAt:  optTS(t.RevokedAt),
	}
}
