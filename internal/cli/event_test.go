package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/auth"
)

func TestEventSendUsage(t *testing.T) {
	env := testEnv(t, map[string]string{"AJS_API_URL": "http://127.0.0.1:1", "AJS_TOKEN": "x"})
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"bad json", []string{"event", "send", "digest", "month_end_close", "--body", "{nope"}, "--body is not valid JSON"},
		{"both flags", []string{"event", "send", "digest", "month_end_close", "--body", "1", "--body-file", "x.json"}, "not both"},
		{"missing file", []string{"event", "send", "digest", "month_end_close", "--body-file", "/no/such/file.json"}, "--body-file"},
		{"no name", []string{"event", "send", "digest"}, "argument"},
		{"unknown subcommand", []string{"event", "burn"}, "unknown event command"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, stdout, stderr := runCLI(t, env, tt.args...)
			mustCode(t, tt.name, code, 2, stdout, stderr)
			if !strings.Contains(stderr, tt.want) {
				t.Fatalf("stderr = %q, want it to contain %q", stderr, tt.want)
			}
		})
	}
}

func TestEventSendAndStatusAgainstAPI(t *testing.T) {
	a := newTestAPI(t)
	admin := a.token("team-a", auth.ScopeAdmin)
	env := a.env(map[string]string{"AJS_TOKEN": admin})
	var sdkArgs []string
	env.Exec = sdkExec(linearSpec(t), &sdkArgs)
	code, stdout, stderr := runCLI(t, env, "deploy", "linear", "--code-ref", "registry.example/jobs:1")
	mustCode(t, "deploy", code, 0, stdout, stderr)

	// No run waits yet.
	code, stdout, stderr = runCLI(t, env, "event", "send", "linear", "month_end_close")
	mustCode(t, "send without waiter", code, 0, stdout, stderr)
	if !strings.Contains(stdout, "Delivered:  no run is waiting for it; it will count for waits that accept it (accept_since)") {
		t.Fatalf("stdout = %q", stdout)
	}

	code, stdout, stderr = runCLI(t, env, "run", "linear", "--input", validInput, "--json")
	mustCode(t, "run", code, 0, stdout, stderr)
	runID := decode[runView](t, "run", stdout).RunID
	started := time.Now().UTC().Truncate(time.Second)
	if err := a.q.UpsertEventWait(context.Background(), db.UpsertEventWaitParams{
		NamespaceID: a.namespaceID("team-a"), RunID: uuid.MustParse(runID), TaskID: "close", Name: "month_end_close",
		Since: started, StartedAt: started, Deadline: started.Add(10 * time.Hour), Status: "waiting",
	}); err != nil {
		t.Fatal(err)
	}

	code, stdout, stderr = runCLI(t, env, "status", runID)
	mustCode(t, "status", code, 0, stdout, stderr)
	if !strings.Contains(stdout, "close  waiting for event month_end_close since ") {
		t.Fatalf("status = %q", stdout)
	}

	code, stdout, stderr = runCLI(t, env, "event", "send", "linear", "month_end_close", "--body", `{"total":3}`, "--json")
	mustCode(t, "send", code, 0, stdout, stderr)
	got := decode[eventSendView](t, "send", stdout)
	if got.EventID == "" || len(got.DeliveredTo) != 1 || got.DeliveredTo[0] != runID {
		t.Fatalf("send = %+v", got)
	}

	// A name the API refuses is reported as an API error.
	code, stdout, stderr = runCLI(t, env, "event", "send", "linear", "Bad-Name")
	mustCode(t, "bad name", code, 1, stdout, stderr)
	if !strings.Contains(stderr, "ajs event send:") {
		t.Fatalf("stderr = %q", stderr)
	}
}

func TestParseEventBodyMeasuresCompactJSON(t *testing.T) {
	// Pretty-printed: well over 64 KiB raw, about 40 KiB compact.
	var pretty strings.Builder
	pretty.WriteString("{\n")
	for i := 0; i < 2000; i++ {
		if i > 0 {
			pretty.WriteString(",\n")
		}
		pretty.WriteString(fmt.Sprintf("          \"k%04d\":          \"synthetic-value\"", i))
	}
	pretty.WriteString("\n}\n")
	if pretty.Len() <= maxEventBodyBytes {
		t.Fatalf("test body is only %d bytes", pretty.Len())
	}
	path := filepath.Join(t.TempDir(), "body.json")
	if err := os.WriteFile(path, []byte(pretty.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := parseEventBody("", false, path, true); err != nil {
		t.Fatalf("pretty body whose compact form fits was refused: %v", err)
	}
	big := `"` + strings.Repeat("x", maxEventBodyBytes) + `"`
	if _, err := parseEventBody(big, true, "", false); err == nil || !strings.Contains(err.Error(), "64 KiB") {
		t.Fatalf("oversized compact body: err = %v", err)
	}
}
