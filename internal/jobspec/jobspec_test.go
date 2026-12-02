package jobspec

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
)

// Fixtures are written by the Python SDK: sdk/python/tests/gen_fixtures.py.
const fixtureDir = "../../testdata/jobspec"

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(fixtureDir, name))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	return data
}

func TestCanonicalizeVectors(t *testing.T) {
	var vectors []struct {
		Name      string          `json:"name"`
		Input     json.RawMessage `json:"input"`
		Canonical string          `json:"canonical"`
	}
	if err := json.Unmarshal(readFixture(t, "jcs_vectors.json"), &vectors); err != nil {
		t.Fatalf("decode vectors: %v", err)
	}
	if len(vectors) == 0 {
		t.Fatal("no vectors")
	}
	for _, v := range vectors {
		t.Run(v.Name, func(t *testing.T) {
			got, err := Canonicalize(v.Input)
			if err != nil {
				t.Fatalf("Canonicalize: %v", err)
			}
			if string(got) != v.Canonical {
				t.Errorf("Canonicalize(%s)\n got %s\nwant %s", v.Input, got, v.Canonical)
			}
		})
	}
}

func TestCanonicalizeRejects(t *testing.T) {
	tests := []struct {
		name  string
		input string
	}{
		{"invalid json", `{"a":`},
		{"trailing data", `{} {}`},
		{"number out of range", `1e400`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := Canonicalize([]byte(tt.input)); err == nil {
				t.Errorf("Canonicalize(%s) succeeded, want an error", tt.input)
			}
		})
	}
}

func taskByID(t *testing.T, spec *ajsv1.JobSpec, id string) *ajsv1.TaskSpec {
	t.Helper()
	for _, task := range spec.GetTasks() {
		if task.GetId() == id {
			return task
		}
	}
	t.Fatalf("spec %q has no task %q", spec.GetName(), id)
	return nil
}

