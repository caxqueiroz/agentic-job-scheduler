package api

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sync"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"google.golang.org/protobuf/encoding/protojson"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1/ajsv1connect"
	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/calendar"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/inputschema"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/jobspec"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/schedules"
)

const (
	maxSpecBytes    = 1 << 20
	maxCodeRefBytes = 1000
)

// jobNameRE matches the CHECK constraint on jobs.name.
var jobNameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)

// JobServer implements ajs.v1.JobService.
type JobServer struct{ *handlers }

var _ ajsv1connect.JobServiceHandler = (*JobServer)(nil)

func validJobName(name string) error {
	if !jobNameRE.MatchString(name) {
		return invalidArgument("job_name must be 1-128 letters, digits, '_', '.' or '-', starting with a letter or digit")
	}
	return nil
}

// checkEventTasks decodes the tasks of a spec and refuses bad event tasks.
// Only the tasks are read, and unknown fields are ignored, as the other
// deploy checks do.
func checkEventTasks(specJSON []byte) error {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(specJSON, &doc); err != nil {
		return fmt.Errorf("decode spec: %w", err)
	}
	raw, ok := doc["tasks"]
	if !ok {
		return nil
	}
	tasks, err := json.Marshal(map[string]json.RawMessage{"tasks": raw})
	if err != nil {
		return fmt.Errorf("decode tasks: %w", err)
	}
	var spec ajsv1.JobSpec
	if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(tasks, &spec); err != nil {
		return fmt.Errorf("decode tasks: %w", err)
	}
	return jobspec.CheckEventTasks(&spec)
}

// checkLateAfter decodes late_after and run_timeout of a spec and refuses a
// bad late_after. Unknown fields are ignored, as in the other deploy checks.
func checkLateAfter(specJSON []byte) error {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(specJSON, &doc); err != nil {
		return fmt.Errorf("decode spec: %w", err)
	}
	part := make(map[string]json.RawMessage, 2)
	for _, key := range []string{"lateAfter", "late_after", "runTimeout", "run_timeout"} {
		if raw, ok := doc[key]; ok {
			part[key] = raw
		}
	}
	if len(part) == 0 {
		return nil
	}
	raw, err := json.Marshal(part)
	if err != nil {
		return fmt.Errorf("decode durations: %w", err)
	}
	var spec ajsv1.JobSpec
	if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(raw, &spec); err != nil {
		return fmt.Errorf("decode durations: %w", err)
	}
	return jobspec.CheckLateAfter(&spec)
}

