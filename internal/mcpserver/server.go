// Package mcpserver is the MCP server agents use to work with the scheduler.
//
// It is a client of the Connect-RPC API and holds no state of its own. Every
// tool call and resource read is sent to the API with the caller's API
// token, so the API applies namespace and scope rules in one place: a tool
// sees only the token's namespace and refuses what the token's scopes do not
// allow.
//
// Over stdio the token is fixed when the process starts (Config.Token). Over
// streamable HTTP every request carries its own bearer token (see
// NewHTTPHandler), and a session stays bound to the token that opened it.
package mcpserver

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"connectrpc.com/connect"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1/ajsv1connect"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/version"
)

// ServerName is the MCP implementation name the server reports.
const ServerName = "ajs"

// DefaultAPITimeout bounds each API call when Config.HTTPClient is nil.
const DefaultAPITimeout = 30 * time.Second

// Config configures the MCP server.
type Config struct {
	// APIURL is the base URL of the Connect-RPC API, e.g. http://api:8080.
	APIURL string
	// HTTPClient sends API calls. Nil means a client with DefaultAPITimeout.
	HTTPClient *http.Client
	// Token is the API token used when a request carries none (stdio). Leave
	// it empty for streamable HTTP, where every request brings its own.
	Token string
	// Logger receives server logs. Nil discards them.
	Logger *slog.Logger
}

// Server holds the API clients shared by every session.
type Server struct {
	mcp    *mcp.Server
	jobs   ajsv1connect.JobServiceClient
	runs   ajsv1connect.RunServiceClient
	auth   ajsv1connect.AuthServiceClient
	sched  ajsv1connect.ScheduleServiceClient
	token  string
	logger *slog.Logger
}

// New returns a server with every tool and resource registered.
func New(cfg Config) (*Server, error) {
	if cfg.APIURL == "" {
		return nil, errors.New("API URL is not set")
	}
	hc := cfg.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: DefaultAPITimeout}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	opts := connect.WithInterceptors(bearerInterceptor{})
	s := &Server{
		jobs:   ajsv1connect.NewJobServiceClient(hc, cfg.APIURL, opts),
		runs:   ajsv1connect.NewRunServiceClient(hc, cfg.APIURL, opts),
		auth:   ajsv1connect.NewAuthServiceClient(hc, cfg.APIURL, opts),
		sched:  ajsv1connect.NewScheduleServiceClient(hc, cfg.APIURL, opts),
		token:  cfg.Token,
		logger: logger,
	}
	s.mcp = mcp.NewServer(&mcp.Implementation{
		Name:    ServerName,
		Title:   "Agentic Job Scheduler",
		Version: version.Version,
	}, &mcp.ServerOptions{
		Instructions: serverInstructions,
		Logger:       logger,
	})
	s.mcp.AddReceivingMiddleware(codeSchemaErrors)
	if err := s.addTools(); err != nil {
		return nil, err
	}
	s.addResources()
	return s, nil
}

// MCP returns the underlying MCP server, for Run over a transport.
func (s *Server) MCP() *mcp.Server { return s.mcp }

const serverInstructions = `Tools for the Agentic Job Scheduler. Jobs are Python task graphs that run durably on Temporal.
Typical flow: list_jobs, then describe_job to read a job's input schema, then start_run with inputs that match it,
then get_run until the run status is succeeded, failed or cancelled. For a failed run call explain_failure,
then retry_run to run it again, from the start or from a task.
A run can wait for an external event (event_waits in get_run); send_event delivers it.
Everything you see is limited to the namespace of your API token, and each tool needs a scope on that token:
read for looking, run for start_run, send_event, cancel_run and retry_run, approve for approve and reject.
Tool errors start with a stable code: invalid_argument, not_found, permission_denied, unauthenticated,
failed_precondition, unavailable, not_available or internal.`

// tokenKey carries the API token of the current call in a context.
type tokenKey struct{}

// withToken returns a context whose API calls send token.
func withToken(ctx context.Context, token string) context.Context {
	return context.WithValue(ctx, tokenKey{}, token)
}

// callContext picks the token for a request: the HTTP bearer token when
// there is one, else the token fixed at start.
func (s *Server) callContext(ctx context.Context, extra *mcp.RequestExtra) (context.Context, error) {
	token := s.token
	if extra != nil && extra.TokenInfo != nil {
		if t, ok := extra.TokenInfo.Extra[tokenInfoKey].(string); ok && t != "" {
			token = t
		}
	}
	if token == "" {
		return ctx, &ToolError{Code: CodeUnauthenticated, Message: "no API token: set AJS_TOKEN (stdio) or send Authorization: Bearer (HTTP)"}
	}
	return withToken(ctx, token), nil
}

// tokenInfoKey is the TokenInfo.Extra key holding the bearer token; the
// HTTP verifier (http.go) sets it.
const tokenInfoKey = "ajs_token"

// bearerInterceptor sets the Authorization header from the context token.
type bearerInterceptor struct{}

func (bearerInterceptor) WrapUnary(next connect.UnaryFunc) connect.UnaryFunc {
	return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
		if t, ok := ctx.Value(tokenKey{}).(string); ok && t != "" {
			req.Header().Set("Authorization", "Bearer "+t)
		}
		return next(ctx, req)
	}
}

func (bearerInterceptor) WrapStreamingClient(next connect.StreamingClientFunc) connect.StreamingClientFunc {
	return next
}

func (bearerInterceptor) WrapStreamingHandler(next connect.StreamingHandlerFunc) connect.StreamingHandlerFunc {
	return next
}
