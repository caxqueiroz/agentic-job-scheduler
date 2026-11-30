package api

import (
	"context"
	"fmt"
	"sync"
	"time"

	"go.temporal.io/sdk/client"

	enumspb "go.temporal.io/api/enums/v1"

	"github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1/ajsv1connect"
)

// InsightsServer implements ajs.v1.InsightsService.
type InsightsServer struct{ *handlers }

var _ ajsv1connect.InsightsServiceHandler = (*InsightsServer)(nil)

// PollerKind is which kind of worker polls a task queue.
type PollerKind int

// The kinds of poller on a task queue.
const (
	WorkflowPollers PollerKind = iota
	ActivityPollers
)

// TemporalHealth reports whether Temporal answers and who polls a queue.
type TemporalHealth interface {
	// Check fails when Temporal does not answer.
	Check(ctx context.Context) error
	// Pollers is the number of pollers of the kind on the queue.
	Pollers(ctx context.Context, queue string, kind PollerKind) (int, error)
}

// Each call to Temporal gets this long; poller counts are reused this long.
const (
	temporalCallTimeout = 2 * time.Second
	pollerCacheTTL      = 30 * time.Second
)

type pollerKey struct {
	queue string
	kind  PollerKind
}

type pollerEntry struct {
	n  int
	at time.Time
}

type temporalHealth struct {
	c   client.Client
	now func() time.Time

	mu    sync.Mutex
	cache map[pollerKey]pollerEntry
}

// NewTemporalHealth returns a TemporalHealth over c. It caches each Pollers
// answer by queue and kind for 30 s; Check is not cached. now is the clock.
func NewTemporalHealth(c client.Client, now func() time.Time) TemporalHealth {
	return &temporalHealth{c: c, now: now, cache: map[pollerKey]pollerEntry{}}
}

func (t *temporalHealth) Check(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, temporalCallTimeout)
	defer cancel()
	if _, err := t.c.CheckHealth(ctx, &client.CheckHealthRequest{}); err != nil {
		return fmt.Errorf("check temporal health: %w", err)
	}
	return nil
}

func (t *temporalHealth) Pollers(ctx context.Context, queue string, kind PollerKind) (int, error) {
	key := pollerKey{queue, kind}
	t.mu.Lock()
	e, ok := t.cache[key]
	t.mu.Unlock()
	if ok && t.now().Sub(e.at) < pollerCacheTTL {
		return e.n, nil
	}
	typ := enumspb.TASK_QUEUE_TYPE_WORKFLOW
	if kind == ActivityPollers {
		typ = enumspb.TASK_QUEUE_TYPE_ACTIVITY
	}
	ctx, cancel := context.WithTimeout(ctx, temporalCallTimeout)
	defer cancel()
	resp, err := t.c.DescribeTaskQueue(ctx, queue, typ)
	if err != nil {
		return 0, fmt.Errorf("describe task queue: %w", err)
	}
	n := len(resp.GetPollers())
	t.mu.Lock()
	t.cache[key] = pollerEntry{n: n, at: t.now()}
	t.mu.Unlock()
	return n, nil
}
