package schedules

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	commonpb "go.temporal.io/api/common/v1"
	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"

	"github.com/caxqueiroz/agentic-job-scheduler/internal/calendar"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/runs"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/testtemporal"
)

func describe(t *testing.T, c client.Client, id string) *client.ScheduleDescription {
	t.Helper()
	d, err := c.ScheduleClient().GetHandle(context.Background(), id).Describe(context.Background())
	if err != nil {
		t.Fatalf("describe %s: %v", id, err)
	}
	return d
}

func actionInput(t *testing.T, d *client.ScheduleDescription) (runs.WorkflowInput, *client.ScheduleWorkflowAction) {
	t.Helper()
	a, ok := d.Schedule.Action.(*client.ScheduleWorkflowAction)
	if !ok || len(a.Args) != 1 {
		t.Fatalf("action = %#v", d.Schedule.Action)
	}
	p, ok := a.Args[0].(*commonpb.Payload)
	if !ok {
		t.Fatalf("action arg %T, want a payload", a.Args[0])
	}
	var in runs.WorkflowInput
	if err := converter.GetDefaultDataConverter().FromPayload(p, &in); err != nil {
		t.Fatalf("decode action input: %v", err)
	}
	return in, a
}

func TestTemporalSchedulerApplyUpdateDelete(t *testing.T) {
	c := testtemporal.Client(t)
	ctx := context.Background()
	s := NewTemporalScheduler(c, "orch-test")
	w := Wanted{
		ScheduleID: "ajs-test-" + uuid.NewString(), NamespaceID: uuid.New(), JobVersionID: uuid.New(),
		Cron: "0 2 * * *", Timezone: "Europe/Lisbon", Overlap: OverlapBufferOne,
	}
	t.Cleanup(func() { _ = s.Delete(context.Background(), w.ScheduleID) })

	if err := s.Apply(ctx, w); err != nil {
		t.Fatalf("create: %v", err)
	}
	d := describe(t, c, w.ScheduleID)
	if got := d.Schedule.Spec.TimeZoneName; got != "Europe/Lisbon" {
		t.Errorf("time zone = %q", got)
	}
	if got := d.Schedule.Policy.Overlap; got != enumspb.SCHEDULE_OVERLAP_POLICY_BUFFER_ONE {
		t.Errorf("overlap = %v", got)
	}
	in, a := actionInput(t, d)
	if a.TaskQueue != "orch-test" || in.JobVersionID != w.JobVersionID.String() || in.NamespaceID != w.NamespaceID.String() ||
		in.RunID != "" || in.Trigger != runs.TriggerSchedule {
		t.Errorf("action %s %+v", a.TaskQueue, in)
	}
	if len(d.Schedule.Spec.Calendars) == 0 && len(d.Schedule.Spec.CronExpressions) == 0 {
		t.Error("schedule has no times")
	}
	if d.Schedule.State.Paused {
		t.Error("created paused")
	}

	// Update: new version, cron, policy, paused.
	w2 := w
	w2.JobVersionID, w2.Cron, w2.Overlap, w2.Paused, w2.Note = uuid.New(), "30 3 * * MON", OverlapAllowAll, true, "maintenance"
	if err := s.Apply(ctx, w2); err != nil {
		t.Fatalf("update: %v", err)
	}
	d = describe(t, c, w.ScheduleID)
	if got := d.Schedule.Policy.Overlap; got != enumspb.SCHEDULE_OVERLAP_POLICY_ALLOW_ALL {
		t.Errorf("overlap after update = %v", got)
	}
	if !d.Schedule.State.Paused || d.Schedule.State.Note != "maintenance" {
		t.Errorf("state after update = %+v", d.Schedule.State)
	}
	if in, _ := actionInput(t, d); in.JobVersionID != w2.JobVersionID.String() {
		t.Errorf("action version after update = %s, want %s", in.JobVersionID, w2.JobVersionID)
	}
	if next := d.Info.NextActionTimes; len(next) > 0 && next[0].In(time.UTC).Weekday() != time.Monday {
		// 03:30 Lisbon on a Monday is still Monday in UTC.
		t.Errorf("next action %v is not on a Monday", next[0])
	}

	// Resume through Apply.
	w2.Paused = false
	if err := s.Apply(ctx, w2); err != nil {
		t.Fatalf("resume: %v", err)
	}
	if describe(t, c, w.ScheduleID).Schedule.State.Paused {
		t.Error("still paused after resume")
	}

	if ok, err := s.Exists(ctx, w.ScheduleID); err != nil || !ok {
		t.Fatalf("Exists = %v, %v", ok, err)
	}
	if err := s.Delete(ctx, w.ScheduleID); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if err := s.Delete(ctx, w.ScheduleID); err != nil {
		t.Fatalf("second delete: %v", err)
	}
	if ok, err := s.Exists(ctx, w.ScheduleID); err != nil || ok {
		t.Fatalf("after delete: Exists = %v, %v", ok, err)
	}
}

