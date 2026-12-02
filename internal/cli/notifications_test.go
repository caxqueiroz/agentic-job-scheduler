package cli

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/caxqueiroz/agentic-job-scheduler/internal/api"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/auth"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/notify"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/secretbox"
)

const testWebhookURL = "https://hooks.slack.com/services/T0000/B0000/XXXXXXXX"

// fakeSlack stands in for Slack's incoming webhooks.
type fakeSlack struct {
	srv    *httptest.Server
	mu     sync.Mutex
	status int
	posts  int
}

func newFakeSlack(t *testing.T, status int) *fakeSlack {
	t.Helper()
	f := &fakeSlack{status: status}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		f.mu.Lock()
		f.posts++
		f.mu.Unlock()
		w.WriteHeader(f.status)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

// alertsAPI is the test API with a secret key and a local Slack.
func alertsAPI(t *testing.T, slackStatus int) (*testAPI, *fakeSlack) {
	t.Helper()
	slack := newFakeSlack(t, slackStatus)
	box, err := secretbox.ParseKey(base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32)))
	if err != nil {
		t.Fatal(err)
	}
	return newTestAPI(t, func(d *api.Deps) {
		d.SecretKey = box
		d.Slack = notify.Slack{Override: slack.srv.URL}
	}), slack
}

// runCLIStdin is runCLI with stdin set.
func runCLIStdin(t *testing.T, env Env, stdin string, args ...string) (int, string, string) {
	t.Helper()
	env.Stdin = strings.NewReader(stdin)
	return runCLI(t, env, args...)
}

func TestNotificationCommands(t *testing.T) {
	a, slack := alertsAPI(t, http.StatusOK)
	env := a.env(map[string]string{"AJS_TOKEN": a.token("team-a", auth.ScopeAdmin)})
	urlFile := filepath.Join(t.TempDir(), "hook.txt")
	if err := os.WriteFile(urlFile, []byte("  "+testWebhookURL+"  \nsecond line\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	run := func(stdin string, wantCode int, args ...string) (string, string) {
		t.Helper()
		code, stdout, stderr := runCLIStdin(t, env, stdin, args...)
		if code != wantCode {
			t.Fatalf("%v: code %d, want %d (stdout %q, stderr %q)", args, code, wantCode, stdout, stderr)
		}
		if strings.Contains(stdout+stderr, "XXXXXXXX") {
			t.Fatalf("%v: the webhook URL appears in the output: %q %q", args, stdout, stderr)
		}
		return stdout, stderr
	}

	if out, _ := run("", exitOK, "notifications", "show"); out != "Slack: not set\n" {
		t.Fatalf("show before set = %q", out)
	}
	if out, _ := run("", exitOK, "notifications", "slack", "delete"); out != "Slack: not set\n" {
		t.Fatalf("delete with nothing set = %q", out)
	}
	run("", exitFail, "notifications", "test")

	out, _ := run(testWebhookURL+"\n", exitOK, "notifications", "slack", "set")
	if want := "Slack: set (hooks.slack.com)\nEvents: all\nJobs: all\n"; out != want {
		t.Fatalf("set from stdin = %q, want %q", out, want)
	}
	out, _ = run("", exitOK, "notifications", "slack", "set", "--url-file", urlFile, "--events", "run_failed,run_late")
	if want := "Slack: set (hooks.slack.com)\nEvents: run_failed, run_late\nJobs: all\n"; out != want {
		t.Fatalf("set from file = %q, want %q", out, want)
	}
	out, _ = run("", exitOK, "notifications", "show")
	if !strings.Contains(out, "Events: run_failed, run_late") {
		t.Fatalf("show = %q", out)
	}
	out, _ = run("", exitOK, "notifications", "show", "--json")
	var v notificationsView
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		t.Fatalf("show --json: %v in %q", err, out)
	}
	if !v.SlackSet || v.SlackHost != "hooks.slack.com" || len(v.Events) != 2 {
		t.Fatalf("show --json = %+v", v)
	}

	if out, _ := run("", exitOK, "notifications", "test"); out != "Sent a test alert (Slack answered 200).\n" {
		t.Fatalf("test = %q", out)
	}
	if slack.posts != 1 {
		t.Fatalf("Slack got %d posts, want 1", slack.posts)
	}

	if out, _ := run("", exitOK, "notifications", "slack", "delete"); out != "Slack: not set\n" {
		t.Fatalf("delete = %q", out)
	}
	if out, _ := run("", exitOK, "notifications", "slack", "delete", "--json"); !strings.Contains(out, `"slack_set": false`) {
		t.Fatalf("second delete --json = %q", out)
	}
	if _, stderr := run("", exitFail, "notifications", "test"); !strings.Contains(stderr, "no Slack webhook is set") {
		t.Fatalf("test with none set: stderr %q", stderr)
	}
}

