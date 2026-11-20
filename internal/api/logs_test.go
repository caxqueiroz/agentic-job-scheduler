package api_test

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/api"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/auth"
)

func (h *harness) namespaceID(name string) string {
	h.t.Helper()
	var id uuid.UUID
	if err := h.pool.QueryRow(context.Background(), "SELECT id FROM namespaces WHERE name = $1", name).Scan(&id); err != nil {
		h.t.Fatalf("namespace %s: %v", name, err)
	}
	return id.String()
}

func TestGetTaskQueue(t *testing.T) {
	tests := []struct {
		name     string
		override string
		job      string
		want     func(nsID string) string
		code     connect.Code
	}{
		{name: "job queue", job: "daily", want: func(ns string) string { return "ajs." + ns + ".daily" }},
		{name: "job not deployed yet", job: "later.job", want: func(ns string) string { return "ajs." + ns + ".later.job" }},
		{name: "override", override: "dev-queue", job: "daily", want: func(string) string { return "dev-queue" }},
		{name: "invalid job name", job: "bad name", code: connect.CodeInvalidArgument},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t, func(d *api.Deps) { d.TaskQueueOverride = tt.override })
			c := h.clients(h.token("team-a", auth.ScopeRun))
			resp, err := c.worker.GetTaskQueue(context.Background(), connect.NewRequest(&ajsv1.GetTaskQueueRequest{JobName: tt.job}))
			if tt.code != 0 {
				wantCode(t, err, tt.code)
				return
			}
			if err != nil {
				t.Fatalf("GetTaskQueue: %v", err)
			}
			if got, want := resp.Msg.GetTaskQueue(), tt.want(h.namespaceID("team-a")); got != want {
				t.Fatalf("task queue = %q, want %q", got, want)
			}
		})
	}
}

func line(seq int64, level ajsv1.LogLevel, msg string) *ajsv1.LogLine {
	return &ajsv1.LogLine{Seq: seq, Time: timestamppb.Now(), Level: level, Message: msg}
}

func ptr(i int32) *int32 { return &i }

func listAllLogs(t *testing.T, c clients, req *ajsv1.ListTaskLogsRequest) []*ajsv1.TaskLog {
	t.Helper()
	var out []*ajsv1.TaskLog
	for {
		resp, err := c.runs.ListTaskLogs(context.Background(), connect.NewRequest(req))
		if err != nil {
			t.Fatalf("ListTaskLogs: %v", err)
		}
		out = append(out, resp.Msg.GetLogs()...)
		if resp.Msg.GetNextPageToken() == "" {
			return out
		}
		req.PageToken = resp.Msg.GetNextPageToken()
	}
}

// TestTaskLogsFanOut: fan-out items share the task id and attempt and number
// their lines independently; every line is kept, attributed to its item.
func TestTaskLogsFanOut(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	c := h.clients(h.token("team-a", auth.ScopeAdmin))
	h.deploy(c, "a")
	run := h.start(c, "a", map[string]any{"topic": "x"})

	const items, perItem = 4, 10
	var wg sync.WaitGroup
	errs := make(chan error, items+1)
	for i := range items {
		wg.Go(func() {
			var lines []*ajsv1.LogLine
			for j := range perItem {
				lines = append(lines, line(int64(j), ajsv1.LogLevel_LOG_LEVEL_INFO, fmt.Sprintf("item %d line %d", i, j)))
			}
			_, err := c.worker.AppendTaskLogs(ctx, connect.NewRequest(&ajsv1.AppendTaskLogsRequest{
				RunId: run.GetId(), TaskId: "map", ItemIndex: ptr(int32(i)), Attempt: 1, Lines: lines,
			}))
			errs <- err
		})
	}
	wg.Go(func() {
		_, err := c.worker.AppendTaskLogs(ctx, connect.NewRequest(&ajsv1.AppendTaskLogsRequest{
			RunId: run.GetId(), TaskId: "map", Attempt: 1,
			Lines: []*ajsv1.LogLine{line(0, ajsv1.LogLevel_LOG_LEVEL_WARN, "no item")},
		}))
		errs <- err
	})
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("AppendTaskLogs: %v", err)
		}
	}

	all := listAllLogs(t, c, &ajsv1.ListTaskLogsRequest{RunId: run.GetId(), PageSize: 7})
	if len(all) != items*perItem+1 {
		t.Fatalf("got %d lines, want %d", len(all), items*perItem+1)
	}
	if all[0].ItemIndex != nil || all[0].GetTaskRowId() != "map" || all[0].GetLine().GetMessage() != "no item" {
		t.Fatalf("first line = %v, want the line without an item", all[0])
	}
	for k, l := range all[1:] {
		i, j := k/perItem, k%perItem
		want := fmt.Sprintf("item %d line %d", i, j)
		if l.GetItemIndex() != int32(i) || l.GetLine().GetSeq() != int64(j) || l.GetLine().GetMessage() != want ||
			l.GetTaskRowId() != fmt.Sprintf("map[%d]", i) {
			t.Fatalf("line %d = %v, want %q of item %d", k+1, l, want, i)
		}
	}

	one := listAllLogs(t, c, &ajsv1.ListTaskLogsRequest{RunId: run.GetId(), TaskId: "map", ItemIndex: ptr(2)})
	if len(one) != perItem || one[0].GetItemIndex() != 2 {
		t.Fatalf("item 2 lines = %d (%v), want %d", len(one), one, perItem)
	}
}