// DeployJobVersion stores a new immutable version. Versions of one job are
// numbered in one transaction that locks the job row, so concurrent deploys
// get distinct, consecutive numbers.
func (s *JobServer) DeployJobVersion(ctx context.Context, req *connect.Request[ajsv1.DeployJobVersionRequest]) (*connect.Response[ajsv1.DeployJobVersionResponse], error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	m := req.Msg
	if err := validJobName(m.GetJobName()); err != nil {
		return nil, err
	}
	if m.GetCodeRef() == "" || len(m.GetCodeRef()) > maxCodeRefBytes {
		return nil, invalidArgument("code_ref must be 1 to %d bytes", maxCodeRefBytes)
	}
	if m.GetSpec() == nil {
		return nil, invalidArgument("spec is required")
	}
	if len(m.GetPauseNote()) > maxPauseNoteBytes {
		return nil, invalidArgument("pause_note is longer than %d bytes", maxPauseNoteBytes)
	}
	if m.GetPauseNote() != "" && !m.GetPauseSchedule() {
		return nil, invalidArgument("pause_note needs pause_schedule")
	}
	specJSON, err := inputschema.Canonical(m.GetSpec().AsMap())
	if err != nil {
		return nil, invalidArgument("spec: %v", err)
	}
	if len(specJSON) > maxSpecBytes {
		return nil, invalidArgument("spec is larger than %d bytes", maxSpecBytes)
	}
	schema, err := inputschema.FromSpec(specJSON)
	if err != nil {
		return nil, invalidArgument("spec: %v", err)
	}
	sched, hasSched, err := schedules.FromSpec(specJSON)
	if err != nil {
		return nil, invalidArgument("spec: %v", err)
	}
	if err := checkEventTasks(specJSON); err != nil {
		return nil, invalidArgument("spec: %v", err)
	}
	if err := checkLateAfter(specJSON); err != nil {
		return nil, invalidArgument("spec: %v", err)
	}
	if hasSched {
		// Scheduled runs start with empty inputs.
		if err := schema.Validate([]byte("{}")); err != nil {
			return nil, invalidArgument("spec: a scheduled job's input schema must accept empty inputs: %v", err)
		}
	}
	digest := sha256.Sum256(specJSON)

	var (
		v   db.JobVersion
		job db.Job
	)
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := db.New(tx)
		job, err = lockOrCreateJob(ctx, q, p.NamespaceID, m.GetJobName())
		if err != nil {
			return err
		}
		v, err = q.InsertJobVersion(ctx, db.InsertJobVersionParams{
			NamespaceID: p.NamespaceID,
			JobID:       job.ID,
			Version:     job.LatestVersion + 1,
			Spec:        specJSON,
			CodeRef:     m.GetCodeRef(),
			SpecDigest:  digest[:],
		})
		if err != nil {
			return fmt.Errorf("insert version: %w", err)
		}
		if err := q.SetJobLatestVersion(ctx, db.SetJobLatestVersionParams{
			NamespaceID: p.NamespaceID, ID: job.ID, LatestVersion: v.Version,
		}); err != nil {
			return fmt.Errorf("set latest version: %w", err)
		}
		// The job's schedule follows its latest version. A paused deploy
		// writes the pause in the same row write, so the first apply to
		// Temporal already carries it.
		if hasSched {
			params := db.PutScheduleWantedParams{
				NamespaceID: p.NamespaceID, JobID: job.ID, JobVersionID: v.ID,
				TemporalScheduleID: schedules.ScheduleID(p.NamespaceID, job.ID),
				Cron:               sched.Cron, Timezone: sched.Timezone, Overlap: sched.Overlap,
				Paused: m.GetPauseSchedule(), PauseNote: m.GetPauseNote(),
			}
			if err := scheduleCalendar(ctx, q, p.NamespaceID, sched, &params); err != nil {
				return err
			}
			if _, err := q.PutScheduleWanted(ctx, params); err != nil {
				return fmt.Errorf("put schedule: %w", err)
			}
		} else if _, err := q.TombstoneSchedule(ctx, db.TombstoneScheduleParams{NamespaceID: p.NamespaceID, JobID: job.ID}); err != nil {
			return fmt.Errorf("remove schedule: %w", err)
		}
		return nil
	})
	var ce *connect.Error
	if errors.As(err, &ce) {
		return nil, ce
	}
	if err != nil {
		return nil, s.internalError(ctx, "deploy job version failed", err)
	}
	s.syncSchedule(ctx, p.NamespaceID, job.ID)
	out, err := versionToProto(m.GetJobName(), v)
	if err != nil {
		return nil, s.internalError(ctx, "encode job version failed", err)
	}
	resp := &ajsv1.DeployJobVersionResponse{Version: out}
	if hasSched {
		if resp.Schedule, err = s.schedule(ctx, job); err != nil {
			return nil, err
		}
	}
	s.logger.InfoContext(ctx, "job version deployed",
		"namespace_id", p.NamespaceID.String(), "job", m.GetJobName(), "version", v.Version, "scheduled", hasSched,
		"pause_schedule", m.GetPauseSchedule())
	return connect.NewResponse(resp), nil
}

