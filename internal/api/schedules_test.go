package api_test

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	commonpb "go.temporal.io/api/common/v1"
	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/converter"
	"google.golang.org/protobuf/types/known/structpb"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/auth"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/runs"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/schedules"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/testtemporal"
)

// memScheduler is an in-memory Temporal schedule store.
type memScheduler struct {
	mu        sync.Mutex
	schedules map[string]schedules.Wanted
	err       error
	// applied lists every successful Apply, in order.
	applied []schedules.Wanted
	// deleted lists every successful Delete, in order.
	deleted []string
}

func (m *memScheduler) NextTimes(context.Context, string) ([]time.Time, error) {
	return nil, nil // the API computes run times itself
}

func (m *memScheduler) Apply(_ context.Context, w schedules.Wanted) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return m.err
	}
	m.schedules[w.ScheduleID] = w
	m.applied = append(m.applied, w)
	return nil
}

func (m *memScheduler) Delete(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return m.err
	}
	delete(m.schedules, id)
	m.deleted = append(m.deleted, id)
	return nil
}

func (m *memScheduler) setErr(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.err = err
}

// appliedTo returns the successful applies of one schedule, in order.
func (m *memScheduler) appliedTo(id string) []schedules.Wanted {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []schedules.Wanted
	for _, w := range m.applied {
		if w.ScheduleID == id {
			out = append(out, w)
		}
	}
	return out
}

func (m *memScheduler) get(id string) (schedules.Wanted, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	w, ok := m.schedules[id]
	return w, ok
}

func (m *memScheduler) Exists(_ context.Context, id string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.schedules[id]
	return ok, nil
}

// scheduledSpec is spec with a schedule; its input schema accepts {}.
func scheduledSpec(t *testing.T, schedule map[string]any) *structpb.Struct {
	t.Helper()
	m := map[string]any{
		"tasks":        []any{map[string]any{"id": "fetch"}},
		"input_schema": map[string]any{"type": "object", "properties": map[string]any{"topic": map[string]any{"type": "string"}}},
	}
	if schedule != nil {
		m["schedule"] = schedule
	}
	return mustStruct(t, m)
}

func deploySpec(t *testing.T, c clients, job string, s *structpb.Struct) (*ajsv1.DeployJobVersionResponse, error) {
	t.Helper()
	resp, err := c.jobs.DeployJobVersion(context.Background(), connect.NewRequest(&ajsv1.DeployJobVersionRequest{
		JobName: job, Spec: s, CodeRef: "registry.example/jobs:1",
	}))
	if err != nil {
		return nil, err
	}
	return resp.Msg, nil
}

func mustDeploy(t *testing.T, c clients, job string, s *structpb.Struct) *ajsv1.DeployJobVersionResponse {
	t.Helper()
	resp, err := deploySpec(t, c, job, s)
	if err != nil {
		t.Fatalf("deploy: %v", err)
	}
	return resp
}

func TestDeployScheduleValidation(t *testing.T) {
	h := newHarnessWith(t, &memScheduler{schedules: map[string]schedules.Wanted{}})
	c := h.clients(h.token("team-a", auth.ScopeAdmin))
	tests := []struct {
		name string
		spec *structpb.Struct
	}{
		{"four cron fields", scheduledSpec(t, map[string]any{"cron": "0 2 * *"})},
		{"unknown time zone", scheduledSpec(t, map[string]any{"cron": "0 2 * * *", "timezone": "Mars/Olympus"})},
		{"unknown overlap", scheduledSpec(t, map[string]any{"cron": "0 2 * * *", "overlap": "OVERLAP_POLICY_QUEUE"})},
		{"inputs required", mustStruct(t, map[string]any{
			"schedule":     map[string]any{"cron": "0 2 * * *"},
			"input_schema": map[string]any{"type": "object", "required": []any{"topic"}},
		})},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := deploySpec(t, c, "nightly", tt.spec)
			wantCode(t, err, connect.CodeInvalidArgument)
		})
	}
	if _, err := c.jobs.GetJob(context.Background(), connect.NewRequest(&ajsv1.GetJobRequest{Name: "nightly"})); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("a refused deploy created the job: %v", err)
	}
}

