package orchestrator

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/runs"
)

// An empty fan-out completes while schedule is running. Its sibling, ready
// at the same time, must still start exactly once.
func TestEmptyFanOutDoesNotStartSiblingsTwice(t *testing.T) {
	h := newHarness(t, spec("dup", []*ajsv1.TaskSpec{
		pyTask("list", withOutputs("urls")),
		pyTask("fetch", fanOutOver("list", "urls", "url", 0), withOutputs("size")),
		pyTask("sibling"),
		pyTask("total", fromOutput("sizes", "fetch", "size")),
	}, edge("list", "fetch"), edge("list", "sibling"), edge("fetch", "total")), map[string]taskFunc{
		"list": succeed(map[string]any{"urls": []any{}}),
	})
	if _, err := h.run(); err != nil {
		t.Fatal(err)
	}
	if n := len(h.calls.of("sibling")); n != 1 {
		t.Fatalf("sibling ran %d times, want 1", n)
	}
	if n := len(h.calls.of("total")); n != 1 {
		t.Fatalf("total ran %d times, want 1", n)
	}
	wantRows(t, h, map[string]string{"list#1": "succeeded", "sibling#1": "succeeded", "total#1": "succeeded"})
	wantFinal(t, h, runs.StatusSucceeded, "")
}

// The first index write is retried (1s, then 2s of workflow time). The run
// deadline keeps running meanwhile, so no task may start after it passed.
func TestSlowInitialIndexWriteDoesNotExtendTheDeadline(t *testing.T) {
	s := spec("slow-index", []*ajsv1.TaskSpec{pyTask("a")})
	s.RunTimeout = durationpb.New(2 * time.Second)
	h := newHarness(t, s, nil)
	h.store.startErr = errors.New("index down")
	if _, err := h.run(); err == nil {
		t.Fatal("want the run to time out")
	}
	if n := len(h.calls.of("a")); n != 0 {
		t.Fatalf("a ran %d times after the deadline", n)
	}
	wantFinal(t, h, runs.StatusFailed, "run timed out after 2s")
}

// Fan-out items may have equal values: their keys still differ, and each
// stays the same across that item's retries.
func TestKeyedIdempotencyWithDuplicateItems(t *testing.T) {
	var mu sync.Mutex
	failedOnce := map[int]bool{}
	h := newHarness(t, spec("dup-keys", []*ajsv1.TaskSpec{
		pyTask("list", withOutputs("ids")),
		pyTask("charge", fanOutOver("list", "ids", "id", 0), retry(3, 0),
			idempotency(ajsv1.IdempotencyMode_IDEMPOTENCY_MODE_KEYED, "{run_id}-{input.id}")),
	}, edge("list", "charge")), map[string]taskFunc{
		"list": succeed(map[string]any{"ids": []any{"x", "x"}}),
		"charge": func(_ context.Context, in TaskInput) (map[string]any, error) {
			mu.Lock()
			defer mu.Unlock()
			if !failedOnce[*in.ItemIndex] {
				failedOnce[*in.ItemIndex] = true
				return nil, retryable("flaky")
			}
			return nil, nil
		},
	})
	if _, err := h.run(); err != nil {
		t.Fatal(err)
	}
	keys := map[int]map[string]bool{}
	for _, in := range h.calls.of("charge") {
		if keys[*in.ItemIndex] == nil {
			keys[*in.ItemIndex] = map[string]bool{}
		}
		keys[*in.ItemIndex][in.IdempotencyKey] = true
	}
	want := map[int]map[string]bool{
		0: {testRun.String() + "-x:0": true},
		1: {testRun.String() + "-x:1": true},
	}
	if len(keys) != 2 || !equalKeySets(keys, want) {
		t.Fatalf("keys by item %v, want %v", keys, want)
	}
	if n := len(h.calls.of("charge")); n != 4 {
		t.Fatalf("charge ran %d times, want 2 items x 2 attempts", n)
	}
}

func equalKeySets(a, b map[int]map[string]bool) bool {
	if len(a) != len(b) {
		return false
	}
	for i, ks := range a {
		if len(ks) != len(b[i]) {
			return false
		}
		for k := range ks {
			if !b[i][k] {
				return false
			}
		}
	}
	return true
}
