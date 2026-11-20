package main

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1/ajsv1connect"
)

const testToken = "ajs_AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"

// fakeJobs answers ListJobs when called with testToken.
type fakeJobs struct {
	ajsv1connect.UnimplementedJobServiceHandler
}

func (fakeJobs) ListJobs(_ context.Context, req *connect.Request[ajsv1.ListJobsRequest]) (*connect.Response[ajsv1.ListJobsResponse], error) {
	if req.Header().Get("Authorization") != "Bearer "+testToken {
		return nil, connect.NewError(connect.CodeUnauthenticated, nil)
	}
	return connect.NewResponse(&ajsv1.ListJobsResponse{Jobs: []*ajsv1.Job{{Name: "digest", LatestVersion: 3}}}), nil
}

// TestStdioRoundTrip runs the stdio server on pipes and talks to it with an
// MCP client, the way an agent host starts cmd/mcp.
func TestStdioRoundTrip(t *testing.T) {
	mux := http.NewServeMux()
	mux.Handle(ajsv1connect.NewJobServiceHandler(fakeJobs{}))
	api := httptest.NewServer(mux)
	defer api.Close()

	clientR, serverW := io.Pipe()
	serverR, clientW := io.Pipe()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- runStdio(ctx, testToken, api.URL, &mcp.IOTransport{Reader: serverR, Writer: serverW}, slog.New(slog.DiscardHandler))
	}()

	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil).
		Connect(ctx, &mcp.IOTransport{Reader: clientR, Writer: clientW}, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "list_jobs", Arguments: map[string]any{}})
	if err != nil || res.IsError {
		t.Fatalf("list_jobs: %+v, %v", res, err)
	}
	b, _ := json.Marshal(res.StructuredContent)
	if !strings.Contains(string(b), `"name":"digest"`) {
		t.Fatalf("list_jobs = %s", b)
	}
	_ = cs.Close()
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("runStdio: %v", err)
	}
}

func TestStdioNeedsToken(t *testing.T) {
	for _, tc := range []struct{ token, want string }{
		{"", "AJS_TOKEN is not set"},
		{"secret", "not an API token"},
	} {
		err := runStdio(context.Background(), tc.token, "http://127.0.0.1:1", &mcp.StdioTransport{}, slog.New(slog.DiscardHandler))
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("runStdio(token %q) = %v, want %q", tc.token, err, tc.want)
		}
	}
}