// A deploy with an invalid cron is refused before anything is written: the
// job keeps its latest version and its schedule, in Postgres and Temporal.
func TestRejectedDeployKeepsSchedule(t *testing.T) {
	ctx := context.Background()
	mem := &memScheduler{schedules: map[string]schedules.Wanted{}}
	h := newHarnessWith(t, mem)
	c := h.clients(h.token("team-a", auth.ScopeAdmin))
	first := mustDeploy(t, c, "nightly", scheduledSpec(t, map[string]any{"cron": "0 2 * * *"}))
	id := first.GetSchedule().GetTemporalScheduleId()
	before := mem.schedules[id]

	for _, cron := range []string{"99 99 * * *", "0 0 32 * *", "0 0 * FOO *", "*/0 * * * *", "0 5-2 * * *", "0 0 * * 8"} {
		t.Run(cron, func(t *testing.T) {
			_, err := deploySpec(t, c, "nightly", scheduledSpec(t, map[string]any{"cron": cron}))
			wantCode(t, err, connect.CodeInvalidArgument)
		})
	}
	j, err := c.jobs.GetJob(ctx, connect.NewRequest(&ajsv1.GetJobRequest{Name: "nightly"}))
	if err != nil || j.Msg.GetJob().GetLatestVersion() != 1 {
		t.Fatalf("job after refused deploys: %v, %v", j, err)
	}
	s, err := c.schedules.GetSchedule(ctx, connect.NewRequest(&ajsv1.GetScheduleRequest{JobName: "nightly"}))
	if err != nil || s.Msg.GetSchedule().GetCron() != "0 2 * * *" || s.Msg.GetSchedule().GetJobVersion() != 1 ||
		s.Msg.GetSchedule().GetSyncPending() {
		t.Fatalf("schedule after refused deploys: %v, %v", s, err)
	}
	if !reflect.DeepEqual(mem.schedules[id], before) {
		t.Fatalf("temporal changed: %+v, was %+v", mem.schedules[id], before)
	}
}

func TestScheduleFollowsDeploys(t *testing.T) {
	ctx := context.Background()
	mem := &memScheduler{schedules: map[string]schedules.Wanted{}}
	h := newHarnessWith(t, mem)
	admin := h.clients(h.token("team-a", auth.ScopeAdmin))
	reader := h.clients(h.token("team-a", auth.ScopeRead))
	runner := h.clients(h.token("team-a", auth.ScopeRun))

	resp := mustDeploy(t, admin, "nightly", scheduledSpec(t, map[string]any{"cron": "0 2 * * *", "overlap": "OVERLAP_POLICY_ALLOW_ALL"}))
	got := resp.GetSchedule()
	if got.GetCron() != "0 2 * * *" || got.GetTimezone() != "UTC" || got.GetJobVersion() != 1 ||
		got.GetOverlap() != ajsv1.OverlapPolicy_OVERLAP_POLICY_ALLOW_ALL || got.GetSyncPending() || got.GetPaused() {
		t.Fatalf("schedule after deploy = %v", got)
	}
	id := got.GetTemporalScheduleId()
	if w, ok := mem.schedules[id]; !ok || w.Overlap != schedules.OverlapAllowAll {
		t.Fatalf("temporal has %+v (%v)", w, ok)
	}

	// Pause needs scope run; read is refused.
	_, err := reader.schedules.PauseSchedule(ctx, connect.NewRequest(&ajsv1.PauseScheduleRequest{JobName: "nightly"}))
	wantCode(t, err, connect.CodePermissionDenied)
	p, err := runner.schedules.PauseSchedule(ctx, connect.NewRequest(&ajsv1.PauseScheduleRequest{JobName: "nightly", Note: "maintenance"}))
	if err != nil {
		t.Fatalf("pause: %v", err)
	}
	if !p.Msg.GetSchedule().GetPaused() || p.Msg.GetSchedule().GetPauseNote() != "maintenance" || !mem.schedules[id].Paused {
		t.Fatalf("after pause: %v, temporal paused %v", p.Msg.GetSchedule(), mem.schedules[id].Paused)
	}

	// A redeploy keeps the pause and moves the schedule to the new version.
	resp = mustDeploy(t, admin, "nightly", scheduledSpec(t, map[string]any{"cron": "30 4 * * *"}))
	if s := resp.GetSchedule(); !s.GetPaused() || s.GetJobVersion() != 2 || s.GetCron() != "30 4 * * *" ||
		s.GetOverlap() != ajsv1.OverlapPolicy_OVERLAP_POLICY_SKIP {
		t.Fatalf("after redeploy: %v", s)
	}
	if w := mem.schedules[id]; !w.Paused || w.Cron != "30 4 * * *" {
		t.Fatalf("temporal after redeploy: %+v", w)
	}
	r, err := runner.schedules.ResumeSchedule(ctx, connect.NewRequest(&ajsv1.ResumeScheduleRequest{JobName: "nightly"}))
	if err != nil || r.Msg.GetSchedule().GetPaused() || mem.schedules[id].Paused {
		t.Fatalf("resume: %v, %v", r, err)
	}

	// A deploy without a schedule removes it.
	resp = mustDeploy(t, admin, "nightly", scheduledSpec(t, nil))
	if resp.GetSchedule() != nil {
		t.Fatalf("schedule after unscheduled deploy: %v", resp.GetSchedule())
	}
	if _, ok := mem.schedules[id]; ok {
		t.Fatal("temporal schedule not removed")
	}
	_, err = reader.schedules.GetSchedule(ctx, connect.NewRequest(&ajsv1.GetScheduleRequest{JobName: "nightly"}))
	wantCode(t, err, connect.CodeNotFound)
	_, err = runner.schedules.PauseSchedule(ctx, connect.NewRequest(&ajsv1.PauseScheduleRequest{JobName: "nightly"}))
	wantCode(t, err, connect.CodeNotFound)

	// Other namespaces see nothing.
	other := h.clients(h.token("team-b", auth.ScopeAdmin))
	mustDeploy(t, admin, "nightly", scheduledSpec(t, map[string]any{"cron": "0 5 * * *"}))
	_, err = other.schedules.GetSchedule(ctx, connect.NewRequest(&ajsv1.GetScheduleRequest{JobName: "nightly"}))
	wantCode(t, err, connect.CodeNotFound)
}