// lockOrCreateJob locks the live job named name, creating it first when
// there is none. A delete that commits while LockJob waits for the row
// leaves no live job to lock; the second pass sees the delete and creates a
// new job. (A delete that has already marked the row makes EnsureJob wait
// instead, and then create the new job at once.)
//
// The returned job's LatestVersion is at least the highest version of any
// deleted job of that name, so the next version never reuses a number:
// clients look versions up by job name. It is read after the lock is held,
// when no other job of the name can still be deleted (only the live one
// could be, and this transaction holds it).
func lockOrCreateJob(ctx context.Context, q *db.Queries, nsID uuid.UUID, name string) (db.Job, error) {
	for range 2 {
		if err := q.EnsureJob(ctx, db.EnsureJobParams{NamespaceID: nsID, Name: name}); err != nil {
			return db.Job{}, fmt.Errorf("ensure job: %w", err)
		}
		job, err := q.LockJob(ctx, db.LockJobParams{NamespaceID: nsID, Name: name})
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return db.Job{}, fmt.Errorf("lock job: %w", err)
		}
		floor, err := q.DeletedJobsLatestVersion(ctx, db.DeletedJobsLatestVersionParams{NamespaceID: nsID, Name: name})
		if err != nil {
			return db.Job{}, fmt.Errorf("deleted jobs' versions: %w", err)
		}
		job.LatestVersion = max(job.LatestVersion, floor)
		return job, nil
	}
	return db.Job{}, errors.New("lock job: the job was deleted twice during one deploy")
}

// ListJobs lists jobs by name.
func (s *JobServer) ListJobs(ctx context.Context, req *connect.Request[ajsv1.ListJobsRequest]) (*connect.Response[ajsv1.ListJobsResponse], error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	size, err := pageSize(req.Msg.GetPageSize())
	if err != nil {
		return nil, err
	}
	c, _, err := decodeCursor(req.Msg.GetPageToken())
	if err != nil {
		return nil, err
	}
	rows, err := s.q.ListJobs(ctx, db.ListJobsParams{NamespaceID: p.NamespaceID, AfterName: c.Name, RowLimit: size + 1})
	if err != nil {
		return nil, s.internalError(ctx, "list jobs failed", err)
	}
	resp := &ajsv1.ListJobsResponse{Jobs: []*ajsv1.Job{}}
	if int32(len(rows)) > size {
		rows = rows[:size]
		resp.NextPageToken = encodeCursor(cursor{Name: rows[len(rows)-1].Name})
	}
	for _, j := range rows {
		resp.Jobs = append(resp.Jobs, jobToProto(j))
	}
	return connect.NewResponse(resp), nil
}

func (s *handlers) job(ctx context.Context, nsID uuid.UUID, name string) (db.Job, error) {
	if err := validJobName(name); err != nil {
		return db.Job{}, err
	}
	j, err := s.q.GetJobByName(ctx, db.GetJobByNameParams{NamespaceID: nsID, Name: name})
	if errors.Is(err, pgx.ErrNoRows) {
		return db.Job{}, notFound("job")
	}
	if err != nil {
		return db.Job{}, s.internalError(ctx, "get job failed", err)
	}
	return j, nil
}

// GetJob returns one job.
func (s *JobServer) GetJob(ctx context.Context, req *connect.Request[ajsv1.GetJobRequest]) (*connect.Response[ajsv1.GetJobResponse], error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	j, err := s.job(ctx, p.NamespaceID, req.Msg.GetName())
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&ajsv1.GetJobResponse{Job: jobToProto(j)}), nil
}

