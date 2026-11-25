package orchestrator

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/interceptor"
	"go.temporal.io/sdk/temporal"
	"google.golang.org/protobuf/encoding/protojson"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/runs"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/telemetry"
)

// A run started under a span is one trace: the workflow, the orchestrator's
// activities and the task activities are all in it, and a failed task's
// error text appears in none of its spans.
func TestDevServerTraceJoinsRun(t *testing.T) {
	rec := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec))
	tr, err := telemetry.NewTemporalTracing(tp)
	if err != nil {
		t.Fatal(err)
	}
	c, err := client.NewClientFromExisting(temporalClient(t), client.Options{
		Logger: quietLogger(), Interceptors: []interceptor.ClientInterceptor{tr},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)

	s := spec(fmt.Sprintf("traced-%s", uuid.NewString()[:8]), []*ajsv1.TaskSpec{pyTask("fetch"), pyTask("store")},
		edge("fetch", "store"))
	data, err := protojson.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	store := &fakeStore{spec: data, inputs: []byte(`{}`), jobName: s.GetName()}
	ns := testNS.String()
	queue := startWorkers(t, c, s, &Activities{Load: store, Index: store}, ns, map[string]taskFunc{
		"fetch": succeed(nil),
		"store": func(context.Context, TaskInput) (map[string]any, error) {
			return nil, temporal.NewNonRetryableApplicationError("db password sk-synthetic-123 rejected", "ToolError", nil)
		},
	})

	ctx, parent := tp.Tracer("test").Start(context.Background(), "test.parent")
	runID := uuid.New()
	wr, err := c.ExecuteWorkflow(ctx, client.StartWorkflowOptions{ID: runs.WorkflowID(runID), TaskQueue: queue},
		runs.WorkflowName, runs.WorkflowInput{NamespaceID: ns, RunID: runID.String(), JobVersionID: testVersion.String()})
	parent.End()
	if err != nil {
		t.Fatalf("start workflow: %v", err)
	}
	waitCtx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	var res RunResult
	if err := wr.Get(waitCtx, &res); err == nil && res.Status != runs.StatusFailed {
		t.Fatalf("run = %+v, want it to fail", res)
	}
	if err := tp.ForceFlush(context.Background()); err != nil {
		t.Fatal(err)
	}

	spans := rec.Ended()
	byName := map[string]sdktrace.ReadOnlySpan{}
	var names []string
	for _, sp := range spans {
		names = append(names, sp.Name())
		byName[sp.Name()] = sp
		if sp.SpanContext().TraceID() != parent.SpanContext().TraceID() {
			t.Errorf("span %s is in trace %s, want %s", sp.Name(), sp.SpanContext().TraceID(), parent.SpanContext().TraceID())
		}
		if leak := spanText(sp); strings.Contains(leak, "synthetic") {
			t.Errorf("span %s leaks error text: %s", sp.Name(), leak)
		}
	}
	find := func(prefix, suffix string) sdktrace.ReadOnlySpan {
		for _, n := range names {
			if strings.HasPrefix(n, prefix) && strings.HasSuffix(n, suffix) {
				return byName[n]
			}
		}
		t.Errorf("no span %s...%s in %v", prefix, suffix, names)
		return nil
	}
	find("StartWorkflow", runs.WorkflowName)
	find("RunWorkflow", runs.WorkflowName)
	find("RunActivity", "jobs:fetch")
	if sp := find("RunActivity", "jobs:store"); sp != nil {
		if st := sp.Status(); st.Code != codes.Error || st.Description != "ToolError" {
			t.Errorf("store span status = %+v, want {Error ToolError}", st)
		}
	}
}

// spanText is everything a span would export besides its IDs and times.
func spanText(sp sdktrace.ReadOnlySpan) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s %+v", sp.Status().Description, sp.Attributes())
	for _, e := range sp.Events() {
		fmt.Fprintf(&b, " %s %+v", e.Name, e.Attributes)
	}
	return b.String()
}