func deployPaused(t *testing.T, c clients, job string, s *structpb.Struct, note string) (*ajsv1.DeployJobVersionResponse, error) {
	t.Helper()
	resp, err := c.jobs.DeployJobVersion(context.Background(), connect.NewRequest(&ajsv1.DeployJobVersionRequest{
		JobName: job, Spec: s, CodeRef: "registry.example/jobs:1", PauseSchedule: true, PauseNote: note,
	}))
	if err != nil {
		return nil, err
	}
	return resp.Msg, nil
}

// A paused deploy creates the schedule paused: the first state Temporal
// ever gets is paused, with the note.
func TestPausedDeployCreatesPausedSchedule(t *testing.T) {
	ctx := context.Background()
	mem := &memScheduler{schedules: map[string]schedules.Wanted{}}
	h := newHarnessWith(t, mem)
	c := h.clients(h.token("team-a", auth.ScopeAdmin))

	resp, err := deployPaused(t, c, "nightly", scheduledSpec(t, map[string]any{"cron": "0 2 * * *"}), "waiting for sign-off")
	if err != nil {
		t.Fatalf("deploy: %v", err)
	}
	s := resp.GetSchedule()
	if !s.GetPaused() || s.GetPauseNote() != "waiting for sign-off" || s.GetSyncPending() {
		t.Fatalf("schedule after paused deploy = %v", s)
	}
	applied := mem.appliedTo(s.GetTemporalScheduleId())
	if len(applied) != 1 || !applied[0].Paused || applied[0].Note != "waiting for sign-off" {
		t.Fatalf("applies to temporal = %+v, want one, paused with the note", applied)
	}
	got, err := c.schedules.GetSchedule(ctx, connect.NewRequest(&ajsv1.GetScheduleRequest{JobName: "nightly"}))
	if err != nil || !got.Msg.GetSchedule().GetPaused() || got.Msg.GetSchedule().GetPauseNote() != "waiting for sign-off" {
		t.Fatalf("GetSchedule = %v, %v", got, err)
	}

	// It stays paused across a plain deploy until it is resumed.
	resp = mustDeploy(t, c, "nightly", scheduledSpec(t, map[string]any{"cron": "0 3 * * *"}))
	if !resp.GetSchedule().GetPaused() || resp.GetSchedule().GetPauseNote() != "waiting for sign-off" {
		t.Fatalf("after a plain deploy: %v", resp.GetSchedule())
	}
	r, err := c.schedules.ResumeSchedule(ctx, connect.NewRequest(&ajsv1.ResumeScheduleRequest{JobName: "nightly"}))
	if err != nil || r.Msg.GetSchedule().GetPaused() {
		t.Fatalf("resume: %v, %v", r, err)
	}
	if w, _ := mem.get(s.GetTemporalScheduleId()); w.Paused {
		t.Fatal("temporal still paused after resume")
	}
}