// ListJobVersions lists a job's versions, newest first.
func (s *JobServer) ListJobVersions(ctx context.Context, req *connect.Request[ajsv1.ListJobVersionsRequest]) (*connect.Response[ajsv1.ListJobVersionsResponse], error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	size, err := pageSize(req.Msg.GetPageSize())
	if err != nil {
		return nil, err
	}
	c, has, err := decodeCursor(req.Msg.GetPageToken())
	if err != nil {
		return nil, err
	}
	j, err := s.job(ctx, p.NamespaceID, req.Msg.GetJobName())
	if err != nil {
		return nil, err
	}
	before := j.LatestVersion + 1
	if has {
		before = c.Version
	}
	rows, err := s.q.ListJobVersions(ctx, db.ListJobVersionsParams{
		NamespaceID: p.NamespaceID, JobID: j.ID, BeforeVersion: before, RowLimit: size + 1,
	})
	if err != nil {
		return nil, s.internalError(ctx, "list job versions failed", err)
	}
	resp := &ajsv1.ListJobVersionsResponse{Versions: []*ajsv1.JobVersion{}}
	if int32(len(rows)) > size {
		rows = rows[:size]
		resp.NextPageToken = encodeCursor(cursor{Version: rows[len(rows)-1].Version})
	}
	for _, v := range rows {
		out, err := versionToProto(j.Name, v)
		if err != nil {
			return nil, s.internalError(ctx, "encode job version failed", err)
		}
		resp.Versions = append(resp.Versions, out)
	}
	return connect.NewResponse(resp), nil
}

// jobVersion returns a version of a job; version 0 means the latest.
func (s *handlers) jobVersion(ctx context.Context, j db.Job, version int32) (db.JobVersion, error) {
	if version < 0 {
		return db.JobVersion{}, invalidArgument("version must not be negative")
	}
	if version == 0 {
		version = j.LatestVersion
	}
	v, err := s.q.GetJobVersion(ctx, db.GetJobVersionParams{NamespaceID: j.NamespaceID, JobID: j.ID, Version: version})
	if errors.Is(err, pgx.ErrNoRows) {
		return db.JobVersion{}, notFound("job version")
	}
	if err != nil {
		return db.JobVersion{}, s.internalError(ctx, "get job version failed", err)
	}
	return v, nil
}

// GetJobVersion returns one version of a job.
func (s *JobServer) GetJobVersion(ctx context.Context, req *connect.Request[ajsv1.GetJobVersionRequest]) (*connect.Response[ajsv1.GetJobVersionResponse], error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	j, err := s.job(ctx, p.NamespaceID, req.Msg.GetJobName())
	if err != nil {
		return nil, err
	}
	v, err := s.jobVersion(ctx, j, req.Msg.GetVersion())
	if err != nil {
		return nil, err
	}
	out, err := versionToProto(j.Name, v)
	if err != nil {
		return nil, s.internalError(ctx, "encode job version failed", err)
	}
	return connect.NewResponse(&ajsv1.GetJobVersionResponse{Version: out}), nil
}