// tracker records the stand-in RunJob workflows that started.
type tracker struct {
	mu      sync.Mutex
	started map[string]bool
}

func (k *tracker) ids() []string {
	k.mu.Lock()
	defer k.mu.Unlock()
	out := make([]string, 0, len(k.started))
	for id := range k.started {
		out = append(out, id)
	}
	return out
}

// runJob stands in for RunJob: it records its start and runs until
// signalled.
func (k *tracker) runJob(ctx workflow.Context, _ runs.WorkflowInput) error {
	k.mu.Lock()
	k.started[workflow.GetInfo(ctx).WorkflowExecution.ID] = true
	k.mu.Unlock()
	workflow.GetSignalChannel(ctx, "release").Receive(ctx, nil)
	return nil
}

// TestOverlapPolicies triggers a schedule three times while its first run
// is still running, then lets the runs finish.
func TestOverlapPolicies(t *testing.T) {
	c := testtemporal.Client(t)
	tests := []struct {
		overlap     string
		wantRunning int // started while the first run is still running
		wantTotal   int // started in all, once every run is let go
		// wantSeen is started plus skipped once the triggers are handled
		// (a buffered run is neither). Temporal does not track running
		// workflows for allow all, so it is 0 there.
		wantSeen int
	}{
		{OverlapSkip, 1, 1, 3},
		{OverlapBufferOne, 1, 2, 2},
		{OverlapAllowAll, 3, 3, 0},
	}
	for _, tt := range tests {
		t.Run(tt.overlap, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			k := &tracker{started: map[string]bool{}}
			queue := "orch-" + uuid.NewString()
			wk := worker.New(c, queue, worker.Options{})
			wk.RegisterWorkflowWithOptions(k.runJob, workflow.RegisterOptions{Name: runs.WorkflowName})
			if err := wk.Start(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(wk.Stop)

			s := NewTemporalScheduler(c, queue)
			w := Wanted{
				ScheduleID: "ajs-test-" + uuid.NewString(), NamespaceID: uuid.New(), JobVersionID: uuid.New(),
				Cron: "0 0 1 1 *", Timezone: "UTC", Overlap: tt.overlap,
			}
			if err := s.Apply(ctx, w); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = s.Delete(context.Background(), w.ScheduleID) })
			h := c.ScheduleClient().GetHandle(ctx, w.ScheduleID)
			for i := range 3 {
				if i > 0 {
					// Scheduled workflow IDs end in the start time in
					// seconds: triggers in one second would share an ID.
					time.Sleep(1100 * time.Millisecond)
				}
				if err := h.Trigger(ctx, client.ScheduleTriggerOptions{}); err != nil {
					t.Fatalf("trigger: %v", err)
				}
				if i == 0 {
					eventually(t, func() bool { return len(k.ids()) == 1 }, "the first run never started")
				}
			}
			eventually(t, func() bool {
				d := describe(t, c, w.ScheduleID)
				return len(k.ids()) == tt.wantRunning &&
					d.Info.NumActions+d.Info.NumActionsSkippedOverlap >= tt.wantSeen
			}, "the triggers were not handled")
			time.Sleep(500 * time.Millisecond)
			if n := len(k.ids()); n != tt.wantRunning {
				t.Fatalf("started while the first runs = %d, want %d", n, tt.wantRunning)
			}

			// Let every run go; a buffered run starts when the first ends.
			released := map[string]bool{}
			eventually(t, func() bool {
				for _, id := range k.ids() {
					if !released[id] {
						if err := c.SignalWorkflow(ctx, id, "", "release", nil); err == nil {
							released[id] = true
						}
					}
				}
				return len(released) == tt.wantTotal
			}, "the runs did not all start")
			time.Sleep(time.Second)
			if n := len(k.ids()); n != tt.wantTotal {
				t.Fatalf("started in all = %d, want %d", n, tt.wantTotal)
			}
			if tt.overlap == OverlapSkip {
				if d := describe(t, c, w.ScheduleID); d.Info.NumActionsSkippedOverlap != 2 {
					t.Errorf("skipped = %d, want 2", d.Info.NumActionsSkippedOverlap)
				}
			}
		})
	}
}