// A paused deploy pauses a running schedule as its new spec goes in, brings
// a removed schedule back paused, and leaves a job without a schedule alone.
func TestPausedDeployOfExistingSchedules(t *testing.T) {
	mem := &memScheduler{schedules: map[string]schedules.Wanted{}}
	h := newHarnessWith(t, mem)
	c := h.clients(h.token("team-a", auth.ScopeAdmin))

	// Running schedule.
	first := mustDeploy(t, c, "nightly", scheduledSpec(t, map[string]any{"cron": "0 2 * * *"}))
	id := first.GetSchedule().GetTemporalScheduleId()
	if first.GetSchedule().GetPaused() {
		t.Fatal("a plain deploy created a paused schedule")
	}
	resp, err := deployPaused(t, c, "nightly", scheduledSpec(t, map[string]any{"cron": "30 4 * * *"}), "")
	if err != nil {
		t.Fatalf("paused deploy: %v", err)
	}
	if s := resp.GetSchedule(); !s.GetPaused() || s.GetCron() != "30 4 * * *" || s.GetJobVersion() != 2 {
		t.Fatalf("after a paused deploy of a running schedule: %v", s)
	}
	if w, _ := mem.get(id); !w.Paused || w.Cron != "30 4 * * *" {
		t.Fatalf("temporal = %+v, want paused with the new cron", w)
	}

	// A removed schedule (tombstone) comes back paused.
	if r := mustDeploy(t, c, "nightly", scheduledSpec(t, nil)); r.GetSchedule() != nil {
		t.Fatalf("schedule after unscheduled deploy: %v", r.GetSchedule())
	}
	if _, err := c.schedules.ResumeSchedule(context.Background(), connect.NewRequest(&ajsv1.ResumeScheduleRequest{JobName: "nightly"})); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("resume of a removed schedule: %v", err)
	}
	resp, err = deployPaused(t, c, "nightly", scheduledSpec(t, map[string]any{"cron": "0 6 * * *"}), "back later")
	if err != nil {
		t.Fatalf("paused deploy after removal: %v", err)
	}
	if s := resp.GetSchedule(); !s.GetPaused() || s.GetPauseNote() != "back later" {
		t.Fatalf("revived schedule = %v", s)
	}
	applied := mem.appliedTo(id)
	if last := applied[len(applied)-1]; !last.Paused || last.Cron != "0 6 * * *" || last.Note != "back later" {
		t.Fatalf("revived apply = %+v", last)
	}

	// No schedule in the version: the flag is ignored.
	resp, err = deployPaused(t, c, "adhoc", scheduledSpec(t, nil), "")
	if err != nil || resp.GetSchedule() != nil {
		t.Fatalf("paused deploy without a schedule: %v, %v", resp, err)
	}
}

func TestPausedDeployValidation(t *testing.T) {
	h := newHarnessWith(t, &memScheduler{schedules: map[string]schedules.Wanted{}})
	c := h.clients(h.token("team-a", auth.ScopeAdmin))
	sched := scheduledSpec(t, map[string]any{"cron": "0 2 * * *"})
	_, err := deployPaused(t, c, "nightly", sched, strings.Repeat("x", 1001))
	wantCode(t, err, connect.CodeInvalidArgument)
	_, err = c.jobs.DeployJobVersion(context.Background(), connect.NewRequest(&ajsv1.DeployJobVersionRequest{
		JobName: "nightly", Spec: sched, CodeRef: "registry.example/jobs:1", PauseNote: "a note without the flag",
	}))
	wantCode(t, err, connect.CodeInvalidArgument)
	if _, err := deployPaused(t, c, "nightly", sched, strings.Repeat("x", 1000)); err != nil {
		t.Fatalf("a 1000-byte note: %v", err)
	}
}