// DeleteJob marks a job deleted, turns its schedule into a tombstone and
// revokes its webhooks in one transaction, then applies the schedule's
// removal to Temporal. Its versions and runs stay; runs already started go
// on. A failed Temporal call is left to the reconciler.
func (s *JobServer) DeleteJob(ctx context.Context, req *connect.Request[ajsv1.DeleteJobRequest]) (*connect.Response[ajsv1.DeleteJobResponse], error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	name := req.Msg.GetName()
	if err := validJobName(name); err != nil {
		return nil, err
	}
	var (
		job       db.Job
		found     bool
		scheduled bool
	)
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := db.New(tx)
		var err error
		job, err = q.LockJob(ctx, db.LockJobParams{NamespaceID: p.NamespaceID, Name: name})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("lock job: %w", err)
		}
		found = true
		if _, err := q.MarkJobDeleted(ctx, db.MarkJobDeletedParams{NamespaceID: p.NamespaceID, ID: job.ID}); err != nil {
			return fmt.Errorf("mark job deleted: %w", err)
		}
		n, err := q.TombstoneSchedule(ctx, db.TombstoneScheduleParams{NamespaceID: p.NamespaceID, JobID: job.ID})
		if err != nil {
			return fmt.Errorf("remove schedule: %w", err)
		}
		scheduled = n > 0
		// Every webhook of the job: the run webhook and its event webhooks.
		if _, err := q.RevokeAllJobWebhooks(ctx, db.RevokeAllJobWebhooksParams{NamespaceID: p.NamespaceID, JobID: job.ID}); err != nil {
			return fmt.Errorf("revoke webhooks: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, s.internalError(ctx, "delete job failed", err)
	}
	if !found {
		return nil, notFound("job")
	}
	// A schedule removed earlier may still be waiting for Temporal too.
	s.syncSchedule(ctx, p.NamespaceID, job.ID)
	resp := &ajsv1.DeleteJobResponse{}
	row, err := s.q.GetSchedule(ctx, db.GetScheduleParams{NamespaceID: p.NamespaceID, JobID: job.ID})
	switch {
	case errors.Is(err, pgx.ErrNoRows):
	case err != nil:
		return nil, s.internalError(ctx, "get schedule failed", err)
	default:
		resp.ScheduleSyncPending = row.SyncedGeneration < row.Generation
	}
	s.logger.InfoContext(ctx, "job deleted", "namespace_id", p.NamespaceID.String(), "job", name,
		"job_id", job.ID.String(), "schedule_removed", scheduled, "schedule_sync_pending", resp.GetScheduleSyncPending())
	return connect.NewResponse(resp), nil
}

// schemaCache keeps compiled input schemas by spec digest. Specs are
// immutable, so an entry never goes stale.
type schemaCache struct {
	mu    sync.Mutex
	max   int
	items map[[32]byte]*inputschema.Schema
}

func newSchemaCache(maxItems int) *schemaCache {
	return &schemaCache{max: maxItems, items: map[[32]byte]*inputschema.Schema{}}
}

func (c *schemaCache) get(v db.JobVersion) (*inputschema.Schema, error) {
	var key [32]byte
	copy(key[:], v.SpecDigest)
	c.mu.Lock()
	s, ok := c.items[key]
	c.mu.Unlock()
	if ok {
		return s, nil
	}
	s, err := inputschema.FromSpec(v.Spec)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	if len(c.items) >= c.max {
		clear(c.items)
	}
	c.items[key] = s
	c.mu.Unlock()
	return s, nil
}

// scheduleCalendar resolves the calendar a schedule names, in the deploy's
// transaction, and fills in the calendar and business-day columns. A
// missing calendar, or a business day the calendar's weekend days can
// never reach, is invalid_argument.
func scheduleCalendar(ctx context.Context, q *db.Queries, nsID uuid.UUID, sched schedules.Spec, params *db.PutScheduleWantedParams) error {
	if sched.Calendar == "" {
		return nil
	}
	cal, err := q.ShareCalendarByName(ctx, db.ShareCalendarByNameParams{NamespaceID: nsID, Name: sched.Calendar})
	if errors.Is(err, pgx.ErrNoRows) {
		return invalidArgument("spec: schedule: calendar %q does not exist in this namespace", sched.Calendar)
	}
	if err != nil {
		return fmt.Errorf("get calendar: %w", err)
	}
	params.CalendarID = &cal.ID
	b := sched.BusinessDay
	if b == nil {
		return nil
	}
	c, err := calendar.New(calendar.ISOWeekdays(cal.WeekendDays), nil)
	if err != nil {
		return fmt.Errorf("calendar %s: %w", cal.Name, err)
	}
	if n := max(b.N, -b.N); n > c.MaxBusinessDaysInMonth() {
		return invalidArgument("spec: schedule: calendar %s can never have a %s business day in a month: it has at most %d",
			cal.Name, calendar.Ordinal(n), c.MaxBusinessDaysInMonth())
	}
	params.BusinessDayN = pgtype.Int2{Int16: int16(b.N), Valid: true}
	params.BusinessDayAt = pgtype.Text{String: b.At(), Valid: true}
	return nil
}
