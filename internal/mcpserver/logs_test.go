package mcpserver_test

import (
	"testing"

	"github.com/caxqueiroz/agentic-job-scheduler/internal/auth"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/mcpserver"
)

// TestGetTaskLogs reads task logs written through the worker API, with a
// read-only test token.
func TestGetTaskLogs(t *testing.T) {
	h := newHarness(t)
	h.deploy(h.token("team-a", auth.ScopeAdmin), "digest")
	runner := h.token("team-a", auth.ScopeRun)
	var started mcpserver.RunOutput
	mustOK(t, call(t, h.session(runner), mcpserver.ToolStartRun, map[string]any{"job_name": "digest", "inputs": map[string]any{"topic": "a"}}, &started), "start_run")
	runID := started.Run.RunID
	cs := h.session(h.token("team-a", auth.ScopeRead))

	h.taskRun("team-a", runID, "fetch", 1)
	h.appendLogs(runner, runID, "fetch", nil, 1, "first", 5)
	one := int32(1)
	h.taskRun("team-a", runID, "summarize[1]", 1)
	h.appendLogs(runner, runID, "summarize", &one, 1, "item one", 2)
	zero := int32(0)
	h.appendLogs(runner, runID, "summarize", &zero, 1, "item zero", 1)

	t.Run("latest attempt, one page", func(t *testing.T) {
		var out mcpserver.GetTaskLogsOutput
		mustOK(t, call(t, cs, mcpserver.ToolGetTaskLogs, map[string]any{"run_id": runID, "task_id": "fetch"}, &out), "get_task_logs")
		if out.RunID != runID || out.TaskID != "fetch" || out.Attempt != 1 || len(out.Lines) != 5 || out.NextPageToken != "" {
			t.Fatalf("out = %+v", out)
		}
		l := out.Lines[1]
		if l.Seq != 1 || l.Level != "warning" || l.Message != "first 1" || l.Time == "" {
			t.Fatalf("line = %+v", l)
		}
	})

	t.Run("fan-out item", func(t *testing.T) {
		var out mcpserver.GetTaskLogsOutput
		mustOK(t, call(t, cs, mcpserver.ToolGetTaskLogs, map[string]any{"run_id": runID, "task_id": "summarize[1]"}, &out), "get_task_logs item")
		if out.Attempt != 1 || len(out.Lines) != 2 || out.Lines[0].Message != "item one 0" {
			t.Fatalf("out = %+v", out)
		}
		// The task without [N] holds no lines of its own items.
		mustOK(t, call(t, cs, mcpserver.ToolGetTaskLogs, map[string]any{"run_id": runID, "task_id": "summarize", "attempt": 1}, &out), "get_task_logs task")
		if len(out.Lines) != 0 {
			t.Fatalf("summarize without item = %+v", out.Lines)
		}
	})

	t.Run("pages keep their attempt", func(t *testing.T) {
		var page mcpserver.GetTaskLogsOutput
		mustOK(t, call(t, cs, mcpserver.ToolGetTaskLogs, map[string]any{"run_id": runID, "task_id": "fetch", "limit": 2}, &page), "page 1")
		if page.Attempt != 1 || len(page.Lines) != 2 || page.NextPageToken == "" {
			t.Fatalf("page 1 = %+v", page)
		}
		got := []string{page.Lines[0].Message, page.Lines[1].Message}

		// A retry starts between pages: attempt 2 is now the latest.
		h.taskRun("team-a", runID, "fetch", 2)
		h.appendLogs(runner, runID, "fetch", nil, 2, "retry", 4)

		wantCode(t, call(t, cs, mcpserver.ToolGetTaskLogs, map[string]any{
			"run_id": runID, "task_id": "fetch", "attempt": 2, "page_token": page.NextPageToken,
		}, nil), mcpserver.CodeInvalidArgument, "conflicting attempt")

		token := page.NextPageToken
		for token != "" {
			args := map[string]any{"run_id": runID, "task_id": "fetch", "limit": 2, "page_token": token}
			if len(got) == 2 {
				args["attempt"] = 1 // the pinned attempt may be repeated
			}
			var next mcpserver.GetTaskLogsOutput
			mustOK(t, call(t, cs, mcpserver.ToolGetTaskLogs, args, &next), "next page")
			if next.Attempt != 1 {
				t.Fatalf("continued page switched to attempt %d", next.Attempt)
			}
			for _, l := range next.Lines {
				got = append(got, l.Message)
			}
			token = next.NextPageToken
		}
		want := []string{"first 0", "first 1", "first 2", "first 3", "first 4"}
		if len(got) != len(want) {
			t.Fatalf("lines = %v, want %v", got, want)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("lines = %v, want %v", got, want)
			}
		}

		// A fresh call without attempt now reads attempt 2; attempt 1 stays readable.
		var latest mcpserver.GetTaskLogsOutput
		mustOK(t, call(t, cs, mcpserver.ToolGetTaskLogs, map[string]any{"run_id": runID, "task_id": "fetch"}, &latest), "latest")
		if latest.Attempt != 2 || len(latest.Lines) != 4 || latest.Lines[0].Message != "retry 0" {
			t.Fatalf("latest = %+v", latest)
		}
		mustOK(t, call(t, cs, mcpserver.ToolGetTaskLogs, map[string]any{"run_id": runID, "task_id": "fetch", "attempt": 1}, &latest), "attempt 1")
		if latest.Attempt != 1 || len(latest.Lines) != 5 {
			t.Fatalf("attempt 1 = %+v", latest)
		}
	})

	t.Run("errors", func(t *testing.T) {
		wantCode(t, call(t, cs, mcpserver.ToolGetTaskLogs, map[string]any{"run_id": runID, "task_id": "nope"}, nil), mcpserver.CodeNotFound, "unknown task")
		wantCode(t, call(t, cs, mcpserver.ToolGetTaskLogs, map[string]any{"run_id": "0b7e7c1e-9a49-4f7e-8a4b-3f0c6f2a9d11", "task_id": "fetch"}, nil), mcpserver.CodeNotFound, "unknown run")
		wantCode(t, call(t, cs, mcpserver.ToolGetTaskLogs, map[string]any{"run_id": "0b7e7c1e-9a49-4f7e-8a4b-3f0c6f2a9d11", "task_id": "fetch", "attempt": 1}, nil), mcpserver.CodeNotFound, "unknown run, explicit attempt")
		other := h.session(h.token("team-b", auth.ScopeAdmin))
		wantCode(t, call(t, other, mcpserver.ToolGetTaskLogs, map[string]any{"run_id": runID, "task_id": "fetch", "attempt": 1}, nil), mcpserver.CodeNotFound, "other namespace")
	})
}