func TestDeploySucceedsWhenTemporalFails(t *testing.T) {
	ctx := context.Background()
	mem := &memScheduler{schedules: map[string]schedules.Wanted{}, err: errors.New("temporal unavailable")}
	h := newHarnessWith(t, mem)
	c := h.clients(h.token("team-a", auth.ScopeAdmin))
	resp := mustDeploy(t, c, "nightly", scheduledSpec(t, map[string]any{"cron": "0 2 * * *"}))
	if !resp.GetSchedule().GetSyncPending() {
		t.Fatalf("schedule = %v, want sync pending", resp.GetSchedule())
	}
	mem.mu.Lock()
	mem.err = nil
	mem.mu.Unlock()
	syncer := schedules.NewSyncer(h.pool, mem, h.logger(), schedules.Config{})
	if n, err := syncer.ReconcileOnce(ctx); err != nil || n != 1 {
		t.Fatalf("reconcile: %d, %v", n, err)
	}
	got, err := c.schedules.GetSchedule(ctx, connect.NewRequest(&ajsv1.GetScheduleRequest{JobName: "nightly"}))
	if err != nil || got.Msg.GetSchedule().GetSyncPending() {
		t.Fatalf("after reconcile: %v, %v", got, err)
	}
}

// TestScheduleLifecycleOnTemporal deploys against a real Temporal: the
// schedule is created, updated and removed with the job's versions.
func TestScheduleLifecycleOnTemporal(t *testing.T) {
	tc := testtemporal.Client(t)
	ctx := context.Background()
	h := newHarnessWith(t, schedules.NewTemporalScheduler(tc, "orch-"+uuid.NewString()))
	c := h.clients(h.token("team-a", auth.ScopeAdmin))
	job := "nightly-" + uuid.NewString()[:8]

	describe := func() (*client.ScheduleDescription, error) {
		resp, err := c.schedules.GetSchedule(ctx, connect.NewRequest(&ajsv1.GetScheduleRequest{JobName: job}))
		if err != nil {
			return nil, err
		}
		return tc.ScheduleClient().GetHandle(ctx, resp.Msg.GetSchedule().GetTemporalScheduleId()).Describe(ctx)
	}
	versionOf := func(d *client.ScheduleDescription) int32 {
		t.Helper()
		a := d.Schedule.Action.(*client.ScheduleWorkflowAction) //nolint:forcetypeassert // test
		var in runs.WorkflowInput
		if err := converter.GetDefaultDataConverter().FromPayload(a.Args[0].(*commonpb.Payload), &in); err != nil { //nolint:forcetypeassert // test
			t.Fatal(err)
		}
		j, err := h.q.GetJobByName(ctx, db.GetJobByNameParams{NamespaceID: h.namespaceUUID("team-a"), Name: job})
		if err != nil {
			t.Fatal(err)
		}
		v, err := h.q.GetJobVersionByID(ctx, db.GetJobVersionByIDParams{NamespaceID: j.NamespaceID, ID: uuid.MustParse(in.JobVersionID)})
		if err != nil {
			t.Fatal(err)
		}
		return v.Version
	}
	nextAt := func(d *client.ScheduleDescription) time.Time {
		t.Helper()
		if len(d.Info.NextActionTimes) == 0 {
			t.Fatal("no next action time")
		}
		return d.Info.NextActionTimes[0].UTC()
	}

	// Create.
	resp := mustDeploy(t, c, job, scheduledSpec(t, map[string]any{"cron": "0 2 * * *", "overlap": "OVERLAP_POLICY_BUFFER_ONE"}))
	if resp.GetSchedule().GetSyncPending() {
		t.Fatal("create not applied")
	}
	t.Cleanup(func() {
		_ = tc.ScheduleClient().GetHandle(context.Background(), resp.GetSchedule().GetTemporalScheduleId()).Delete(context.Background())
	})
	d, err := describe()
	if err != nil {
		t.Fatalf("describe: %v", err)
	}
	if d.Schedule.Policy.Overlap != enumspb.SCHEDULE_OVERLAP_POLICY_BUFFER_ONE || versionOf(d) != 1 {
		t.Fatalf("created: overlap %v, version %d", d.Schedule.Policy.Overlap, versionOf(d))
	}
	if at := nextAt(d); at.Hour() != 2 || at.Minute() != 0 {
		t.Fatalf("next run at %v, want 02:00", at)
	}

	// Update: new cron, time zone, policy and version.
	mustDeploy(t, c, job, scheduledSpec(t, map[string]any{"cron": "30 4 * * *", "timezone": "Asia/Tokyo"}))
	if d, err = describe(); err != nil {
		t.Fatalf("describe: %v", err)
	}
	if d.Schedule.Policy.Overlap != enumspb.SCHEDULE_OVERLAP_POLICY_SKIP || versionOf(d) != 2 ||
		d.Schedule.Spec.TimeZoneName != "Asia/Tokyo" {
		t.Fatalf("updated: overlap %v, version %d, tz %q", d.Schedule.Policy.Overlap, versionOf(d), d.Schedule.Spec.TimeZoneName)
	}
	if at := nextAt(d); at.Hour() != 19 || at.Minute() != 30 { // 04:30 in Tokyo
		t.Fatalf("next run at %v, want 19:30 UTC", at)
	}

	// Pause and resume reach Temporal and survive a redeploy.
	if _, err := c.schedules.PauseSchedule(ctx, connect.NewRequest(&ajsv1.PauseScheduleRequest{JobName: job, Note: "maintenance"})); err != nil {
		t.Fatalf("pause: %v", err)
	}
	mustDeploy(t, c, job, scheduledSpec(t, map[string]any{"cron": "30 4 * * *", "timezone": "Asia/Tokyo"}))
	if d, err = describe(); err != nil || !d.Schedule.State.Paused || versionOf(d) != 3 {
		t.Fatalf("after pause and redeploy: %v, paused %v", err, d != nil && d.Schedule.State.Paused)
	}
	if _, err := c.schedules.ResumeSchedule(ctx, connect.NewRequest(&ajsv1.ResumeScheduleRequest{JobName: job})); err != nil {
		t.Fatalf("resume: %v", err)
	}
	if d, err = describe(); err != nil || d.Schedule.State.Paused {
		t.Fatalf("after resume: %v", err)
	}

	// Remove.
	id := resp.GetSchedule().GetTemporalScheduleId()
	mustDeploy(t, c, job, scheduledSpec(t, nil))
	if _, err := tc.ScheduleClient().GetHandle(ctx, id).Describe(ctx); err == nil {
		t.Fatal("schedule still in Temporal after an unscheduled deploy")
	}

	// And create again.
	if resp := mustDeploy(t, c, job, scheduledSpec(t, map[string]any{"cron": "0 6 * * *"})); resp.GetSchedule().GetSyncPending() {
		t.Fatal("re-create not applied")
	}
	if d, err = describe(); err != nil || versionOf(d) != 5 {
		t.Fatalf("re-created: %v", err)
	}
}

