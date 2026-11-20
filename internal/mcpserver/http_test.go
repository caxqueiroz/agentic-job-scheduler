package mcpserver_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/caxqueiroz/agentic-job-scheduler/internal/auth"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/mcpserver"
)

// bearerTransport adds an Authorization header to every request.
type bearerTransport struct {
	token string
	next  http.RoundTripper
}

func (b bearerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return b.next.RoundTrip(r)
}

// httpServer serves the MCP server over streamable HTTP, without a fixed
// token, as cmd/mcp does.
func (h *harness) httpServer() *httptest.Server {
	h.t.Helper()
	srv, err := mcpserver.New(mcpserver.Config{APIURL: h.api.URL, HTTPClient: h.api.Client()})
	if err != nil {
		h.t.Fatalf("New: %v", err)
	}
	mux := http.NewServeMux()
	mux.Handle(mcpserver.HTTPPath, srv.NewHTTPHandler())
	s := httptest.NewServer(mux)
	h.t.Cleanup(s.Close)
	return s
}

func httpSession(t *testing.T, s *httptest.Server, token string) *mcp.ClientSession {
	t.Helper()
	tr := &mcp.StreamableClientTransport{
		Endpoint:             s.URL + mcpserver.HTTPPath,
		HTTPClient:           &http.Client{Transport: bearerTransport{token: token, next: http.DefaultTransport}},
		DisableStandaloneSSE: true,
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil).Connect(context.Background(), tr, nil)
	if err != nil {
		t.Fatalf("connect over HTTP: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

// TestHTTPRoundTrip drives the server with an MCP client over streamable
// HTTP: initialize, tools/list, a tool call and resource reads.
func TestHTTPRoundTrip(t *testing.T) {
	h := newHarness(t)
	h.deploy(h.token("team-a", auth.ScopeAdmin), "digest")
	s := h.httpServer()
	cs := httpSession(t, s, h.token("team-a", auth.ScopeRead, auth.ScopeRun, auth.ScopeApprove))
	ctx := context.Background()

	if got := cs.InitializeResult().ServerInfo.Name; got != mcpserver.ServerName {
		t.Fatalf("server name = %q", got)
	}

	tools, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("tools/list: %v", err)
	}
	var names []string
	for _, tool := range tools.Tools {
		names = append(names, tool.Name)
		if len(tool.Description) < 60 {
			t.Errorf("%s: description too short to use without guessing: %q", tool.Name, tool.Description)
		}
		schema, _ := json.Marshal(tool.InputSchema)
		if !strings.Contains(string(schema), `"type":"object"`) {
			t.Errorf("%s: input schema %s", tool.Name, schema)
		}
	}
	slices.Sort(names)
	want := slices.Clone(mcpserver.ToolNames)
	slices.Sort(want)
	if !slices.Equal(names, want) {
		t.Fatalf("tools = %v, want %v", names, want)
	}
	for _, name := range []string{mcpserver.ToolGetTaskLogs, mcpserver.ToolApprove, mcpserver.ToolReject} {
		i := slices.IndexFunc(tools.Tools, func(tool *mcp.Tool) bool { return tool.Name == name })
		schema, _ := json.Marshal(tools.Tools[i].InputSchema)
		for _, field := range []string{`"run_id"`, `"task_id"`, `"required"`} {
			if !strings.Contains(string(schema), field) {
				t.Errorf("%s: schema %s lacks %s", name, schema, field)
			}
		}
		if strings.Contains(strings.ToLower(tools.Tools[i].Description), "not available") {
			t.Errorf("%s: description still says the tool is not available", name)
		}
	}

	var started mcpserver.RunOutput
	mustOK(t, call(t, cs, mcpserver.ToolStartRun, map[string]any{"job_name": "digest", "inputs": map[string]any{"topic": "x"}}, &started), "start_run")
	runID := started.Run.RunID

	// get_task_logs, approve and reject end to end over HTTP.
	h.taskRun("team-a", runID, "fetch", 1)
	h.appendLogs(h.token("team-a", auth.ScopeRun), runID, "fetch", nil, 1, "fetching", 3)
	var logs mcpserver.GetTaskLogsOutput
	mustOK(t, call(t, cs, mcpserver.ToolGetTaskLogs, map[string]any{"run_id": runID, "task_id": "fetch"}, &logs), "get_task_logs")
	if logs.Attempt != 1 || len(logs.Lines) != 3 || logs.Lines[2].Message != "fetching 2" || logs.NextPageToken != "" {
		t.Fatalf("get_task_logs = %+v", logs)
	}
	h.approval("team-a", runID, "review", "waiting", "", "")
	h.approval("team-a", runID, "publish", "waiting", "", "")
	var dec mcpserver.DecisionOutput
	mustOK(t, call(t, cs, mcpserver.ToolApprove, map[string]any{"run_id": runID, "task_id": "review", "comment": "ok"}, &dec), "approve")
	if dec.Decision != "approve" || dec.RequestID == "" || dec.TaskID != "review" {
		t.Fatalf("approve = %+v", dec)
	}
	mustOK(t, call(t, cs, mcpserver.ToolReject, map[string]any{"run_id": runID, "task_id": "publish", "reason": "not yet"}, &dec), "reject")
	if dec.Decision != "reject" || dec.RequestID == "" || dec.TaskID != "publish" {
		t.Fatalf("reject = %+v", dec)
	}
	if sent := h.launcher.sent(); len(sent) != 2 || sent[0].Decision != "approve" || sent[1].Decision != "reject" || sent[1].Comment != "not yet" {
		t.Fatalf("signals = %+v", sent)
	}

	// Resources.
	list, err := cs.ListResources(ctx, nil)
	if err != nil || len(list.Resources) != 2 {
		t.Fatalf("resources/list = %+v, %v", list, err)
	}
	templates, err := cs.ListResourceTemplates(ctx, nil)
	if err != nil || len(templates.ResourceTemplates) != 2 {
		t.Fatalf("resources/templates/list = %+v, %v", templates, err)
	}
	for uri, wantText := range map[string]string{
		mcpserver.ResourceJobs:            `"name":"digest"`,
		mcpserver.ResourceRuns:            started.Run.RunID,
		"ajs://jobs/digest":               `"input_schema"`,
		"ajs://runs/" + started.Run.RunID: `"task_runs"`,
	} {
		res, err := cs.ReadResource(ctx, &mcp.ReadResourceParams{URI: uri})
		if err != nil {
			t.Fatalf("read %s: %v", uri, err)
		}
		if len(res.Contents) != 1 || res.Contents[0].MIMEType != "application/json" || !strings.Contains(res.Contents[0].Text, wantText) {
			t.Fatalf("read %s = %+v", uri, res.Contents)
		}
	}
	for _, uri := range []string{"ajs://jobs/nope", "ajs://runs/not-a-uuid", "ajs://runs/0b7e7c1e-9a49-4f7e-8a4b-3f0c6f2a9d11"} {
		if _, err := cs.ReadResource(ctx, &mcp.ReadResourceParams{URI: uri}); err == nil {
			t.Fatalf("read %s: want an error", uri)
		}
	}

	// A token of another namespace cannot read team-a's run.
	other := httpSession(t, s, h.token("team-b", auth.ScopeRead))
	if _, err := other.ReadResource(ctx, &mcp.ReadResourceParams{URI: "ajs://runs/" + started.Run.RunID}); err == nil {
		t.Fatal("team-b read team-a's run")
	}
}

// TestHTTPAuth checks that the HTTP transport refuses requests without a
// valid token, and accepts a valid token without scope read.
func TestHTTPAuth(t *testing.T) {
	h := newHarness(t)
	s := h.httpServer()
	initBody := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"0"}}}`

	for _, tc := range []struct {
		name, auth string
		want       int
	}{
		{"no header", "", http.StatusUnauthorized},
		{"not bearer", "Basic dXNlcjpwYXNz", http.StatusUnauthorized},
		{"malformed token", "Bearer secret", http.StatusUnauthorized},
		{"unknown token", "Bearer ajs_AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", http.StatusUnauthorized},
		{"run-only token", "Bearer " + h.token("team-a", auth.ScopeRun), http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, s.URL+mcpserver.HTTPPath, strings.NewReader(initBody))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Accept", "application/json, text/event-stream")
			if tc.auth != "" {
				req.Header.Set("Authorization", tc.auth)
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode != tc.want {
				t.Fatalf("status = %d, want %d", resp.StatusCode, tc.want)
			}
		})
	}
}

// TestHTTPSessionBoundToToken checks that a session opened with one token
// cannot be used with another.
func TestHTTPSessionBoundToToken(t *testing.T) {
	h := newHarness(t)
	s := h.httpServer()
	initBody := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"0"}}}`
	post := func(token, session, body string) (status int, sessionID string) {
		req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, s.URL+mcpserver.HTTPPath, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("Authorization", "Bearer "+token)
		if session != "" {
			req.Header.Set("Mcp-Session-Id", session)
			req.Header.Set("Mcp-Protocol-Version", "2025-06-18")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode, resp.Header.Get("Mcp-Session-Id")
	}
	status, session := post(h.token("team-a", auth.ScopeRead), "", initBody)
	if status != http.StatusOK || session == "" {
		t.Fatalf("initialize: status %d, session %q", status, session)
	}
	list := `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`
	if got, _ := post(h.token("team-b", auth.ScopeAdmin), session, list); got < 400 {
		t.Fatalf("another token used the session: status %d", got)
	}
}
