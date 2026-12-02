package schedules

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/testdb"
)

// fakeScheduler is Temporal's schedule store. Apply can be made to block
// (to hold a sync inside its lock) or to fail.
type fakeScheduler struct {
	mu        sync.Mutex
	schedules map[string]Wanted
	calls     []string
	applyErr  error
	failIDs   map[string]bool // Apply and Exists of these schedules fail
	block     chan struct{}   // when set, Apply waits for it to close
	entered   chan struct{}   // receives when a blocked Apply starts
}

func newFakeScheduler() *fakeScheduler {
	return &fakeScheduler{schedules: map[string]Wanted{}}
}

func (f *fakeScheduler) Apply(ctx context.Context, w Wanted) error {
	f.mu.Lock()
	block, entered := f.block, f.entered
	f.mu.Unlock()
	if block != nil {
		entered <- struct{}{}
		select {
		case <-block:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "apply "+w.Cron)
	if f.applyErr != nil {
		return f.applyErr
	}
	if f.failIDs[w.ScheduleID] {
		return errors.New("refused")
	}
	f.schedules[w.ScheduleID] = w
	return nil
}

func (f *fakeScheduler) Delete(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "delete")
	delete(f.schedules, id)
	return nil
}

func (f *fakeScheduler) Exists(_ context.Context, id string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failIDs[id] {
		return false, errors.New("unavailable")
	}
	_, ok := f.schedules[id]
	return ok, nil
}

func (f *fakeScheduler) NextTimes(_ context.Context, _ string) ([]time.Time, error) {
	return nil, nil
}

func (f *fakeScheduler) get(id string) (Wanted, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	w, ok := f.schedules[id]
	return w, ok
}

func (f *fakeScheduler) blockApply() (release func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.block, f.entered = make(chan struct{}), make(chan struct{}, 1)
	b := f.block
	return func() {
		f.mu.Lock()
		f.block = nil
		f.mu.Unlock()
		close(b)
	}
}

// env is a database with one namespace, one job and two versions.
type env struct {
	pool     *pgxpool.Pool
	q        *db.Queries
	ns, job  uuid.UUID
	versions []uuid.UUID
	id       string
}

func newEnv(t *testing.T) *env {
	t.Helper()
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, testdb.New(t))
	if err != nil {
		t.Fatalf("pool: %v", err)
	}
	t.Cleanup(pool.Close)
	q := db.New(pool)
	ns, err := q.EnsureNamespace(ctx, "team-a")
	if err != nil {
		t.Fatal(err)
	}
	if err := q.EnsureJob(ctx, db.EnsureJobParams{NamespaceID: ns.ID, Name: "nightly"}); err != nil {
		t.Fatal(err)
	}
	job, err := q.GetJobByName(ctx, db.GetJobByNameParams{NamespaceID: ns.ID, Name: "nightly"})
	if err != nil {
		t.Fatal(err)
	}
	e := &env{pool: pool, q: q, ns: ns.ID, job: job.ID, id: ScheduleID(ns.ID, job.ID)}
	for i := range 2 {
		spec := fmt.Sprintf(`{"v":%d}`, i+1)
		sum := sha256.Sum256([]byte(spec))
		v, err := q.InsertJobVersion(ctx, db.InsertJobVersionParams{
			NamespaceID: ns.ID, JobID: job.ID, Version: int32(i + 1), Spec: []byte(spec), CodeRef: "image:1", SpecDigest: sum[:], //nolint:gosec // tiny
		})
		if err != nil {
			t.Fatal(err)
		}
		e.versions = append(e.versions, v.ID)
	}
	return e
}

// put is a deploy of version v with a schedule.
func (e *env) put(t *testing.T, cron string, v int) {
	t.Helper()
	if _, err := e.q.PutScheduleWanted(context.Background(), db.PutScheduleWantedParams{
		NamespaceID: e.ns, JobID: e.job, JobVersionID: e.versions[v-1], TemporalScheduleID: e.id,
		Cron: cron, Timezone: "UTC", Overlap: OverlapSkip,
	}); err != nil {
		t.Errorf("put: %v", err)
	}
}

func (e *env) tombstone(t *testing.T) {
	t.Helper()
	if _, err := e.q.TombstoneSchedule(context.Background(), db.TombstoneScheduleParams{NamespaceID: e.ns, JobID: e.job}); err != nil {
		t.Errorf("tombstone: %v", err)
	}
}

func (e *env) pause(t *testing.T, paused bool) {
	t.Helper()
	if _, err := e.q.SetSchedulePaused(context.Background(), db.SetSchedulePausedParams{
		NamespaceID: e.ns, JobID: e.job, Paused: paused, PauseNote: "maintenance",
	}); err != nil {
		t.Errorf("pause: %v", err)
	}
}

