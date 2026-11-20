package orchestrator

import (
	"encoding/json"
	"errors"
	"slices"

	"go.temporal.io/sdk/temporal"
)

// Keys of the activity result envelope and of usage in error details. Output
// names never start with "$", so these cannot collide with task outputs.
const (
	envelopeKey     = "$ajs"
	usageDetailsKey = "$ajs_usage"
	maxIndexedCalls = 100
)

// Usage is the token use and cost of one task attempt, summed over its
// language model calls. Costs are in pico-USD (1e-12 USD).
type Usage struct {
	InputTokens  int64 `json:"input_tokens"`
	OutputTokens int64 `json:"output_tokens"`
	// CostPusd is the cost of the priced calls; nil when no call was priced.
	CostPusd *int64 `json:"cost_pusd"`
	// CostComplete is false when a call had no configured price.
	CostComplete bool        `json:"cost_complete"`
	Model        string      `json:"model,omitempty"`
	Provider     string      `json:"provider,omitempty"`
	Calls        []UsageCall `json:"calls,omitempty"`
}

// UsageCall is one language model call of an attempt.
type UsageCall struct {
	Provider     string `json:"provider"`
	Model        string `json:"model"`
	InputTokens  int64  `json:"input_tokens"`
	OutputTokens int64  `json:"output_tokens"`
	CostPusd     *int64 `json:"cost_pusd"`
}

// valid reports whether u holds plausible numbers. Usage comes from the
// worker, so the index never trusts negative values.
func (u *Usage) valid() bool {
	if u == nil || u.InputTokens < 0 || u.OutputTokens < 0 || (u.CostPusd != nil && *u.CostPusd < 0) {
		return false
	}
	return !slices.ContainsFunc(u.Calls, func(c UsageCall) bool {
		return c.InputTokens < 0 || c.OutputTokens < 0 || (c.CostPusd != nil && *c.CostPusd < 0)
	})
}

// activityResult is what a task activity returned, split into the task's
// outputs and the attempt's usage.
type activityResult struct {
	Outputs map[string]any
	Usage   *Usage
}

// decodeResult reads a task activity's result. Workers from this version on
// return {"$ajs": 1, "outputs": {...}, "usage": {...}}; anything without the
// "$ajs" key is a plain outputs object, as older workers and histories have.
func decodeResult(raw map[string]any) (activityResult, error) {
	if _, ok := raw[envelopeKey]; !ok {
		return activityResult{Outputs: raw}, nil
	}
	data, err := json.Marshal(raw)
	if err != nil {
		return activityResult{}, err
	}
	var env struct {
		Version int            `json:"$ajs"`
		Outputs map[string]any `json:"outputs"`
		Usage   *Usage         `json:"usage"`
	}
	if err := json.Unmarshal(data, &env); err != nil {
		return activityResult{}, err
	}
	if env.Version != 1 {
		return activityResult{}, errors.New("unknown task result version")
	}
	if env.Outputs == nil {
		env.Outputs = map[string]any{}
	}
	if !env.Usage.valid() {
		env.Usage = nil
	}
	return activityResult{Outputs: env.Outputs, Usage: env.Usage}, nil
}

// usageFromError reads the usage a failed attempt incurred: from the
// error's details, or for a timeout from its last heartbeat details. It
// returns nil when there is none or it cannot be decoded.
func usageFromError(err error) *Usage {
	var app *temporal.ApplicationError
	if errors.As(err, &app) && app.HasDetails() {
		if u := usageFromDetails(app.Details); u != nil {
			return u
		}
	}
	var to *temporal.TimeoutError
	if errors.As(err, &to) && to.HasLastHeartbeatDetails() {
		return usageFromDetails(to.LastHeartbeatDetails)
	}
	return nil
}

func usageFromDetails(get func(...any) error) *Usage {
	d, ok := firstDetail(get)
	if !ok {
		return nil
	}
	raw, ok := d[usageDetailsKey]
	if !ok {
		return nil
	}
	var u Usage
	if json.Unmarshal(raw, &u) != nil || !u.valid() {
		return nil
	}
	return &u
}

// firstDetail decodes the first error detail as a JSON object. Details
// decoded from payloads fail with an error on a type mismatch; details that
// never left the process (tests, local errors) panic in the SDK instead, so
// both are turned into "no detail".
func firstDetail(get func(...any) error) (d map[string]json.RawMessage, ok bool) {
	defer func() {
		if recover() != nil {
			d, ok = nil, false
		}
	}()
	var m map[string]any
	if get(&m) != nil || m == nil {
		return nil, false
	}
	data, err := json.Marshal(m)
	if err != nil || json.Unmarshal(data, &d) != nil {
		return nil, false
	}
	return d, true
}

// errorType is the type of the application error behind err, if any.
func errorType(err error) string {
	var app *temporal.ApplicationError
	if errors.As(err, &app) {
		return app.Type()
	}
	var to *temporal.TimeoutError
	if errors.As(err, &to) {
		return "Timeout"
	}
	return ""
}