func TestNotificationsSlackRefuses(t *testing.T) {
	a, _ := alertsAPI(t, http.StatusNotFound)
	env := a.env(map[string]string{"AJS_TOKEN": a.token("team-a", auth.ScopeAdmin)})
	if code, _, stderr := runCLIStdin(t, env, testWebhookURL+"\n", "notifications", "slack", "set"); code != exitOK {
		t.Fatalf("set: code %d, stderr %q", code, stderr)
	}
	code, _, stderr := runCLI(t, env, "notifications", "test")
	if code != exitFail || !strings.Contains(stderr, "slack answered HTTP 404") {
		t.Fatalf("test: code %d, stderr %q", code, stderr)
	}
}

func TestNotificationsNeedSecretKey(t *testing.T) {
	a := newTestAPI(t)
	env := a.env(map[string]string{"AJS_TOKEN": a.token("team-a", auth.ScopeAdmin)})
	code, _, stderr := runCLIStdin(t, env, testWebhookURL+"\n", "notifications", "slack", "set")
	if code != exitFail || !strings.Contains(stderr, "AJS_SECRET_KEY") || strings.Contains(stderr, "XXXXXXXX") {
		t.Fatalf("set without key: code %d, stderr %q", code, stderr)
	}
}

func TestSlackSetRejectsURLArgument(t *testing.T) {
	a := newTestAPI(t)
	env := a.env(map[string]string{"AJS_TOKEN": a.token("team-a", auth.ScopeAdmin)})
	for _, args := range [][]string{
		{"notifications", "slack", "set", testWebhookURL},
		{"notifications", "slack", "set", "--url", testWebhookURL},
		{"notifications", "slack", "set", "--url=" + testWebhookURL},
	} {
		code, stdout, stderr := runCLIStdin(t, env, "", args...)
		if code != exitUsage {
			t.Fatalf("%v: code %d, want %d", args[2:], code, exitUsage)
		}
		if strings.Contains(stdout+stderr, "XXXXXXXX") {
			t.Fatalf("%v echoed the URL: %q %q", args[2:], stdout, stderr)
		}
	}
}

func TestNotificationsUsage(t *testing.T) {
	a := newTestAPI(t)
	env := a.env(map[string]string{"AJS_TOKEN": a.token("team-a", auth.ScopeAdmin)})
	tests := []struct {
		name  string
		stdin string
		args  []string
	}{
		{"no subcommand", "", []string{"notifications"}},
		{"unknown subcommand", "", []string{"notifications", "mute"}},
		{"slack alone", "", []string{"notifications", "slack"}},
		{"slack unknown", "", []string{"notifications", "slack", "rename"}},
		{"show with argument", "", []string{"notifications", "show", "x"}},
		{"empty stdin", "\n", []string{"notifications", "slack", "set"}},
		{"too long", strings.Repeat("a", 3000), []string{"notifications", "slack", "set"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if code, _, _ := runCLIStdin(t, env, tt.stdin, tt.args...); code != exitUsage {
				t.Fatalf("code %d, want %d", code, exitUsage)
			}
		})
	}
	if code, _, stderr := runCLI(t, env, "notifications", "slack", "set", "--url-file", filepath.Join(t.TempDir(), "missing")); code != exitFail || !strings.Contains(stderr, "--url-file") {
		t.Fatalf("missing file: code %d, stderr %q", code, stderr)
	}
}

func TestEventsText(t *testing.T) {
	tests := []struct {
		events []string
		want   string
	}{
		{nil, "all"},
		{[]string{"run_late", "run_failed", "calendar_coverage_ending"}, "all"},
		{[]string{"calendar_coverage_ending", "run_late", "run_failed"}, "all"},
		{[]string{"run_failed"}, "run_failed"},
		{[]string{"run_late", "run_failed"}, "run_late, run_failed"},
	}
	for _, tt := range tests {
		if got := eventsText(tt.events); got != tt.want {
			t.Errorf("eventsText(%v) = %q, want %q", tt.events, got, tt.want)
		}
	}
}
