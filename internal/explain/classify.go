package explain

import (
	"regexp"
	"strings"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
)

// Error types that classify a failure, as the run index records them: the
// Python SDK's agent task errors (ajs/errors.py, ajs/runtime.py), the
// orchestrator's own and Temporal's timeout.
var classByType = map[string]ajsv1.FailureClass{
	// Timeouts: an activity timeout (orchestrator errorType), a tool call.
	"Timeout":     ajsv1.FailureClass_FAILURE_CLASS_TIMEOUT,
	"ToolTimeout": ajsv1.FailureClass_FAILURE_CLASS_TIMEOUT,

	"RateLimited": ajsv1.FailureClass_FAILURE_CLASS_RATE_LIMIT,

	"ToolError":            ajsv1.FailureClass_FAILURE_CLASS_TOOL_ERROR,
	"InvalidToolArguments": ajsv1.FailureClass_FAILURE_CLASS_TOOL_ERROR,
	"UnknownTool":          ajsv1.FailureClass_FAILURE_CLASS_TOOL_ERROR,

	"ModelRefusal": ajsv1.FailureClass_FAILURE_CLASS_MODEL_REFUSAL,

	"InvalidModelOutput": ajsv1.FailureClass_FAILURE_CLASS_INVALID_OUTPUT,
	"InvalidOutput":      ajsv1.FailureClass_FAILURE_CLASS_INVALID_OUTPUT,
	"OutputTooLarge":     ajsv1.FailureClass_FAILURE_CLASS_INVALID_OUTPUT,
	"InvalidTaskResult":  ajsv1.FailureClass_FAILURE_CLASS_INVALID_OUTPUT,

	"EventNotReceived": ajsv1.FailureClass_FAILURE_CLASS_EVENT_NOT_RECEIVED,
}

// runTimeoutPrefix starts the run error of a run that hit its run timeout
// (orchestrator timeoutMessage).
const runTimeoutPrefix = "run timed out after "

// Classify says what kind of failure an attempt (or a run) ended with.
// status is the lower-case status ("failed", "cancelled"), errorType the
// recorded application error type and errorText the recorded error.
//
// Anything that failed with an error and no more specific type is a code
// exception: a Python exception, a provider error other than a rate limit,
// an agent configuration error or a binding error.
func Classify(status, errorType, errorText string) ajsv1.FailureClass {
	if status == "cancelled" {
		return ajsv1.FailureClass_FAILURE_CLASS_CANCELLED
	}
	if c, ok := classByType[errorType]; ok {
		return c
	}
	if errorType == "ProviderError" && strings.Contains(errorText, "(HTTP 429)") {
		return ajsv1.FailureClass_FAILURE_CLASS_RATE_LIMIT
	}
	if strings.HasPrefix(errorText, runTimeoutPrefix) {
		return ajsv1.FailureClass_FAILURE_CLASS_TIMEOUT
	}
	if errorType == "" && errorText == "" {
		return ajsv1.FailureClass_FAILURE_CLASS_UNSPECIFIED
	}
	return ajsv1.FailureClass_FAILURE_CLASS_CODE_EXCEPTION
}

var suggestions = map[ajsv1.FailureClass][]string{
	ajsv1.FailureClass_FAILURE_CLASS_TIMEOUT: {
		"Check the task's last log lines for where it spent its time.",
		"Raise the task's start_to_close (or the job's run_timeout) if the work is legitimately slow.",
		"Add a heartbeat timeout to long tasks so a stuck worker is noticed sooner.",
		"Retry from the failed task: the upstream outputs are reused.",
	},
	ajsv1.FailureClass_FAILURE_CLASS_RATE_LIMIT: {
		"Wait for the provider's or tool's rate limit window to pass, then retry from the failed task.",
		"Lower the fan-out max_parallel of tasks calling the same provider.",
		"Allow more attempts in the task's retry policy so backoff can absorb short limits.",
	},
	ajsv1.FailureClass_FAILURE_CLASS_TOOL_ERROR: {
		"Read the error: it names the tool and what went wrong.",
		"Check that the tool is reachable and its configuration (URL, method, arguments) is right.",
		"For invalid arguments, check the inputs the task passed to the tool.",
		"Retry from the failed task once the tool is fixed.",
	},
	ajsv1.FailureClass_FAILURE_CLASS_MODEL_REFUSAL: {
		"Review the prompt and the task inputs: the model declined to answer them.",
		"Rephrase the instructions or use another model for this task.",
		"Retrying the same request usually gives the same refusal.",
	},
	ajsv1.FailureClass_FAILURE_CLASS_INVALID_OUTPUT: {
		"Compare the task's outputs with what the job declares (output names and output_schema).",
		"For llm tasks, make the instructions about the answer format more explicit.",
		"Fix the task code or schema, deploy a new version, then start a new run.",
	},
	ajsv1.FailureClass_FAILURE_CLASS_CODE_EXCEPTION: {
		"Read the error and the last log lines for the exception and where it was raised.",
		"Check the task's inputs: a missing or unexpected value is a common cause.",
		"Fix the code and deploy a new version; retry the run if the cause was outside the code.",
	},
	ajsv1.FailureClass_FAILURE_CLASS_CANCELLED: {
		"The run was cancelled: nothing failed by itself.",
		"Retry the run, or retry from the task that was running, if the cancel was a mistake.",
	},
	ajsv1.FailureClass_FAILURE_CLASS_EVENT_NOT_RECEIVED: {
		"Check that the outside system sent event <name> (an event webhook call or ajs event send).",
		"Once the event has been sent, retry the run from the waiting task (RetryRun with from_task_id); an event within accept_since of the retried step's start counts.",
	},
	ajsv1.FailureClass_FAILURE_CLASS_UNSPECIFIED: {
		"No error was recorded: check the run's tasks and the orchestrator's logs.",
	},
}

// SuggestedSteps returns the next steps for a failure class. The caller may
// keep the slice: it is a copy.
func SuggestedSteps(c ajsv1.FailureClass) []string {
	return SuggestedStepsFor(c, "")
}

// eventNamePattern finds the event name in an EventNotReceived error text
// ("event NAME was not received within ...").
var eventNamePattern = regexp.MustCompile(`^event (\S+) was not received`)

// SuggestedStepsFor is SuggestedSteps with the failure's error text: the
// event name in an event_not_received suggestion is taken from it.
func SuggestedStepsFor(c ajsv1.FailureClass, errorText string) []string {
	steps := append([]string(nil), suggestions[c]...)
	if c != ajsv1.FailureClass_FAILURE_CLASS_EVENT_NOT_RECEIVED {
		return steps
	}
	name := "the event the task waits for"
	if m := eventNamePattern.FindStringSubmatch(errorText); m != nil {
		name = "event " + m[1]
	}
	for i := range steps {
		steps[i] = strings.ReplaceAll(steps[i], "event <name>", name)
	}
	return steps
}

// ClassName turns FAILURE_CLASS_RATE_LIMIT into "rate_limit".
func ClassName(c ajsv1.FailureClass) string {
	return EnumName(c.String(), "FAILURE_CLASS_")
}
