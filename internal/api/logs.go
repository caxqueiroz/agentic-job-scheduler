package api

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5/pgtype"
	"google.golang.org/protobuf/types/known/timestamppb"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1/ajsv1connect"
	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/orchestrator"
)

// Limits of one AppendTaskLogs call.
const (
	maxLogLinesPerCall = 500
	maxLogBytesPerCall = 1 << 20
	maxLogMessageBytes = 8 << 10
	maxTaskIDLength    = 200
	truncatedMarker    = " …[truncated]"
)

// LogStore stores task log lines. *db.Queries implements it; object storage
// can replace it later.
type LogStore interface {
	AppendTaskLogs(ctx context.Context, arg db.AppendTaskLogsParams) (int64, error)
	ListTaskLogs(ctx context.Context, arg db.ListTaskLogsParams) ([]db.TaskLog, error)
	// ListLastTaskLogs returns the last lines of one attempt, newest first.
	ListLastTaskLogs(ctx context.Context, arg db.ListLastTaskLogsParams) ([]db.TaskLog, error)
}

// WorkerServer implements ajs.v1.WorkerService.
type WorkerServer struct{ *handlers }

var _ ajsv1connect.WorkerServiceHandler = (*WorkerServer)(nil)

// GetTaskQueue returns the task queue of a job in the caller's namespace.
// The job need not be deployed yet, so a worker can start first.
func (s *WorkerServer) GetTaskQueue(ctx context.Context, req *connect.Request[ajsv1.GetTaskQueueRequest]) (*connect.Response[ajsv1.GetTaskQueueResponse], error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	if err := validJobName(req.Msg.GetJobName()); err != nil {
		return nil, err
	}
	queue := s.taskQueueOverride
	if queue == "" {
		queue = orchestrator.TaskQueueFor(p.NamespaceID.String(), req.Msg.GetJobName())
	}
	return connect.NewResponse(&ajsv1.GetTaskQueueResponse{TaskQueue: queue}), nil
}

// logLineRow is one element of the JSON array AppendTaskLogs stores.
type logLineRow struct {
	Seq      int64     `json:"seq"`
	LoggedAt time.Time `json:"logged_at"`
	Level    string    `json:"level"`
	Message  string    `json:"message"`
}

var logLevelToDB = map[ajsv1.LogLevel]string{
	ajsv1.LogLevel_LOG_LEVEL_UNSPECIFIED: "info",
	ajsv1.LogLevel_LOG_LEVEL_DEBUG:       "debug",
	ajsv1.LogLevel_LOG_LEVEL_INFO:        "info",
	ajsv1.LogLevel_LOG_LEVEL_WARN:        "warn",
	ajsv1.LogLevel_LOG_LEVEL_ERROR:       "error",
}

var logLevelToProto = map[string]ajsv1.LogLevel{
	"debug": ajsv1.LogLevel_LOG_LEVEL_DEBUG,
	"info":  ajsv1.LogLevel_LOG_LEVEL_INFO,
	"warn":  ajsv1.LogLevel_LOG_LEVEL_WARN,
	"error": ajsv1.LogLevel_LOG_LEVEL_ERROR,
}

// AppendTaskLogs stores log lines of one task attempt of a run in the
// caller's namespace. Message content is never logged.
func (s *WorkerServer) AppendTaskLogs(ctx context.Context, req *connect.Request[ajsv1.AppendTaskLogsRequest]) (*connect.Response[ajsv1.AppendTaskLogsResponse], error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	m := req.Msg
	runID, err := parseRunID(m.GetRunId())
	if err != nil {
		return nil, err
	}
	itemIndex, err := taskAttempt(m.GetTaskId(), m.ItemIndex, m.GetAttempt())
	if err != nil {
		return nil, err
	}
	if len(m.GetLines()) > maxLogLinesPerCall {
		return nil, invalidArgument("at most %d lines per call, got %d", maxLogLinesPerCall, len(m.GetLines()))
	}
	rows := make([]logLineRow, 0, len(m.GetLines()))
	total := 0
	for i, l := range m.GetLines() {
		total += len(l.GetMessage())
		if total > maxLogBytesPerCall {
			return nil, invalidArgument("messages exceed %d bytes per call", maxLogBytesPerCall)
		}
		if l.GetSeq() < 0 {
			return nil, invalidArgument("lines[%d].seq must not be negative", i)
		}
		level, ok := logLevelToDB[l.GetLevel()]
		if !ok {
			return nil, invalidArgument("lines[%d].level: unknown level %v", i, l.GetLevel())
		}
		at := time.Now()
		if l.GetTime() != nil {
			if err := l.GetTime().CheckValid(); err != nil {
				return nil, invalidArgument("lines[%d].time: %v", i, err)
			}
			at = l.GetTime().AsTime()
		}
		rows = append(rows, logLineRow{Seq: l.GetSeq(), LoggedAt: at, Level: level, Message: cleanMessage(l.GetMessage())})
	}
	if _, err := (&RunServer{s.handlers}).getRun(ctx, p.NamespaceID, runID); err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return connect.NewResponse(&ajsv1.AppendTaskLogsResponse{}), nil
	}
	lines, err := json.Marshal(rows)
	if err != nil {
		return nil, s.internalError(ctx, "encode log lines failed", err)
	}
	n, err := s.logs.AppendTaskLogs(ctx, db.AppendTaskLogsParams{
		NamespaceID: p.NamespaceID, RunID: runID, TaskID: m.GetTaskId(), ItemIndex: itemIndex,
		Attempt: m.GetAttempt(), Lines: lines,
	})
	if err != nil {
		return nil, s.internalError(ctx, "append task logs failed", err)
	}
	return connect.NewResponse(&ajsv1.AppendTaskLogsResponse{Appended: int32(n)}), nil
}

