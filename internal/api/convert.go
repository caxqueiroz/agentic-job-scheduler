package api

import (
	"encoding/hex"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/auth"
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
		TriggeredBy: r.TriggeredBy,
	}, JobName: r.JobName, JobVersion: r.JobVersion}
}

func fromListRow(r db.ListRunsRow) runRow {
	return runRow{Run: db.Run{
		ID: r.ID, NamespaceID: r.NamespaceID, JobID: r.JobID, JobVersionID: r.JobVersionID, Status: r.Status,
		Inputs: r.Inputs, WorkflowID: r.WorkflowID, TemporalRunID: r.TemporalRunID, StartAttempts: r.StartAttempts,
		LastStartAttemptAt: r.LastStartAttemptAt, CancelRequestedAt: r.CancelRequestedAt, LastCheckedAt: r.LastCheckedAt,
		CreatedAt: r.CreatedAt, StartedAt: r.StartedAt, FinishedAt: r.FinishedAt, Error: r.Error,
		TriggeredBy: r.TriggeredBy,
	}, JobName: r.JobName, JobVersion: r.JobVersion}
}

func runToProto(r runRow) (*ajsv1.Run, error) {
	inputs, err := jsonToStruct(r.Inputs)
	if err != nil {
		return nil, err
	}
	return &ajsv1.Run{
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
	}, nil
}

func taskRunToProto(t db.TaskRun) (*ajsv1.TaskRun, error) {
	out := &ajsv1.TaskRun{
		TaskId:     t.TaskID,
		Attempt:    t.Attempt,
		Status:     taskStatusToProto[t.Status],
		StartedAt:  optTS(t.StartedAt),
		FinishedAt: optTS(t.FinishedAt),
		Error:      t.Error.String,
	}
	if len(t.Outputs) > 0 {
		outputs, err := jsonToStruct(t.Outputs)
		if err != nil {
			return nil, err
		}
		out.Outputs = outputs
	}
	return out, nil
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