func TestDecodePythonFixtures(t *testing.T) {
	tests := []struct {
		file  string
		name  string
		tasks int
		edges int
		check func(t *testing.T, spec *ajsv1.JobSpec)
	}{
		{
			file: "linear.json", name: "linear", tasks: 3, edges: 2,
			check: func(t *testing.T, spec *ajsv1.JobSpec) {
				if got := spec.GetSchedule().GetCron(); got != "0 6 * * MON-FRI" {
					t.Errorf("cron = %q", got)
				}
				fetch := taskByID(t, spec, "fetch")
				if got := fetch.GetInputs()["url"].GetJobInput().GetField(); got != "url" {
					t.Errorf("fetch url input = %q", got)
				}
				if got := fetch.GetRetry().GetMaximumAttempts(); got != 4 {
					t.Errorf("fetch maximum attempts = %d, want 4", got)
				}
				if got := fetch.GetTimeouts().GetHeartbeat().AsDuration().Seconds(); got != 30 {
					t.Errorf("fetch heartbeat = %vs", got)
				}
				summarize := taskByID(t, spec, "summarize")
				if summarize.GetKind() != ajsv1.TaskKind_TASK_KIND_LLM {
					t.Errorf("summarize kind = %v", summarize.GetKind())
				}
				if got := summarize.GetRetry().GetInitialInterval().AsDuration().Milliseconds(); got != 1500 {
					t.Errorf("summarize initial interval = %dms", got)
				}
				if got := summarize.GetInputs()["style"].GetLiteral().GetStringValue(); got != "short" {
					t.Errorf("summarize style = %q", got)
				}
				publish := taskByID(t, spec, "publish")
				if publish.GetIdempotency().GetMode() != ajsv1.IdempotencyMode_IDEMPOTENCY_MODE_KEYED {
					t.Errorf("publish idempotency = %v", publish.GetIdempotency())
				}
				ref := publish.GetInputs()["summary"].GetTaskOutput()
				if ref.GetTask() != "summarize" || ref.GetOutput() != "summary" {
					t.Errorf("publish summary input = %v", ref)
				}
			},
		},
		{
			file: "fan_out_in.json", name: "fan-out-in", tasks: 4, edges: 3,
			check: func(t *testing.T, spec *ajsv1.JobSpec) {
				summarize := taskByID(t, spec, "summarize")
				fan := summarize.GetFanOut()
				if fan.GetItemInput() != "doc" || fan.GetMaxParallel() != 4 {
					t.Errorf("summarize fan-out = %v", fan)
				}
				if got := fan.GetItems().GetTaskOutput().GetTask(); got != "list_docs" {
					t.Errorf("summarize fans out over %q", got)
				}
				if summarize.GetInputs()["doc"].GetItem() == nil {
					t.Error("summarize doc input is not the fan-out item")
				}
				translate := taskByID(t, spec, "translate")
				if got := len(translate.GetFanOut().GetItems().GetLiteral().GetListValue().GetValues()); got != 3 {
					t.Errorf("translate fans out over %d literal items, want 3", got)
				}
				combine := taskByID(t, spec, "combine")
				if got := combine.GetInputs()["summaries"].GetTaskOutput().GetTask(); got != "summarize" {
					t.Errorf("combine summaries from %q", got)
				}
			},
		},
		{
			file: "conditional.json", name: "conditional", tasks: 4, edges: 3,
			check: func(t *testing.T, spec *ajsv1.JobSpec) {
				ops := map[string]ajsv1.ConditionOp{}
				for _, edge := range spec.GetEdges() {
					ops[edge.GetTo()] = edge.GetCondition().GetOp()
				}
				want := map[string]ajsv1.ConditionOp{
					"open_issue":   ajsv1.ConditionOp_CONDITION_OP_EQUALS,
					"answer":       ajsv1.ConditionOp_CONDITION_OP_IN,
					"page_on_call": ajsv1.ConditionOp_CONDITION_OP_IS_TRUE,
				}
				for to, op := range want {
					if ops[to] != op {
						t.Errorf("edge to %s: op = %v, want %v", to, ops[to], op)
					}
				}
				page := taskByID(t, spec, "page_on_call")
				if got := page.GetRetry().GetMaximumAttempts(); got != 1 {
					t.Errorf("not idempotent task has %d attempts, want 1", got)
				}
			},
		},
		{
			file: "approval.json", name: "approval", tasks: 4, edges: 4,
			check: func(t *testing.T, spec *ajsv1.JobSpec) {
				review := taskByID(t, spec, "review")
				if review.GetKind() != ajsv1.TaskKind_TASK_KIND_APPROVAL {
					t.Errorf("review kind = %v", review.GetKind())
				}
				if got := review.GetTimeouts().GetApprovalWait().AsDuration().Hours(); got != 48 {
					t.Errorf("review wait = %vh, want 48h", got)
				}
				if got := review.GetConfig().GetFields()["message"].GetStringValue(); got != "Publish this draft?" {
					t.Errorf("review message = %q", got)
				}
			},
		},
		{
			file: "event_wait.json", name: "event-wait", tasks: 2, edges: 1,
			check: func(t *testing.T, spec *ajsv1.JobSpec) {
				closeTask := taskByID(t, spec, "close")
				if closeTask.GetKind() != ajsv1.TaskKind_TASK_KIND_EVENT {
					t.Errorf("close kind = %v", closeTask.GetKind())
				}
				if got := closeTask.GetTimeouts().GetEventWait().AsDuration(); got != 10*time.Hour {
					t.Errorf("close event wait = %v, want 10h", got)
				}
				fields := closeTask.GetConfig().GetFields()
				if got := fields["name"].GetStringValue(); got != "month_end_close" {
					t.Errorf("event name = %q", got)
				}
				if got := fields["accept_since"].GetStringValue(); got != "432000s" {
					t.Errorf("accept_since = %q", got)
				}
				if err := CheckEventTasks(spec); err != nil {
					t.Errorf("CheckEventTasks: %v", err)
				}
			},
		},
		{
			file: "edge_numbers.json", name: "edge-numbers", tasks: 3, edges: 2,
			check: func(t *testing.T, spec *ajsv1.JobSpec) {
				score := taskByID(t, spec, "score")
				awkward := score.GetConfig().GetFields()["awkward"].GetStructValue().GetFields()
				if got := awkward["big"].GetNumberValue(); got != 1e21 {
					t.Errorf("big = %v", got)
				}
				if got := awkward["max_safe"].GetNumberValue(); got != 1<<53 {
					t.Errorf("max_safe = %v", got)
				}
				if got := awkward["\U0001f600 emoji"].GetStringValue(); got != "\U0001f600" {
					t.Errorf("emoji = %q", got)
				}
				if got := score.GetTimeouts().GetStartToClose().AsDuration().Microseconds(); got != 1000 {
					t.Errorf("start to close = %dus", got)
				}
			},
		},
		{
			file: "late_run.json", name: "late-run", tasks: 1, edges: 0,
			check: func(t *testing.T, spec *ajsv1.JobSpec) {
				if got := spec.GetLateAfter().AsDuration(); got != 30*time.Minute {
					t.Errorf("late_after = %v, want 30m", got)
				}
				if err := CheckLateAfter(spec); err != nil {
					t.Errorf("CheckLateAfter: %v", err)
				}
			},
		},
		{
			file: "business_day.json", name: "business-day", tasks: 1, edges: 0,
			check: func(t *testing.T, spec *ajsv1.JobSpec) {
				s := spec.GetSchedule()
				if s.GetCalendar() != "br" || s.GetBusinessDay().GetN() != 1 || s.GetBusinessDay().GetAt() != "10:00" || s.GetCron() != "" {
					t.Errorf("schedule = %v", s)
				}
			},
		},
		{file: "explicit_defaults.json", name: "linear", tasks: 3, edges: 2},
	}
	for _, tt := range tests {
		t.Run(tt.file, func(t *testing.T) {
			spec, err := DecodeVerified(readFixture(t, tt.file))
			if err != nil {
				t.Fatalf("DecodeVerified: %v", err)
			}
			if spec.GetName() != tt.name {
				t.Errorf("name = %q, want %q", spec.GetName(), tt.name)
			}
			if got := len(spec.GetTasks()); got != tt.tasks {
				t.Errorf("tasks = %d, want %d", got, tt.tasks)
			}
			if got := len(spec.GetEdges()); got != tt.edges {
				t.Errorf("edges = %d, want %d", got, tt.edges)
			}
			if !strings.HasPrefix(spec.GetVersion(), VersionPrefix) {
				t.Errorf("version = %q", spec.GetVersion())
			}
			if tt.check != nil {
				tt.check(t, spec)
			}
		})
	}
}

