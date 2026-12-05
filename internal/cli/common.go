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

	// Set by flags and parse.
	apiFlag   string
	json      bool
	usageText string
	// parseExit is the exit code when parse returns false: 0 for -h,
	// else a usage error.
	parseExit int
}

// flags returns a flag set for the command with --api and --json. The flag
// package prints nothing itself: parse reports every error, so --json
// output stays JSON.
func (c *cmdEnv) flags(usageText string) *flag.FlagSet {
	c.usageText = usageText
	fs := flag.NewFlagSet("ajs "+c.name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.Usage = func() {}
	fs.StringVar(&c.apiFlag, "api", "", "API URL")
	fs.BoolVar(&c.json, "json", false, "print JSON for scripts")
	return fs
}

// parse parses flags that may come before, between or after positional
// arguments, and checks the number of positional arguments. It returns
// false after reporting a usage error (or printing help for -h), with the
// exit code in c.parseExit.
func (c *cmdEnv) parse(fs *flag.FlagSet, args []string, wantArgs int) ([]string, bool) {
	// --json may follow the flag that fails, so look for it first: the
	// error must be JSON too.
	c.json = wantsJSON(args)
	var pos []string
	for {
		err := fs.Parse(args)
		if errors.Is(err, flag.ErrHelp) {
			_, _ = fmt.Fprint(c.stdout, c.usageText)
			c.parseExit = exitOK
			return nil, false
		}
		if err != nil {
			c.parseExit = c.usageFailure(err.Error())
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
		c.parseExit = c.usageFailure(fmt.Sprintf("want %d argument(s), got %d", wantArgs, len(pos)))
		return nil, false
	}
	return pos, true
}

// usageFailure reports a parse error; people also get the usage text.
func (c *cmdEnv) usageFailure(msg string) int {
	code := c.fail(&cliError{code: "invalid_argument", message: msg, exit: exitUsage})
	if !c.json {
		_, _ = fmt.Fprint(c.stderr, c.usageText)
	}
	return code
}

// wantsJSON reports whether args turn --json on, before "--".
func wantsJSON(args []string) bool {
	on := false
	for _, a := range args {
		if a == "--" {
			break
		}
		name, val, hasVal := strings.Cut(strings.TrimLeft(a, "-"), "=")
		if !strings.HasPrefix(a, "-") || name != "json" {
			continue
		}
		on = !hasVal || val == "true" || val == "1" || val == "t" || val == "T" || val == "TRUE" || val == "True"
	}
	return on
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

	calendars     ajsv1connect.CalendarServiceClient
	notifications ajsv1connect.NotificationServiceClient
	access        ajsv1connect.AccessServiceClient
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

		calendars:     ajsv1connect.NewCalendarServiceClient(env.HTTP, url, opt),
		notifications: ajsv1connect.NewNotificationServiceClient(env.HTTP, url, opt),
		access:        ajsv1connect.NewAccessServiceClient(env.HTTP, url, opt),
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