// Run times are computed in Go, so a handler with no Temporal syncer
// still shows them.
func TestGetScheduleNextTimesFromGo(t *testing.T) {
	h := newHarnessWith(t, nil)
	a := h.clients(h.token("team-a", auth.ScopeAdmin))
	mustDeploy(t, a, "frequent", scheduledSpec(t, map[string]any{"cron": "*/5 * * * *"}))
	s := getSchedule(t, a, "frequent")
	got := s.GetNextRunTimes()
	if len(got) != 20 || s.GetNextRunTimesUnavailable() {
		t.Fatalf("got %d next run times, unavailable %v; want 20", len(got), s.GetNextRunTimesUnavailable())
	}
	for i := 1; i < len(got); i++ {
		if d := got[i].AsTime().Sub(got[i-1].AsTime()); d != 5*time.Minute {
			t.Fatalf("times %d and %d are %v apart, want 5m", i-1, i, d)
		}
	}
}

func TestGetSchedulePausedHasNoNextTimes(t *testing.T) {
	h := newHarnessWith(t, nil)
	a := h.clients(h.token("team-a", auth.ScopeAdmin))
	mustDeploy(t, a, "frequent", scheduledSpec(t, map[string]any{"cron": "*/5 * * * *"}))
	if _, err := a.schedules.PauseSchedule(context.Background(), connect.NewRequest(&ajsv1.PauseScheduleRequest{JobName: "frequent"})); err != nil {
		t.Fatal(err)
	}
	s := getSchedule(t, a, "frequent")
	if !s.GetPaused() || len(s.GetNextRunTimes()) != 0 || s.GetNextRunTimesUnavailable() {
		t.Fatalf("schedule = %v, want paused with no next run times and not flagged unavailable", s)
	}
}