func eventually(t *testing.T, ok func() bool, msg string) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatal(msg)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// TestRunTimesMatchTemporal checks the Go matcher against the times
// Temporal itself computes, including clock changes inside Temporal's
// list: a wall time in a spring-forward gap does not fire and one that
// happens twice fires twice.
func TestRunTimesMatchTemporal(t *testing.T) {
	c := testtemporal.Client(t)
	ctx := context.Background()
	s := NewTemporalScheduler(c, "orch-test")
	now := time.Now()
	local := func(days, hour int) LocalTime {
		d := now.UTC().AddDate(0, 0, days)
		return LocalTime{Date: calendar.Date{Year: d.Year(), Month: d.Month(), Day: d.Day()}, Hour: hour}
	}
	skip := now.UTC().AddDate(0, 0, 3)
	tests := []struct {
		name string
		w    Wanted
	}{
		{"every 15 minutes", Wanted{Cron: "*/15 * * * *", Timezone: "UTC"}},
		{"weekdays in Sao Paulo", Wanted{Cron: "0 9 * * MON-FRI", Timezone: "America/Sao_Paulo"}},
		{"monthly", Wanted{Cron: "30 6 1 * *", Timezone: "UTC"}},
		{"first of the month if Monday", Wanted{Cron: "0 9 1 * MON", Timezone: "UTC"}},
		{"Sunday as 7", Wanted{Cron: "0 0 * * 7", Timezone: "UTC"}},
		{"calendar", Wanted{
			Cron: "0 10 * * *", Timezone: "UTC", Weekend: []time.Weekday{time.Saturday, time.Sunday},
			SkipDates: []calendar.Date{{Year: skip.Year(), Month: skip.Month(), Day: skip.Day()}},
		}},
		{"business days", Wanted{Timezone: "UTC", RunAt: []LocalTime{local(20, 10), local(50, 10), local(80, 10)}}},
		{"Sundays in March, with the gap", Wanted{Cron: "30 2 * 3 SUN", Timezone: "America/New_York"}},
		{"Sundays in November, with the fall-back hour", Wanted{Cron: "30 1 * 11 SUN", Timezone: "America/New_York"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := tt.w
			w.ScheduleID, w.NamespaceID, w.JobVersionID = "ajs-test-"+uuid.NewString(), uuid.New(), uuid.New()
			w.Overlap = OverlapSkip
			if err := s.Apply(ctx, w); err != nil {
				t.Fatalf("apply: %v", err)
			}
			t.Cleanup(func() { _ = s.Delete(context.Background(), w.ScheduleID) })
			theirs, err := s.NextTimes(ctx, w.ScheduleID)
			if err != nil {
				t.Fatal(err)
			}
			n := min(len(theirs), 10)
			if n == 0 {
				t.Fatal("Temporal returned no next times")
			}
			// Temporal looks years ahead for a sparse rule, past the
			// 400-day window the API uses, so cover exactly its list.
			ours, _, err := RunTimes(w, now, theirs[n-1].Add(time.Second), n)
			if err != nil {
				t.Fatal(err)
			}
			if len(ours) != n {
				t.Fatalf("Go has %d times, Temporal %d", len(ours), n)
			}
			for i := range n {
				if !ours[i].Equal(theirs[i]) {
					t.Errorf("time %d: Go %v, Temporal %v", i, ours[i].UTC(), theirs[i].UTC())
				}
			}
		})
	}
}