func TestExplicitDefaultsHashLikeOmittedDefaults(t *testing.T) {
	linear, err := Decode(readFixture(t, "linear.json"))
	if err != nil {
		t.Fatal(err)
	}
	explicit, err := Decode(readFixture(t, "explicit_defaults.json"))
	if err != nil {
		t.Fatal(err)
	}
	a, err := ComputeVersion(linear)
	if err != nil {
		t.Fatal(err)
	}
	b, err := ComputeVersion(explicit)
	if err != nil {
		t.Fatal(err)
	}
	if a != b || a != linear.GetVersion() {
		t.Errorf("versions differ: linear %s, explicit defaults %s, recorded %s", a, b, linear.GetVersion())
	}
}

// TestNumberSpellingsKeepTheVersion checks that numbers written the other
// ways protojson accepts (quoted, with a fraction or an exponent) give the
// version recorded by the Python SDK. sdk/python/tests/test_fixtures.py
// checks the same spellings.
func TestNumberSpellingsKeepTheVersion(t *testing.T) {
	tests := []struct {
		file, old, replacement string
	}{
		{"linear.json", `"maximumAttempts": 4`, `"maximumAttempts": "4"`},
		{"linear.json", `"maximumAttempts": 4`, `"maximumAttempts": 4.0`},
		{"linear.json", `"maximumAttempts": 4`, `"maximumAttempts": "4e0"`},
		{"linear.json", `"specFormat": 1`, `"specFormat": "1"`},
		{"linear.json", `"backoffCoefficient": 2.0`, `"backoffCoefficient": "2"`},
		{"linear.json", `"backoffCoefficient": 2.0`, `"backoffCoefficient": "2e0"`},
		{"fan_out_in.json", `"maxParallel": 4`, `"maxParallel": "4"`},
	}
	for _, tt := range tests {
		t.Run(tt.file+" "+tt.replacement, func(t *testing.T) {
			data := string(readFixture(t, tt.file))
			if !strings.Contains(data, tt.old) {
				t.Fatalf("%s does not contain %s", tt.file, tt.old)
			}
			if _, err := DecodeVerified([]byte(strings.Replace(data, tt.old, tt.replacement, 1))); err != nil {
				t.Errorf("DecodeVerified: %v", err)
			}
		})
	}
}

func TestDecodeRejects(t *testing.T) {
	tests := []struct {
		name string
		data string
		want string
	}{
		{"unknown field", `{"specFormat":1,"name":"x","owner":"someone"}`, "unknown field"},
		{"unknown enum", `{"specFormat":1,"name":"x","tasks":[{"id":"a","kind":"TASK_KIND_SHELL"}]}`, "TASK_KIND_SHELL"},
		{"missing format", `{"name":"x"}`, "spec format 0"},
		{"newer format", `{"specFormat":2,"name":"x"}`, "spec format 2"},
		{"not json", `name: x`, "decode job spec"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Decode([]byte(tt.data))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("Decode error = %v, want it to mention %q", err, tt.want)
			}
		})
	}
}

func TestVerifyDetectsChanges(t *testing.T) {
	spec, err := Decode(readFixture(t, "linear.json"))
	if err != nil {
		t.Fatal(err)
	}
	spec.Tasks[0].Retry.MaximumAttempts++
	if err := Verify(spec); err == nil {
		t.Error("Verify accepted a spec whose content changed")
	}
}
