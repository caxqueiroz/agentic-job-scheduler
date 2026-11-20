package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Resource URIs. Jobs and runs can be read as JSON; reading needs scope
// read and sees only the token's namespace.
const (
	ResourceJobs        = "ajs://jobs"
	ResourceRuns        = "ajs://runs"
	ResourceJobTemplate = "ajs://jobs/{job_name}"
	ResourceRunTemplate = "ajs://runs/{run_id}"
	resourceMIME        = "application/json"
	recentRuns          = 50
)

func (s *Server) addResources() {
	s.mcp.AddResource(&mcp.Resource{
		URI: ResourceJobs, Name: "jobs", Title: "Jobs", MIMEType: resourceMIME,
		Description: "The first page of jobs in your namespace (the output of list_jobs).",
	}, s.readResource)
	s.mcp.AddResource(&mcp.Resource{
		URI: ResourceRuns, Name: "runs", Title: "Recent runs", MIMEType: resourceMIME,
		Description: fmt.Sprintf("The %d most recent runs in your namespace (the output of list_runs).", recentRuns),
	}, s.readResource)
	s.mcp.AddResourceTemplate(&mcp.ResourceTemplate{
		URITemplate: ResourceJobTemplate, Name: "job", Title: "Job", MIMEType: resourceMIME,
		Description: "The latest version of a job: tasks, spec and input schema (the output of describe_job).",
	}, s.readResource)
	s.mcp.AddResourceTemplate(&mcp.ResourceTemplate{
		URITemplate: ResourceRunTemplate, Name: "run", Title: "Run", MIMEType: resourceMIME,
		Description: "A run with its task attempts (the output of get_run).",
	}, s.readResource)
}

// readResource serves every resource URI.
func (s *Server) readResource(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
	uri := req.Params.URI
	ctx, err := s.callContext(ctx, req.Extra)
	if err != nil {
		return nil, err
	}
	v, err := s.resource(ctx, uri)
	if err != nil {
		if errors.Is(err, &ToolError{Code: CodeNotFound}) {
			return nil, mcp.ResourceNotFoundError(uri)
		}
		return nil, err
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("encode resource: %w", err)
	}
	return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: uri, MIMEType: resourceMIME, Text: string(b)}}}, nil
}

func (s *Server) resource(ctx context.Context, uri string) (any, error) {
	switch uri {
	case ResourceJobs:
		return s.listJobs(ctx, ListJobsInput{})
	case ResourceRuns:
		return s.listRuns(ctx, ListRunsInput{PageSize: recentRuns})
	}
	if name, ok := cutResource(uri, "ajs://jobs/"); ok {
		return s.describeJob(ctx, DescribeJobInput{JobName: name})
	}
	if id, ok := cutResource(uri, "ajs://runs/"); ok {
		if !uuidRE.MatchString(id) {
			return nil, &ToolError{Code: CodeNotFound, Message: "run not found"}
		}
		return s.getRun(ctx, RunIDInput{RunID: id})
	}
	return nil, &ToolError{Code: CodeNotFound, Message: "unknown resource"}
}

// cutResource returns the unescaped single path segment after prefix.
func cutResource(uri, prefix string) (string, bool) {
	rest, ok := strings.CutPrefix(uri, prefix)
	if !ok || rest == "" || strings.Contains(rest, "/") {
		return "", false
	}
	v, err := url.PathUnescape(rest)
	if err != nil || v == "" {
		return "", false
	}
	return v, true
}
