package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
)

// testEnv is an Env with a private config directory and no real
// subprocesses or sleeps.
func testEnv(t *testing.T, vars map[string]string) Env {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "ajs")
	return Env{
		Getenv:    func(k string) string { return vars[k] },
		Stdin:     strings.NewReader(""),
		ConfigDir: func() (string, error) { return dir, nil },
		Exec: func(context.Context, string, []string, io.Writer) ([]byte, error) {
			return nil, errors.New("no subprocesses in this test")
		},
		Sleep: func(ctx context.Context, _ time.Duration) error { return ctx.Err() },
	}
}

func runCLI(t *testing.T, env Env, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := RunEnv(args, &stdout, &stderr, slog.New(slog.DiscardHandler), env)
	return code, stdout.String(), stderr.String()
}

func TestParseInputs(t *testing.T) {
	file := filepath.Join(t.TempDir(), "in.json")
	if err := os.WriteFile(file, []byte(`{"topic": "from file"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	notObject := filepath.Join(t.TempDir(), "list.json")
	if err := os.WriteFile(notObject, []byte(`[1]`), 0o600); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name    string
		value   string
		stdin   string
		want    string // value of "topic"; "" for no inputs
		wantErr string
	}{
		{name: "none", value: ""},
		{name: "inline", value: `{"topic":"inline"}`, want: "inline"},
		{name: "inline with space", value: ` {"topic":"inline"}`, want: "inline"},
		{name: "file", value: file, want: "from file"},
		{name: "stdin", value: "-", stdin: `{"topic":"stdin"}`, want: "stdin"},
		{name: "missing file", value: "nope.json", wantErr: "neither a JSON object nor an existing file"},
		{name: "bad inline", value: `{"topic":`, wantErr: "must be a JSON object"},
		{name: "file not an object", value: notObject, wantErr: "must be a JSON object"},
		{name: "stdin not an object", value: "-", stdin: `"x"`, wantErr: "must be a JSON object"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseInputs(tt.value, strings.NewReader(tt.stdin))
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want %q", err, tt.wantErr)
				}
				if toCLIError(err).exit != exitUsage {
					t.Fatalf("exit = %d, want usage", toCLIError(err).exit)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if tt.want == "" {
				if got != nil {
					t.Fatalf("inputs = %v, want none", got)
				}
				return
			}
			if v := got.GetFields()["topic"].GetStringValue(); v != tt.want {
				t.Fatalf("topic = %q, want %q", v, tt.want)
			}
		})
	}
}

func TestReadToken(t *testing.T) {
	tests := []struct {
		name, in, want, wantErr string
	}{
		{name: "line", in: "ajs_abc\n", want: "ajs_abc"},
		{name: "no newline", in: "ajs_abc", want: "ajs_abc"},
		{name: "first line only", in: "ajs_abc\nignored\n", want: "ajs_abc"},
		{name: "surrounding space", in: "  ajs_abc \r\n", want: "ajs_abc"},
		{name: "empty", in: "", wantErr: "no token on stdin"},
		{name: "blank", in: "  \n", wantErr: "no token on stdin"},
		{name: "inner space", in: "ajs abc\n", wantErr: "must not contain spaces"},
		{name: "too long", in: strings.Repeat("a", maxTokenLen+1), wantErr: "longer than"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := readToken(strings.NewReader(tt.in), io.Discard)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Fatalf("readToken = %q, %v; want %q", got, err, tt.want)
			}
		})
	}
}

func TestCredentialsFile(t *testing.T) {
	env := testEnv(t, nil)
	if c, err := loadCredentials(env); err != nil || c != nil {
		t.Fatalf("load before login = %v, %v; want nil, nil", c, err)
	}
	path, err := saveCredentials(env, credentials{APIURL: "http://api.test", Token: "ajs_secret"})
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("file mode = %#o, want 0600", info.Mode().Perm())
		}
		dirInfo, err := os.Stat(filepath.Dir(path))
		if err != nil {
			t.Fatal(err)
		}
		if dirInfo.Mode().Perm() != 0o700 {
			t.Fatalf("dir mode = %#o, want 0700", dirInfo.Mode().Perm())
		}
	}
	got, err := loadCredentials(env)
	if err != nil || got == nil || got.Token != "ajs_secret" || got.APIURL != "http://api.test" {
		t.Fatalf("load = %+v, %v", got, err)
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil || len(entries) != 1 {
		t.Fatalf("config dir has %d entries (%v); want only the credentials file", len(entries), err)
	}

	if runtime.GOOS != "windows" {
		if err := os.Chmod(path, 0o644); err != nil {
			t.Fatal(err)
		}
		_, err := loadCredentials(env)
		if err == nil || !strings.Contains(err.Error(), "must be 0600") || toCLIError(err).exit != exitAuth {
			t.Fatalf("load of a 0644 file: err = %v, want refusal", err)
		}
		// Every API command refuses it too, before any call.
		code, _, stderr := runCLI(t, env, "runs")
		if code != exitAuth || !strings.Contains(stderr, "must be 0600") {
			t.Fatalf("runs with a 0644 file: code %d, stderr %q", code, stderr)
		}
		if err := os.Chmod(path, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	code, stdout, _ := runCLI(t, env, "logout")
	if code != 0 || !strings.Contains(stdout, "Logged out") {
		t.Fatalf("logout: %d %q", code, stdout)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("credentials still there after logout: %v", err)
	}
	code, stdout, _ = runCLI(t, env, "logout", "--json")
	if code != 0 || !strings.Contains(stdout, `"removed": false`) {
		t.Fatalf("second logout: %d %q", code, stdout)
	}
}

func TestTokenAndURLResolution(t *testing.T) {
	tests := []struct {
		name      string
		vars      map[string]string
		stored    *credentials
		apiFlag   string
		wantURL   string
		wantToken string
		wantErr   string
	}{
		{name: "nothing", wantErr: "no API token"},
		{name: "env token, default URL", vars: map[string]string{"AJS_TOKEN": "env"}, wantURL: defaultAPIURL, wantToken: "env"},
		{name: "stored login", stored: &credentials{APIURL: "http://stored/", Token: "stored"}, wantURL: "http://stored", wantToken: "stored"},
		{
			name:   "env wins over stored",
			vars:   map[string]string{"AJS_TOKEN": "env", "AJS_API_URL": "http://env"},
			stored: &credentials{APIURL: "http://stored", Token: "stored"}, wantURL: "http://env", wantToken: "env",
		},
		{
			name:   "flag wins",
			vars:   map[string]string{"AJS_API_URL": "http://env"},
			stored: &credentials{APIURL: "http://stored", Token: "stored"}, apiFlag: "http://flag", wantURL: "http://flag", wantToken: "stored",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := testEnv(t, tt.vars)
			if tt.stored != nil {
				if _, err := saveCredentials(env, *tt.stored); err != nil {
					t.Fatal(err)
				}
			}
			rec := &recordingTransport{}
			env.HTTP = &http.Client{Transport: rec}
			c := &cmdEnv{name: "test", stdout: io.Discard, stderr: io.Discard, env: env.withDefaults(), apiFlag: tt.apiFlag}
			cl, err := c.connect()
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) || toCLIError(err).exit != exitAuth {
					t.Fatalf("err = %v, want %q with exit 3", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if cl.url != tt.wantURL {
				t.Fatalf("url = %q, want %q", cl.url, tt.wantURL)
			}
			_, _ = cl.auth.WhoAmI(context.Background(), connect.NewRequest(&ajsv1.WhoAmIRequest{}))
			if rec.auth != "Bearer "+tt.wantToken || !strings.HasPrefix(rec.url, tt.wantURL+"/") {
				t.Fatalf("sent %q to %q; want token %q at %q", rec.auth, rec.url, tt.wantToken, tt.wantURL)
			}
		})
	}
}

// recordingTransport records the last request and answers 404.
type recordingTransport struct {
	auth, url string
}

func (r *recordingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	r.auth = req.Header.Get("Authorization")
	r.url = req.URL.String()
	return &http.Response{
		StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader("")),
		Header: http.Header{}, Request: req,
	}, nil
}

func TestToCLIError(t *testing.T) {
	tests := []struct {
		err      error
		code     string
		exit     int
		contains string
	}{
		{connect.NewError(connect.CodeNotFound, errors.New("run not found")), "not_found", exitFail, "run not found"},
		{connect.NewError(connect.CodeInvalidArgument, errors.New("inputs: missing topic")), "invalid_argument", exitFail, "missing topic"},
		{connect.NewError(connect.CodeUnauthenticated, errors.New("a valid API token is required")), "unauthenticated", exitAuth, "valid API token"},
		{connect.NewError(connect.CodePermissionDenied, errors.New(`token lacks scope "run"`)), "permission_denied", exitAuth, "lacks scope"},
		{connect.NewError(connect.CodeUnavailable, errors.New("dial tcp: refused")), "unavailable", exitFail, "could not be reached"},
		{usageErr("bad flag"), "invalid_argument", exitUsage, "bad flag"},
		{errors.New("boom"), "internal", exitFail, "boom"},
	}
	for _, tt := range tests {
		got := toCLIError(tt.err)
		if got.code != tt.code || got.exit != tt.exit || !strings.Contains(got.message, tt.contains) {
			t.Errorf("toCLIError(%v) = %+v", tt.err, got)
		}
	}
}

func TestErrorOutput(t *testing.T) {
	env := testEnv(t, nil)
	code, stdout, stderr := runCLI(t, env, "status", "not-a-uuid")
	if code != exitUsage || stdout != "" || !strings.HasPrefix(stderr, "ajs status: ") || !strings.Contains(stderr, "not a UUID") {
		t.Fatalf("human error: %d %q %q", code, stdout, stderr)
	}
	code, _, stderr = runCLI(t, env, "status", "not-a-uuid", "--json")
	if code != exitUsage || !strings.HasPrefix(stderr, `{"error":{"code":"invalid_argument","message":`) {
		t.Fatalf("json error: %d %q", code, stderr)
	}
}

// TestJSONParseErrors checks that with --json, wherever it appears, every
// parse error is exactly one JSON error object on stderr and nothing else.
func TestJSONParseErrors(t *testing.T) {
	env := testEnv(t, map[string]string{"AJS_TOKEN": "x"})
	tests := []struct {
		name    string
		args    []string
		message string
	}{
		{"missing argument", []string{"status", "--json"}, "want 1 argument(s), got 0"},
		{"too many arguments", []string{"cancel", "a", "b", "--json"}, "want 1 argument(s), got 2"},
		{"unknown flag", []string{"runs", "--json", "--nope"}, "flag provided but not defined: -nope"},
		{"unknown flag before --json", []string{"runs", "--nope", "--json"}, "flag provided but not defined: -nope"},
		{"invalid int", []string{"runs", "--json", "--limit", "nope"}, `invalid value "nope" for flag -limit`},
		{"invalid int before --json", []string{"runs", "--limit", "nope", "--json"}, `invalid value "nope" for flag -limit`},
		{"invalid duration", []string{"run", "digest", "--poll", "soon", "--json"}, `invalid value "soon" for flag -poll`},
		{"missing flag value", []string{"logs", "--json", "--task"}, "flag needs an argument: -task"},
		{"json=true", []string{"status", "--json=true"}, "want 1 argument(s)"},
		{"single dash", []string{"approve", "-json", "x"}, "want 2 argument(s), got 1"},
		{"post-parse check", []string{"runs", "--limit", "0", "--json"}, "--limit must be 1 to 500"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, stdout, stderr := runCLI(t, env, tt.args...)
			if code != exitUsage || stdout != "" {
				t.Fatalf("code %d, stdout %q; want 2 and no stdout", code, stdout)
			}
			var got struct {
				Error struct{ Code, Message string } `json:"error"`
			}
			dec := json.NewDecoder(strings.NewReader(stderr))
			if err := dec.Decode(&got); err != nil {
				t.Fatalf("stderr is not JSON: %q (%v)", stderr, err)
			}
			if dec.More() {
				t.Fatalf("stderr has more than one JSON value: %q", stderr)
			}
			if rest, _ := io.ReadAll(dec.Buffered()); strings.TrimSpace(string(rest)) != "" {
				t.Fatalf("stderr has text after the JSON error: %q", rest)
			}
			if got.Error.Code != "invalid_argument" || !strings.Contains(got.Error.Message, tt.message) {
				t.Fatalf("error = %+v, want invalid_argument containing %q", got.Error, tt.message)
			}
		})
	}
}

func TestHumanParseErrorsAndHelp(t *testing.T) {
	env := testEnv(t, nil)
	code, stdout, stderr := runCLI(t, env, "runs", "--limit", "nope")
	if code != exitUsage || stdout != "" || !strings.HasPrefix(stderr, `ajs runs: invalid value "nope" for flag -limit`) || !strings.Contains(stderr, "usage: ajs runs") {
		t.Fatalf("human parse error: %d %q %q", code, stdout, stderr)
	}
	if n := strings.Count(stderr, "usage: ajs runs"); n != 1 {
		t.Fatalf("usage printed %d times: %q", n, stderr)
	}
	for _, flagName := range []string{"-h", "--help"} {
		code, stdout, stderr = runCLI(t, env, "status", flagName)
		if code != exitOK || !strings.HasPrefix(stdout, "usage: ajs status") || stderr != "" {
			t.Fatalf("%s: %d %q %q", flagName, code, stdout, stderr)
		}
	}
}

func TestWantsJSON(t *testing.T) {
	tests := []struct {
		args []string
		want bool
	}{
		{nil, false},
		{[]string{"--json"}, true},
		{[]string{"-json"}, true},
		{[]string{"--json=true"}, true},
		{[]string{"--json=false"}, false},
		{[]string{"--json", "--json=false"}, false},
		{[]string{"--", "--json"}, false},
		{[]string{"json"}, false},
		{[]string{"--jsonx"}, false},
	}
	for _, tt := range tests {
		if got := wantsJSON(tt.args); got != tt.want {
			t.Errorf("wantsJSON(%q) = %v, want %v", tt.args, got, tt.want)
		}
	}
}

func TestUsageErrors(t *testing.T) {
	const runID = "0b7f3f4e-8f3a-4c1e-9d55-2a0f6b1c2d3e"
	env := testEnv(t, map[string]string{"AJS_TOKEN": "x"})
	tests := []struct {
		name       string
		args       []string
		wantStderr string
	}{
		{"run without job", []string{"run"}, "want 1 argument(s), got 0"},
		{"run two jobs", []string{"run", "a", "b"}, "want 1 argument(s), got 2"},
		{"run bad poll", []string{"run", "a", "--poll", "0s"}, "--poll must be positive"},
		{"run bad version", []string{"run", "a", "--version", "-1"}, "--version must be"},
		{"run bad input", []string{"run", "a", "--input", "{"}, "must be a JSON object"},
		{"run unknown flag", []string{"run", "a", "--token", "x"}, "flag provided but not defined: -token"},
		{"runs bad status", []string{"runs", "--status", "done"}, `unknown status "done"`},
		{"runs bad limit", []string{"runs", "--limit", "0"}, "--limit must be 1 to 500"},
		{"status bad id", []string{"status", "x"}, "not a UUID"},
		{"logs item without task", []string{"logs", runID, "--item", "1"}, "--item needs --task"},
		{"logs bad attempt", []string{"logs", runID, "--attempt", "-2"}, "non-negative"},
		{"cancel without run", []string{"cancel"}, "want 1 argument(s)"},
		{"retry without run", []string{"retry"}, "want 1 argument(s)"},
		{"retry bad run", []string{"retry", "x"}, "not a UUID"},
		{"retry blank from", []string{"retry", runID, "--from", " "}, "--from must name a task"},
		{"retry bad poll", []string{"retry", runID, "--wait", "--poll", "0s"}, "--poll must be positive"},
		{"retry bad timeout", []string{"retry", runID, "--timeout", "-1s"}, "--timeout must not be negative"},
		{"approve without task", []string{"approve", runID}, "want 2 argument(s), got 1"},
		{"approve bad run", []string{"approve", "x", "t"}, "not a UUID"},
		{"approve long comment", []string{"approve", runID, "t", "--comment", strings.Repeat("c", 2001)}, "longer than 2000"},
		{"reject without reason", []string{"reject", runID, "t"}, "--reason is required"},
		{"reject blank reason", []string{"reject", runID, "t", "--reason", "  "}, "--reason is required"},
		{"explain without run", []string{"explain"}, "want 1 argument(s)"},
		{"deploy without module", []string{"deploy"}, "want 1 argument(s)"},
		{"deploy without code ref", []string{"deploy", "jobs.daily"}, "--code-ref or AJS_CODE_REF is required"},
		{"deploy blank python", []string{"deploy", "jobs.daily", "--code-ref", "img:1", "--python", " "}, "--python must name a command"},
		{"deploy note without paused", []string{"deploy", "jobs.daily", "--code-ref", "img:1", "--pause-note", "later"}, "--pause-note needs --paused"},
		{"login with argument", []string{"login", "ajs_secret"}, "want 0 argument(s), got 1"},
		{"login token flag", []string{"login", "--token", "ajs_secret"}, "flag provided but not defined: -token"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, _, stderr := runCLI(t, env, tt.args...)
			if code != exitUsage || !strings.Contains(stderr, tt.wantStderr) {
				t.Fatalf("code %d, stderr %q; want 2 and %q", code, stderr, tt.wantStderr)
			}
			// A token passed by mistake is never echoed back.
			if strings.Contains(stderr, "ajs_secret") {
				t.Fatalf("stderr echoes the token: %q", stderr)
			}
		})
	}
}

func TestNoToken(t *testing.T) {
	const runID = "0b7f3f4e-8f3a-4c1e-9d55-2a0f6b1c2d3e"
	env := testEnv(t, nil)
	for _, args := range [][]string{
		{"runs"}, {"status", runID}, {"run", "digest"}, {"logs", runID}, {"cancel", runID}, {"retry", runID},
		{"explain", runID}, {"approve", runID, "t"}, {"reject", runID, "t", "--reason", "no"},
		{"deploy", "jobs.daily", "--code-ref", "img:1"},
	} {
		code, _, stderr := runCLI(t, env, args...)
		if code != exitAuth || !strings.Contains(stderr, "no API token: run ajs login or set AJS_TOKEN") {
			t.Errorf("%v: code %d, stderr %q", args, code, stderr)
		}
	}
}

func TestFlagsAfterArguments(t *testing.T) {
	c := &cmdEnv{name: "run", stdout: io.Discard, stderr: io.Discard}
	fs := c.flags("usage")
	wait := fs.Bool("wait", false, "")
	input := fs.String("input", "", "")
	pos, ok := c.parse(fs, []string{"--json", "digest", "--wait", "--input", `{"a":1}`}, 1)
	if !ok || len(pos) != 1 || pos[0] != "digest" || !*wait || *input != `{"a":1}` || !c.json {
		t.Fatalf("parse = %v, %v; wait %v input %q json %v", pos, ok, *wait, *input, c.json)
	}
}

func TestBuildSpec(t *testing.T) {
	spec := []byte(`{"name": "digest", "tasks": [{"id": "fetch"}]}`)
	tests := []struct {
		name     string
		python   []string
		job      string
		out      []byte
		execErr  error
		wantArgs string
		wantErr  string
	}{
		{name: "default", python: []string{"python3"}, out: spec, wantArgs: "python3 -m ajs.cli spec jobs.digest"},
		{name: "uv and job", python: []string{"uv", "run", "python"}, job: "digest", out: spec, wantArgs: "uv run python -m ajs.cli spec jobs.digest --job digest"},
		{name: "sdk fails", python: []string{"python3"}, execErr: errors.New("exit status 1"), wantErr: "could not build the spec of jobs.digest"},
		{name: "not json", python: []string{"python3"}, out: []byte("Traceback"), wantErr: "not a JSON object"},
		{name: "no name", python: []string{"python3"}, out: []byte(`{"tasks": []}`), wantErr: "no job name"},
		{name: "other job", python: []string{"python3"}, job: "weekly", out: spec, wantErr: `asked for job "weekly"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var gotArgs string
			env := Env{Exec: func(_ context.Context, name string, args []string, _ io.Writer) ([]byte, error) {
				gotArgs = strings.Join(append([]string{name}, args...), " ")
				return tt.out, tt.execErr
			}}
			got, name, err := buildSpec(context.Background(), env, tt.python, "jobs.digest", tt.job, io.Discard)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if gotArgs != tt.wantArgs {
				t.Fatalf("exec = %q, want %q", gotArgs, tt.wantArgs)
			}
			if name != "digest" || got.GetFields()["tasks"] == nil {
				t.Fatalf("spec = %v, name %q", got, name)
			}
		})
	}
}

// TestBuildSpecWithPythonSDK runs the real Python SDK on an example job,
// when uv is installed.
func TestBuildSpecWithPythonSDK(t *testing.T) {
	uv, err := exec.LookPath("uv")
	if err != nil {
		t.Skip("uv is not installed")
	}
	sdk, err := filepath.Abs("../../sdk/python")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PYTHONPATH", filepath.Join(sdk, "examples"))
	env := Env{Exec: execCommand}
	var stderr bytes.Buffer
	spec, name, err := buildSpec(context.Background(), env, []string{uv, "run", "--frozen", "--project", sdk, "python"}, "linear", "", &stderr)
	if err != nil {
		t.Fatalf("buildSpec: %v\nSDK stderr: %s", err, stderr.String())
	}
	if name != "linear" || len(spec.GetFields()["tasks"].GetListValue().GetValues()) == 0 {
		t.Fatalf("spec %q = %v", name, spec)
	}
}

func TestExecCommandDropsToken(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses sh")
	}
	t.Setenv("AJS_TOKEN", "ajs_secret")
	t.Setenv("AJS_TEST_MARKER", "kept")
	out, err := execCommand(context.Background(), "sh", []string{"-c", `printf '%s|%s' "$AJS_TOKEN" "$AJS_TEST_MARKER"`}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != "|kept" {
		t.Fatalf("child saw %q; want the token dropped and other variables kept", out)
	}
}