func TestAppendTaskLogs(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	c := h.clients(h.token("team-a", auth.ScopeAdmin))
	h.deploy(c, "a")
	run := h.start(c, "a", map[string]any{"topic": "x"})

	appendLines := func(attempt int32, lines ...*ajsv1.LogLine) (int32, error) {
		resp, err := c.worker.AppendTaskLogs(ctx, connect.NewRequest(&ajsv1.AppendTaskLogsRequest{
			RunId: run.GetId(), TaskId: "fetch", Attempt: attempt, Lines: lines,
		}))
		if err != nil {
			return 0, err
		}
		return resp.Msg.GetAppended(), nil
	}

	n, err := appendLines(1, line(0, ajsv1.LogLevel_LOG_LEVEL_INFO, "start"), line(1, ajsv1.LogLevel_LOG_LEVEL_ERROR, "boom"))
	if err != nil || n != 2 {
		t.Fatalf("append = %d, %v; want 2", n, err)
	}
	// A retried call stores nothing twice; new lines in it are kept.
	n, err = appendLines(1, line(1, ajsv1.LogLevel_LOG_LEVEL_ERROR, "boom"), line(2, ajsv1.LogLevel_LOG_LEVEL_UNSPECIFIED, "end"))
	if err != nil || n != 1 {
		t.Fatalf("retried append = %d, %v; want 1", n, err)
	}
	// Attempt 2 numbers its lines from 0 again.
	if n, err := appendLines(2, line(0, ajsv1.LogLevel_LOG_LEVEL_DEBUG, "retry")); err != nil || n != 1 {
		t.Fatalf("attempt 2 append = %d, %v; want 1", n, err)
	}
	long := strings.Repeat("é", 6000) // 12000 bytes
	if n, err := appendLines(2, line(1, ajsv1.LogLevel_LOG_LEVEL_INFO, long), line(2, ajsv1.LogLevel_LOG_LEVEL_INFO, "a\x00b")); err != nil || n != 2 {
		t.Fatalf("append long = %d, %v; want 2", n, err)
	}
	if n, err := appendLines(1); err != nil || n != 0 {
		t.Fatalf("empty append = %d, %v; want 0", n, err)
	}

	all := listAllLogs(t, c, &ajsv1.ListTaskLogsRequest{RunId: run.GetId()})
	var got []string
	for _, l := range all {
		got = append(got, fmt.Sprintf("%d/%d/%s", l.GetAttempt(), l.GetLine().GetSeq(), l.GetLine().GetLevel()))
	}
	want := []string{
		"1/0/LOG_LEVEL_INFO", "1/1/LOG_LEVEL_ERROR", "1/2/LOG_LEVEL_INFO",
		"2/0/LOG_LEVEL_DEBUG", "2/1/LOG_LEVEL_INFO", "2/2/LOG_LEVEL_INFO",
	}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("lines = %v, want %v", got, want)
	}
	stored := all[4].GetLine().GetMessage()
	if len(stored) > 8<<10 || !strings.HasSuffix(stored, "[truncated]") || !utf8.ValidString(stored) {
		t.Fatalf("long message stored as %d bytes, suffix %q", len(stored), stored[len(stored)-20:])
	}
	if all[5].GetLine().GetMessage() != "a�b" {
		t.Fatalf("NUL message stored as %q", all[5].GetLine().GetMessage())
	}
	second := listAllLogs(t, c, &ajsv1.ListTaskLogsRequest{RunId: run.GetId(), TaskId: "fetch", Attempt: 2})
	if len(second) != 3 {
		t.Fatalf("attempt 2 lines = %d, want 3", len(second))
	}
}

