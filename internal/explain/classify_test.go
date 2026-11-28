package explain

import (
	"strings"
	"testing"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
)

func TestClassify(t *testing.T) {
	tests := []struct {
		name      string
		status    string
		errorType string
		errorText string
		want      ajsv1.FailureClass
	}{
		// timeout
		{"activity timeout", "failed", "Timeout", "activity StartToClose timeout", ajsv1.FailureClass_FAILURE_CLASS_TIMEOUT},
		{"tool timeout", "failed", "ToolTimeout", "search: timed out", ajsv1.FailureClass_FAILURE_CLASS_TIMEOUT},
		{"run timeout", "failed", "", "run timed out after 5m0s", ajsv1.FailureClass_FAILURE_CLASS_TIMEOUT},
		// rate limit
		{"rate limited", "failed", "RateLimited", "anthropic: rate limited (HTTP 429)", ajsv1.FailureClass_FAILURE_CLASS_RATE_LIMIT},
		{"provider 429", "failed", "ProviderError", "openai: request failed (HTTP 429)", ajsv1.FailureClass_FAILURE_CLASS_RATE_LIMIT},
		// tool error
		{"tool error", "failed", "ToolError", "search: HTTP error (HTTP 500)", ajsv1.FailureClass_FAILURE_CLASS_TOOL_ERROR},
		{"invalid tool arguments", "failed", "InvalidToolArguments", "search: arguments do not match", ajsv1.FailureClass_FAILURE_CLASS_TOOL_ERROR},
		{"unknown tool", "failed", "UnknownTool", "nope: no such tool", ajsv1.FailureClass_FAILURE_CLASS_TOOL_ERROR},
		// model refusal
		{"model refusal", "failed", "ModelRefusal", "anthropic: the model refused", ajsv1.FailureClass_FAILURE_CLASS_MODEL_REFUSAL},
		// invalid output
		{"invalid model output", "failed", "InvalidModelOutput", "anthropic: answer is not JSON", ajsv1.FailureClass_FAILURE_CLASS_INVALID_OUTPUT},
		{"invalid task output", "failed", "InvalidOutput", "outputs must be a dict", ajsv1.FailureClass_FAILURE_CLASS_INVALID_OUTPUT},
		{"output too large", "failed", "OutputTooLarge", "outputs are 300000 bytes", ajsv1.FailureClass_FAILURE_CLASS_INVALID_OUTPUT},
		{"invalid task result", "failed", "InvalidTaskResult", "task result: not an object", ajsv1.FailureClass_FAILURE_CLASS_INVALID_OUTPUT},
		// event not received
		{"event not received", "failed", "EventNotReceived", "event month_end_close was not received within 10h (waited since 2026-12-01T10:00:00Z)", ajsv1.FailureClass_FAILURE_CLASS_EVENT_NOT_RECEIVED},
		// code exception
		{"python exception", "failed", "ValueError", "bad ticket id", ajsv1.FailureClass_FAILURE_CLASS_CODE_EXCEPTION},
		{"provider error not 429", "failed", "ProviderError", "openai: request failed (HTTP 500)", ajsv1.FailureClass_FAILURE_CLASS_CODE_EXCEPTION},
		{"agent config", "failed", "AgentConfigError", "anthropic: the API key variable is not set", ajsv1.FailureClass_FAILURE_CLASS_CODE_EXCEPTION},
		{"binding error", "failed", "InputBindingError", "task x has no output y", ajsv1.FailureClass_FAILURE_CLASS_CODE_EXCEPTION},
		{"untyped error", "failed", "", "something broke", ajsv1.FailureClass_FAILURE_CLASS_CODE_EXCEPTION},
		// cancelled
		{"cancelled attempt", "cancelled", "", "", ajsv1.FailureClass_FAILURE_CLASS_CANCELLED},
		{"cancelled wins over type", "cancelled", "Timeout", "x", ajsv1.FailureClass_FAILURE_CLASS_CANCELLED},
		// nothing recorded
		{"no error", "failed", "", "", ajsv1.FailureClass_FAILURE_CLASS_UNSPECIFIED},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := Classify(tc.status, tc.errorType, tc.errorText); got != tc.want {
				t.Fatalf("Classify(%q, %q, %q) = %v, want %v", tc.status, tc.errorType, tc.errorText, got, tc.want)
			}
		})
	}
}

func TestSuggestedStepsForEveryClass(t *testing.T) {
	for v := range ajsv1.FailureClass_name {
		c := ajsv1.FailureClass(v)
		steps := SuggestedSteps(c)
		if len(steps) == 0 {
			t.Errorf("no suggested steps for %v", c)
		}
		steps[0] = "changed"
		if SuggestedSteps(c)[0] == "changed" {
			t.Fatalf("SuggestedSteps(%v) shares its slice", c)
		}
	}
}

func TestClassName(t *testing.T) {
	if got := ClassName(ajsv1.FailureClass_FAILURE_CLASS_RATE_LIMIT); got != "rate_limit" {
		t.Fatalf("ClassName = %q", got)
	}
}

func TestSuggestedStepsEventNotReceived(t *testing.T) {
	got := SuggestedStepsFor(ajsv1.FailureClass_FAILURE_CLASS_EVENT_NOT_RECEIVED,
		"event month_end_close was not received within 10h (waited since 2026-12-01T10:00:00Z)")
	want := []string{
		"Check that the outside system sent event month_end_close (an event webhook call or ajs event send).",
		"Once the event has been sent, retry the run from the waiting task (RetryRun with from_task_id); an event within accept_since of the retried step's start counts.",
	}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("suggestions = %q", got)
	}
	if n := ClassName(ajsv1.FailureClass_FAILURE_CLASS_EVENT_NOT_RECEIVED); n != "event_not_received" {
		t.Fatalf("class name %q", n)
	}
}

func TestSuggestedStepsEventNameFallback(t *testing.T) {
	got := SuggestedStepsFor(ajsv1.FailureClass_FAILURE_CLASS_EVENT_NOT_RECEIVED, "something else")
	if strings.Contains(got[0], "<name>") || !strings.Contains(got[0], "the event the task waits for") {
		t.Fatalf("fallback = %q", got[0])
	}
}