// taskAttempt validates a task attempt's identity and returns its item index
// as a nullable integer.
func taskAttempt(taskID string, itemIndex *int32, attempt int32) (pgtype.Int4, error) {
	if taskID == "" || len(taskID) > maxTaskIDLength {
		return pgtype.Int4{}, invalidArgument("task_id must be 1 to %d bytes", maxTaskIDLength)
	}
	if attempt < 1 {
		return pgtype.Int4{}, invalidArgument("attempt must be at least 1")
	}
	return optItemIndex(itemIndex)
}

func optItemIndex(itemIndex *int32) (pgtype.Int4, error) {
	if itemIndex == nil {
		return pgtype.Int4{}, nil
	}
	if *itemIndex < 0 {
		return pgtype.Int4{}, invalidArgument("item_index must not be negative")
	}
	return pgtype.Int4{Int32: *itemIndex, Valid: true}, nil
}

// cleanMessage makes a message storable: Postgres text cannot hold NUL, and
// long messages are cut at a rune boundary and marked.
func cleanMessage(msg string) string {
	msg = strings.ReplaceAll(msg, "\x00", "�")
	if len(msg) <= maxLogMessageBytes {
		return msg
	}
	cut := maxLogMessageBytes - len(truncatedMarker)
	for cut > 0 && !utf8.RuneStart(msg[cut]) {
		cut--
	}
	return msg[:cut] + truncatedMarker
}

// ListTaskLogs returns log lines of a run in the caller's namespace.
func (s *RunServer) ListTaskLogs(ctx context.Context, req *connect.Request[ajsv1.ListTaskLogsRequest]) (*connect.Response[ajsv1.ListTaskLogsResponse], error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	m := req.Msg
	runID, err := parseRunID(m.GetRunId())
	if err != nil {
		return nil, err
	}
	size, err := pageSize(m.GetPageSize())
	if err != nil {
		return nil, err
	}
	c, has, err := decodeCursor(m.GetPageToken())
	if err != nil {
		return nil, err
	}
	params := db.ListTaskLogsParams{
		NamespaceID: p.NamespaceID, RunID: runID, RowLimit: size + 1, HasCursor: has,
		CursorTaskID: c.Name, CursorItemIndex: c.Item, CursorAttempt: c.Attempt, CursorSeq: c.Seq,
	}
	if m.GetTaskId() != "" {
		params.TaskID = pgtype.Text{String: m.GetTaskId(), Valid: true}
	}
	if params.ItemIndex, err = optItemIndex(m.ItemIndex); err != nil {
		return nil, err
	}
	switch {
	case m.GetAttempt() < 0:
		return nil, invalidArgument("attempt must not be negative")
	case m.GetAttempt() > 0:
		params.Attempt = pgtype.Int4{Int32: m.GetAttempt(), Valid: true}
	}
	if _, err := s.getRun(ctx, p.NamespaceID, runID); err != nil {
		return nil, err
	}
	rows, err := s.logs.ListTaskLogs(ctx, params)
	if err != nil {
		return nil, s.internalError(ctx, "list task logs failed", err)
	}
	resp := &ajsv1.ListTaskLogsResponse{Logs: []*ajsv1.TaskLog{}}
	if int32(len(rows)) > size {
		rows = rows[:size]
		last := rows[len(rows)-1]
		item := int32(-1)
		if last.ItemIndex.Valid {
			item = last.ItemIndex.Int32
		}
		resp.NextPageToken = encodeCursor(cursor{Name: last.TaskID, Item: item, Attempt: last.Attempt, Seq: last.Seq})
	}
	for _, r := range rows {
		resp.Logs = append(resp.Logs, taskLogToProto(r))
	}
	return connect.NewResponse(resp), nil
}

func taskLogToProto(r db.TaskLog) *ajsv1.TaskLog {
	out := &ajsv1.TaskLog{
		TaskId: r.TaskID, Attempt: r.Attempt, TaskRowId: r.TaskID,
		Line: &ajsv1.LogLine{
			Seq: r.Seq, Time: timestamppb.New(r.LoggedAt), Level: logLevelToProto[r.Level], Message: r.Message,
		},
	}
	if r.ItemIndex.Valid {
		idx := r.ItemIndex.Int32
		out.ItemIndex = &idx
		out.TaskRowId = fmt.Sprintf("%s[%d]", r.TaskID, idx)
	}
	return out
}