func TestAppendTaskLogsValidation(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	c := h.clients(h.token("team-a", auth.ScopeAdmin))
	h.deploy(c, "a")
	run := h.start(c, "a", map[string]any{"topic": "x"})

	many := make([]*ajsv1.LogLine, 501)
	for i := range many {
		many[i] = line(int64(i), ajsv1.LogLevel_LOG_LEVEL_INFO, "x")
	}
	big := make([]*ajsv1.LogLine, 200)
	for i := range big {
		big[i] = line(int64(i), ajsv1.LogLevel_LOG_LEVEL_INFO, strings.Repeat("x", 8000))
	}
	tests := []struct {
		name string
		req  *ajsv1.AppendTaskLogsRequest
		code connect.Code
	}{
		{"bad run id", &ajsv1.AppendTaskLogsRequest{RunId: "x", TaskId: "t", Attempt: 1}, connect.CodeInvalidArgument},
		{"unknown run", &ajsv1.AppendTaskLogsRequest{RunId: uuid.NewString(), TaskId: "t", Attempt: 1}, connect.CodeNotFound},
		{"no task", &ajsv1.AppendTaskLogsRequest{RunId: run.GetId(), Attempt: 1}, connect.CodeInvalidArgument},
		{"attempt 0", &ajsv1.AppendTaskLogsRequest{RunId: run.GetId(), TaskId: "t"}, connect.CodeInvalidArgument},
		{"negative item", &ajsv1.AppendTaskLogsRequest{RunId: run.GetId(), TaskId: "t", Attempt: 1, ItemIndex: ptr(-1)}, connect.CodeInvalidArgument},
		{"too many lines", &ajsv1.AppendTaskLogsRequest{RunId: run.GetId(), TaskId: "t", Attempt: 1, Lines: many}, connect.CodeInvalidArgument},
		{"too many bytes", &ajsv1.AppendTaskLogsRequest{RunId: run.GetId(), TaskId: "t", Attempt: 1, Lines: big}, connect.CodeInvalidArgument},
		{"negative seq", &ajsv1.AppendTaskLogsRequest{RunId: run.GetId(), TaskId: "t", Attempt: 1,
			Lines: []*ajsv1.LogLine{line(-1, ajsv1.LogLevel_LOG_LEVEL_INFO, "x")}}, connect.CodeInvalidArgument},
		{"unknown level", &ajsv1.AppendTaskLogsRequest{RunId: run.GetId(), TaskId: "t", Attempt: 1,
			Lines: []*ajsv1.LogLine{line(0, ajsv1.LogLevel(99), "x")}}, connect.CodeInvalidArgument},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := c.worker.AppendTaskLogs(ctx, connect.NewRequest(tt.req))
			wantCode(t, err, tt.code)
		})
	}
	_, err := c.runs.ListTaskLogs(ctx, connect.NewRequest(&ajsv1.ListTaskLogsRequest{RunId: uuid.NewString()}))
	wantCode(t, err, connect.CodeNotFound)
	_, err = c.runs.ListTaskLogs(ctx, connect.NewRequest(&ajsv1.ListTaskLogsRequest{RunId: run.GetId(), PageToken: "!!"}))
	wantCode(t, err, connect.CodeInvalidArgument)
}

func TestTaskLogsNamespaceIsolation(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	a := h.clients(h.token("team-a", auth.ScopeAdmin))
	b := h.clients(h.token("team-b", auth.ScopeAdmin))
	h.deploy(a, "a")
	run := h.start(a, "a", map[string]any{"topic": "x"})
	if _, err := a.worker.AppendTaskLogs(ctx, connect.NewRequest(&ajsv1.AppendTaskLogsRequest{
		RunId: run.GetId(), TaskId: "fetch", Attempt: 1, Lines: []*ajsv1.LogLine{line(0, ajsv1.LogLevel_LOG_LEVEL_INFO, "a only")},
	})); err != nil {
		t.Fatal(err)
	}
	_, err := b.worker.AppendTaskLogs(ctx, connect.NewRequest(&ajsv1.AppendTaskLogsRequest{
		RunId: run.GetId(), TaskId: "fetch", Attempt: 1, Lines: []*ajsv1.LogLine{line(1, ajsv1.LogLevel_LOG_LEVEL_INFO, "from b")},
	}))
	wantCode(t, err, connect.CodeNotFound)
	_, err = b.runs.ListTaskLogs(ctx, connect.NewRequest(&ajsv1.ListTaskLogsRequest{RunId: run.GetId()}))
	wantCode(t, err, connect.CodeNotFound)
	if got := listAllLogs(t, a, &ajsv1.ListTaskLogsRequest{RunId: run.GetId()}); len(got) != 1 {
		t.Fatalf("A's lines = %v, want only its own", got)
	}
}

func TestGetRunTaskOutputs(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	c := h.clients(h.token("team-a", auth.ScopeAdmin))
	h.deploy(c, "a")
	run := h.start(c, "a", map[string]any{"topic": "x"})
	if _, err := h.pool.Exec(ctx, `INSERT INTO task_runs (namespace_id, run_id, task_id, attempt, status, outputs)
		SELECT namespace_id, id, 'fetch', 1, 'succeeded', '{"text": "hello", "n": 2}'::jsonb FROM runs WHERE id = $1`,
		run.GetId()); err != nil {
		t.Fatal(err)
	}
	resp, err := c.runs.GetRun(ctx, connect.NewRequest(&ajsv1.GetRunRequest{RunId: run.GetId()}))
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	out := resp.Msg.GetTaskRuns()[0].GetOutputs().AsMap()
	if out["text"] != "hello" || out["n"] != 2.0 {
		t.Fatalf("outputs = %v", out)
	}
}