func (e *env) row(t *testing.T) db.JobSchedule {
	t.Helper()
	r, err := e.q.GetSchedule(context.Background(), db.GetScheduleParams{NamespaceID: e.ns, JobID: e.job})
	if err != nil {
		t.Fatalf("get schedule: %v", err)
	}
	return r
}

func newTestSyncer(e *env, f Scheduler) *Syncer {
	return NewSyncer(e.pool, f, slog.New(slog.DiscardHandler), Config{Timeout: 10 * time.Second})
}

// whileBlocked starts write in a goroutine while a sync is held inside
// Apply, checks that the write waits for the sync's lock, then lets the
// sync finish and waits for the write.
func whileBlocked(t *testing.T, e *env, s *Syncer, f *fakeScheduler, write func()) {
	t.Helper()
	release := f.blockApply()
	syncDone := make(chan error, 1)
	go func() { syncDone <- s.Sync(context.Background(), e.ns, e.job) }()
	<-f.entered

	writeDone := make(chan struct{})
	go func() { write(); close(writeDone) }()
	select {
	case <-writeDone:
		t.Fatal("a write did not wait for the sync holding the schedule's lock")
	case <-time.After(200 * time.Millisecond):
	}
	release()
	if err := <-syncDone; err != nil {
		t.Fatalf("sync: %v", err)
	}
	<-writeDone
}

func TestSyncAppliesNewestStateAfterConcurrentWrites(t *testing.T) {
	tests := []struct {
		name  string
		write func(*testing.T, *env)
		check func(*testing.T, *env, *fakeScheduler)
	}{
		{
			name:  "deploy during sync",
			write: func(t *testing.T, e *env) { e.put(t, "30 2 * * *", 2) },
			check: func(t *testing.T, e *env, f *fakeScheduler) {
				w, ok := f.get(e.id)
				if !ok || w.Cron != "30 2 * * *" || w.JobVersionID != e.versions[1] {
					t.Fatalf("temporal has %+v (%v), want the v2 schedule", w, ok)
				}
			},
		},
		{
			name:  "delete during sync",
			write: func(t *testing.T, e *env) { e.tombstone(t) },
			check: func(t *testing.T, e *env, f *fakeScheduler) {
				if _, ok := f.get(e.id); ok {
					t.Fatal("schedule still in temporal after delete")
				}
				if last := f.calls[len(f.calls)-1]; last != "delete" {
					t.Fatalf("calls %v: last is not delete", f.calls)
				}
			},
		},
		{
			name: "pause racing a deploy",
			write: func(t *testing.T, e *env) {
				var wg sync.WaitGroup
				wg.Go(func() { e.pause(t, true) })
				wg.Go(func() { e.put(t, "30 2 * * *", 2) })
				wg.Wait()
			},
			check: func(t *testing.T, e *env, f *fakeScheduler) {
				w, ok := f.get(e.id)
				if !ok || !w.Paused || w.JobVersionID != e.versions[1] || w.Cron != "30 2 * * *" {
					t.Fatalf("temporal has %+v (%v), want paused v2", w, ok)
				}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newEnv(t)
			f := newFakeScheduler()
			s := newTestSyncer(e, f)
			e.put(t, "0 2 * * *", 1)

			whileBlocked(t, e, s, f, func() { tt.write(t, e) })
			// The first sync applied the old generation and acknowledged
			// only that one: the newer one is still unsynced.
			if r := e.row(t); r.SyncedGeneration >= r.Generation {
				t.Fatalf("generation %d marked synced (%d) before it was applied", r.Generation, r.SyncedGeneration)
			}
			// What the writer does after committing.
			if err := s.Sync(context.Background(), e.ns, e.job); err != nil {
				t.Fatalf("sync: %v", err)
			}
			tt.check(t, e, f)
			if r := e.row(t); r.SyncedGeneration != r.Generation {
				t.Fatalf("synced %d, generation %d", r.SyncedGeneration, r.Generation)
			}
			// Nothing more to do: a repeated sync makes no call.
			n := len(f.calls)
			if err := s.Sync(context.Background(), e.ns, e.job); err != nil {
				t.Fatal(err)
			}
			if len(f.calls) != n {
				t.Fatalf("calls %v after an idle sync", f.calls[n:])
			}
		})
	}
}

// Two syncs of one job never overlap: the second waits for the first and
// applies the newest row.
func TestConcurrentSyncsAreSerialized(t *testing.T) {
	e := newEnv(t)
	f := newFakeScheduler()
	s := newTestSyncer(e, f)
	e.put(t, "0 2 * * *", 1)
	whileBlocked(t, e, s, f, func() {
		if err := s.Sync(context.Background(), e.ns, e.job); err != nil {
			t.Errorf("second sync: %v", err)
		}
	})
	if !slices.Equal(f.calls, []string{"apply 0 2 * * *"}) {
		t.Fatalf("calls = %v, want one apply", f.calls)
	}
}

