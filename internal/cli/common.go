package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"strings"

	"connectrpc.com/connect"

	"github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1/ajsv1connect"
)

// Exit codes.
const (
	exitOK    = 0
	exitFail  = 1
	exitUsage = 2
	exitAuth  = 3
)

const defaultAPIURL = "http://localhost:8080"

// cmdEnv is what a command runs with.
type cmdEnv struct {
	name   string
	stdout io.Writer
	stderr io.Writer
	env    Env
	logger *slog.Logger

	// Set by parse.
	apiFlag string
	json    bool
}

// flags returns a flag set for the command with --api and --json.
func (c *cmdEnv) flags(usageText string) *flag.FlagSet {
	fs := flag.NewFlagSet("ajs "+c.name, flag.ContinueOnError)
	fs.SetOutput(c.stderr)
	fs.Usage = func() { _, _ = fmt.Fprint(c.stderr, usageText) }
	fs.StringVar(&c.apiFlag, "api", "", "API URL")
	fs.BoolVar(&c.json, "json", false, "print JSON for scripts")
	return fs
}

// parse parses flags that may come before, between or after positional
// arguments, and checks the number of positional arguments. It returns
// false after printing a usage error.
func (c *cmdEnv) parse(fs *flag.FlagSet, args []string, wantArgs int) ([]string, bool) {
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, false
		}
		args = fs.Args()
		if len(args) == 0 {
			break
		}
		pos = append(pos, args[0])
		args = args[1:]
	}
	if len(pos) != wantArgs {
		c.usageError("want %d argument(s), got %d", wantArgs, len(pos))
		fs.Usage()
		return nil, false
	}
	return pos, true
}

// cliError is a failure reported to the user with a stable code.
type cliError struct {
	code    string
	message string
	exit    int
}

func (e *cliError) Error() string { return e.code + ": " + e.message }

func usageErr(format string, a ...any) *cliError {
	return &cliError{code: "invalid_argument", message: fmt.Sprintf(format, a...), exit: exitUsage}
}

func (c *cmdEnv) usageError(format string, a ...any) int {
	return c.fail(usageErr(format, a...))
}

// fail reports err on stderr, as JSON with --json, and returns its exit
// code. Connect errors keep their code; transport errors become unavailable.
func (c *cmdEnv) fail(err error) int {
	ce := toCLIError(err)
	if c.json {
		b, _ := json.Marshal(map[string]any{"error": map[string]string{"code": ce.code, "message": ce.message}})
		_, _ = fmt.Fprintf(c.stderr, "%s\n", b)
	} else {
		_, _ = fmt.Fprintf(c.stderr, "ajs %s: %s\n", c.name, ce.message)
	}
	return ce.exit
}

func toCLIError(err error) *cliError {
	var ce *cliError
	if errors.As(err, &ce) {
		return ce
	}
	var cerr *connect.Error
	if errors.As(err, &cerr) {
		out := &cliError{code: cerr.Code().String(), message: cerr.Message(), exit: exitFail}
		if out.message == "" {
			out.message = cerr.Code().String()
		}
		switch cerr.Code() {
		case connect.CodeUnauthenticated, connect.CodePermissionDenied:
			out.exit = exitAuth
		case connect.CodeUnavailable:
			out.message = "the scheduler API could not be reached: " + out.message
		}
		return out
	}
	return &cliError{code: "internal", message: err.Error(), exit: exitFail}
}

// printJSON writes v as indented JSON.
func (c *cmdEnv) printJSON(v any) {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		_, _ = fmt.Fprintf(c.stderr, "ajs %s: encode output: %v\n", c.name, err)
		return
	}
	_, _ = fmt.Fprintf(c.stdout, "%s\n", b)
}

// ---- API clients ------------------------------------------------------------

type clients struct {
	url  string
	jobs ajsv1connect.JobServiceClient
	runs ajsv1connect.RunServiceClient
	auth ajsv1connect.AuthServiceClient
}

// apiURL resolves the API URL: --api, $AJS_API_URL, the stored login, then
// the default.
func (c *cmdEnv) apiURL(stored *credentials) string {
	u := c.apiFlag
	if u == "" {
		u = c.env.Getenv("AJS_API_URL")
	}
	if u == "" && stored != nil {
		u = stored.APIURL
	}
	if u == "" {
		u = defaultAPIURL
	}
	return strings.TrimRight(u, "/")
}

// connect builds the API clients with the caller's token: $AJS_TOKEN, else
// the stored login.
func (c *cmdEnv) connect() (*clients, error) {
	stored, err := loadCredentials(c.env)
	if err != nil {
		return nil, err
	}
	token := c.env.Getenv("AJS_TOKEN")
	if token == "" && stored != nil {
		token = stored.Token
	}
	if token == "" {
		return nil, &cliError{code: "unauthenticated", message: "no API token: run ajs login or set AJS_TOKEN", exit: exitAuth}
	}
	return newClients(c.env, c.apiURL(stored), token), nil
}

func newClients(env Env, url, token string) *clients {
	opt := connect.WithInterceptors(bearer(token))
	return &clients{
		url:  url,
		jobs: ajsv1connect.NewJobServiceClient(env.HTTP, url, opt),
		runs: ajsv1connect.NewRunServiceClient(env.HTTP, url, opt),
		auth: ajsv1connect.NewAuthServiceClient(env.HTTP, url, opt),
	}
}

// bearer sets the Authorization header on every call.
type bearer string

func (b bearer) WrapUnary(next connect.UnaryFunc) connect.UnaryFunc {
	return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
		req.Header().Set("Authorization", "Bearer "+string(b))
		return next(ctx, req)
	}
}

func (b bearer) WrapStreamingClient(next connect.StreamingClientFunc) connect.StreamingClientFunc {
	return func(ctx context.Context, spec connect.Spec) connect.StreamingClientConn {
		conn := next(ctx, spec)
		conn.RequestHeader().Set("Authorization", "Bearer "+string(b))
		return conn
	}
}

func (b bearer) WrapStreamingHandler(next connect.StreamingHandlerFunc) connect.StreamingHandlerFunc {
	return next
}
