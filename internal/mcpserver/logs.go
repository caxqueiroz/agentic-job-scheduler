package mcpserver

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"regexp"
	"strconv"

	"connectrpc.com/connect"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
)

// fanOutRE matches a fan-out task row ID such as "fetch[2]".
var fanOutRE = regexp.MustCompile(`^(.+)\[(0|[1-9][0-9]{0,8})\]$`)

// splitTaskRowID splits a task ID as get_run shows it into the spec task ID
// and, for a fan-out item, its index.
func splitTaskRowID(id string) (string, *int32) {
	m := fanOutRE.FindStringSubmatch(id)
	if m == nil {
		return id, nil
	}
	n, err := strconv.ParseInt(m[2], 10, 32)
	if err != nil {
		return id, nil
	}
	idx := int32(n)
	return m[1], &idx
}

// logCursor is the page token of get_task_logs. It pins the attempt the
// first page resolved, so continuing never switches to a newer attempt, and
// wraps the API's own page token.
type logCursor struct {
	Attempt  int32  `json:"a"`
	APIToken string `json:"t"`
}

func (c logCursor) encode() string {
	b, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(b)
}

func decodeLogCursor(token string) (logCursor, error) {
	bad := invalidArgument("page_token: not a next_page_token from get_task_logs")
	b, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return logCursor{}, bad
	}
	var c logCursor
	if err := json.Unmarshal(b, &c); err != nil || c.Attempt < 1 || c.APIToken == "" {
		return logCursor{}, bad
	}
	return c, nil
}

var logLevelNames = map[ajsv1.LogLevel]string{
	ajsv1.LogLevel_LOG_LEVEL_DEBUG: "debug",
	ajsv1.LogLevel_LOG_LEVEL_INFO:  "info",
	ajsv1.LogLevel_LOG_LEVEL_WARN:  "warning",
	ajsv1.LogLevel_LOG_LEVEL_ERROR: "error",
}

func logLevelName(l ajsv1.LogLevel) string {
	if n, ok := logLevelNames[l]; ok {
		return n
	}
	return "info"
}

// getTaskLogs returns one page of the log lines of one task attempt.
func (s *Server) getTaskLogs(ctx context.Context, in GetTaskLogsInput) (GetTaskLogsOutput, error) {
	attempt := in.Attempt
	apiToken := ""
	if in.PageToken != "" {
		c, err := decodeLogCursor(in.PageToken)
		if err != nil {
			return GetTaskLogsOutput{}, err
		}
		if attempt != 0 && attempt != c.Attempt {
			return GetTaskLogsOutput{}, invalidArgument("attempt: page_token continues attempt %d, not %d; omit attempt or start again without page_token", c.Attempt, attempt)
		}
		attempt, apiToken = c.Attempt, c.APIToken
	}
	if attempt == 0 {
		latest, err := s.latestAttempt(ctx, in.RunID, in.TaskID)
		if err != nil {
			return GetTaskLogsOutput{}, err
		}
		attempt = latest
	}
	limit := in.Limit
	if limit == 0 {
		limit = defaultLogLines
	}
	taskID, item := splitTaskRowID(in.TaskID)
	resp, err := s.runs.ListTaskLogs(ctx, connect.NewRequest(&ajsv1.ListTaskLogsRequest{
		RunId: in.RunID, TaskId: taskID, ItemIndex: item, Attempt: attempt, PageSize: limit, PageToken: apiToken,
	}))
	if err != nil {
		return GetTaskLogsOutput{}, fromAPI("list task logs", err)
	}
	out := GetTaskLogsOutput{
		RunID: in.RunID, TaskID: in.TaskID, Attempt: attempt,
		Lines: make([]LogLine, 0, len(resp.Msg.GetLogs())),
	}
	for _, l := range resp.Msg.GetLogs() {
		// Without an item index the API matches every item of the task; a
		// task ID without [N] names the task itself, so skip item lines.
		if item == nil && l.ItemIndex != nil {
			continue
		}
		line := l.GetLine()
		out.Lines = append(out.Lines, LogLine{
			Seq: line.GetSeq(), Time: ts(line.GetTime()), Level: logLevelName(line.GetLevel()), Message: line.GetMessage(),
		})
	}
	if next := resp.Msg.GetNextPageToken(); next != "" {
		out.NextPageToken = logCursor{Attempt: attempt, APIToken: next}.encode()
	}
	return out, nil
}

// latestAttempt returns the highest attempt of a task row in a run.
func (s *Server) latestAttempt(ctx context.Context, runID, taskID string) (int32, error) {
	resp, err := s.runs.GetRun(ctx, connect.NewRequest(&ajsv1.GetRunRequest{RunId: runID}))
	if err != nil {
		return 0, fromAPI("get run", err)
	}
	var latest int32
	for _, tr := range resp.Msg.GetTaskRuns() {
		if tr.GetTaskId() == taskID && tr.GetAttempt() > latest {
			latest = tr.GetAttempt()
		}
	}
	if latest == 0 {
		return 0, &ToolError{Code: CodeNotFound, Message: "task " + strconv.Quote(taskID) + " has no attempts in this run; use a task_id from get_run task_runs"}
	}
	return latest, nil
}