func TestAckIsConditionalOnGeneration(t *testing.T) {
	e := newEnv(t)
	e.put(t, "0 2 * * *", 1)
	e.put(t, "0 3 * * *", 1)
	n, err := e.q.AckScheduleSync(context.Background(), db.AckScheduleSyncParams{NamespaceID: e.ns, JobID: e.job, Generation: 1})
	if err != nil {
		t.Fatal(err)
	}
	if n != 0 || e.row(t).SyncedGeneration != 0 {
		t.Fatalf("stale ack wrote %d rows", n)
	}
}

func TestReconcilerSkipsLockedJobs(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	f := newFakeScheduler()
	s := newTestSyncer(e, f)
	e.put(t, "0 2 * * *", 1)

	tx, err := e.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.New(tx).LockSchedule(ctx, db.LockScheduleParams{NamespaceID: e.ns, JobID: e.job}); err != nil {
		t.Fatal(err)
	}
	n, err := s.ReconcileOnce(ctx)
	if err != nil || n != 0 || len(f.calls) != 0 {
		t.Fatalf("while locked: applied %d, err %v, calls %v", n, err, f.calls)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if n, err := s.ReconcileOnce(ctx); err != nil || n != 1 {
		t.Fatalf("after unlock: applied %d, err %v", n, err)
	}
	if _, ok := f.get(e.id); !ok {
		t.Fatal("schedule not applied")
	}
}

func TestFailedSyncIsRetried(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	f := newFakeScheduler()
	s := newTestSyncer(e, f)
	f.applyErr = errors.New("temporal unavailable")
	e.put(t, "0 2 * * *", 1)
	if err := s.Sync(ctx, e.ns, e.job); err == nil {
		t.Fatal("sync succeeded")
	}
	r := e.row(t)
	if r.SyncedGeneration != 0 || !r.SyncError.Valid {
		t.Fatalf("after failure: synced %d, sync error %v", r.SyncedGeneration, r.SyncError)
	}
	f.mu.Lock()
	f.applyErr = nil
	f.mu.Unlock()
	if n, err := s.ReconcileOnce(ctx); err != nil || n != 1 {
		t.Fatalf("reconcile: applied %d, err %v", n, err)
	}
	r = e.row(t)
	if r.SyncedGeneration != r.Generation || r.SyncError.Valid {
		t.Fatalf("after reconcile: %+v", r)
	}
}

// A create whose outcome was unknown may land after the delete; the
// reconciler removes the schedule again.
func TestReconcilerRemovesScheduleOfTombstone(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	f := newFakeScheduler()
	s := newTestSyncer(e, f)
	e.put(t, "0 2 * * *", 1)
	e.tombstone(t)
	if err := s.Sync(ctx, e.ns, e.job); err != nil {
		t.Fatal(err)
	}
	f.schedules[e.id] = Wanted{ScheduleID: e.id} // the late create
	if _, err := s.ReconcileOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.get(e.id); ok {
		t.Fatal("schedule of a deleted row left in temporal")
	}
}

// Tombstoning twice changes nothing; a later deploy brings the row back.
func TestTombstoneAndRevive(t *testing.T) {
	e := newEnv(t)
	e.put(t, "0 2 * * *", 1)
	e.pause(t, true)
	e.tombstone(t)
	gen := e.row(t).Generation
	e.tombstone(t)
	if e.row(t).Generation != gen {
		t.Fatal("second tombstone bumped the generation")
	}
	if _, err := e.q.SetSchedulePaused(context.Background(), db.SetSchedulePausedParams{NamespaceID: e.ns, JobID: e.job}); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("pause of a deleted schedule: %v", err)
	}
	e.put(t, "0 4 * * *", 2)
	r := e.row(t)
	if r.Deleted || !r.Paused || r.Cron != "0 4 * * *" {
		t.Fatalf("revived row %+v: want not deleted, still paused, new cron", r)
	}
}

// addJob adds job name with one version and a schedule; it returns the
// job's ID and schedule ID.
func (e *env) addJob(t *testing.T, name string) (uuid.UUID, string) {
	t.Helper()
	ctx := context.Background()
	if err := e.q.EnsureJob(ctx, db.EnsureJobParams{NamespaceID: e.ns, Name: name}); err != nil {
		t.Fatal(err)
	}
	job, err := e.q.GetJobByName(ctx, db.GetJobByNameParams{NamespaceID: e.ns, Name: name})
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(name))
	v, err := e.q.InsertJobVersion(ctx, db.InsertJobVersionParams{
		NamespaceID: e.ns, JobID: job.ID, Version: 1, Spec: []byte(`{}`), CodeRef: "image:1", SpecDigest: sum[:],
	})
	if err != nil {
		t.Fatal(err)
	}
	id := ScheduleID(e.ns, job.ID)
	if _, err := e.q.PutScheduleWanted(ctx, db.PutScheduleWantedParams{
		NamespaceID: e.ns, JobID: job.ID, JobVersionID: v.ID, TemporalScheduleID: id,
		Cron: "0 2 * * *", Timezone: "UTC", Overlap: OverlapSkip,
	}); err != nil {
		t.Fatal(err)
	}
	return job.ID, id
}

// With more tombstones than a pass checks, every pass moves on to the ones
// checked least recently, so all of them are checked within their window.
func TestTombstoneChecksRotate(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	f := newFakeScheduler()
	s := NewSyncer(e.pool, f, slog.New(slog.DiscardHandler), Config{BatchSize: 2})
	var ids []string
	for i := range 5 {
		job, id := e.addJob(t, fmt.Sprintf("job-%d", i))
		if _, err := e.q.TombstoneSchedule(ctx, db.TombstoneScheduleParams{NamespaceID: e.ns, JobID: job}); err != nil {
			t.Fatal(err)
		}
		if err := s.Sync(ctx, e.ns, job); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	// Late creates landed for every one of them; the first one's checks fail.
	f.mu.Lock()
	for _, id := range ids {
		f.schedules[id] = Wanted{ScheduleID: id}
	}
	f.failIDs = map[string]bool{ids[0]: true}
	f.mu.Unlock()

	left := func() int {
		f.mu.Lock()
		defer f.mu.Unlock()
		return len(f.schedules)
	}
	// Each pass checks 2, least recently checked first: pass 1 the failing
	// one and job 1, pass 2 jobs 2 and 3, pass 3 job 4 and the failing one.
	for pass, want := range []int{4, 2, 1} {
		if _, err := s.ReconcileOnce(ctx); err != nil {
			t.Fatal(err)
		}
		if left() != want {
			t.Fatalf("after pass %d: %d schedules left, want %d", pass+1, left(), want)
		}
	}
	if _, ok := f.get(ids[0]); !ok {
		t.Fatal("the failing tombstone was removed")
	}
	f.mu.Lock()
	f.failIDs = nil
	f.mu.Unlock()
	// It was just checked, so it comes round again within one rotation
	// (3 passes of 2 for 5 tombstones).
	for range 3 {
		if _, err := s.ReconcileOnce(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if left() != 0 {
		t.Fatalf("%d schedules left a rotation after the failure cleared", left())
	}
}

// Schedules whose sync keeps failing go to the back of the queue, so the
// others are synced even when more than a pass's worth keep failing.
func TestFailingSyncsDoNotStarveOthers(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	f := newFakeScheduler()
	s := NewSyncer(e.pool, f, slog.New(slog.DiscardHandler), Config{BatchSize: 2})
	f.failIDs = map[string]bool{}
	var ids []string
	for i := range 5 {
		_, id := e.addJob(t, fmt.Sprintf("job-%d", i))
		ids = append(ids, id)
		if i < 2 { // the two oldest always fail
			f.failIDs[id] = true
		}
	}
	for range 3 {
		if _, err := s.ReconcileOnce(ctx); err != nil {
			t.Fatal(err)
		}
	}
	for i, id := range ids {
		_, ok := f.get(id)
		if ok == (i < 2) {
			t.Errorf("schedule %d applied = %v", i, ok)
		}
	}
}

func TestSyncerReconcilerCallsOnPass(t *testing.T) {
	e := newEnv(t)
	passes := make(chan time.Duration, 8)
	hook := func(_ context.Context, d time.Duration) { passes <- d }
	s := NewSyncer(e.pool, newFakeScheduler(), slog.New(slog.DiscardHandler), Config{OnPass: hook})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); s.RunReconciler(ctx, 10*time.Millisecond) }()
	select {
	case d := <-passes:
		if d != 10*time.Millisecond {
			t.Errorf("OnPass interval = %v, want 10ms", d)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("OnPass was not called after a successful pass")
	}
	cancel()
	<-done
}

func TestSyncerReconcilerSkipsOnPassWhenPassFails(t *testing.T) {
	e := newEnv(t)
	e.pool.Close() // listing namespaces now fails
	called := make(chan struct{}, 1)
	hook := func(context.Context, time.Duration) { called <- struct{}{} }
	s := NewSyncer(e.pool, newFakeScheduler(), slog.New(slog.DiscardHandler), Config{OnPass: hook})

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	s.RunReconciler(ctx, 10*time.Millisecond)
	select {
	case <-called:
		t.Error("OnPass was called after a failed pass")
	default:
	}
}
