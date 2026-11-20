package api

import (
	"context"
	"errors"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1/ajsv1connect"
	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/schedules"
)

const maxPauseNoteBytes = 1000

// ScheduleServer implements ajs.v1.ScheduleService.
type ScheduleServer struct{ *handlers }

var _ ajsv1connect.ScheduleServiceHandler = (*ScheduleServer)(nil)

// syncSchedule applies the job's schedule row to Temporal after a write.
// A failure is left to the reconciler: the change is already recorded.
func (h *handlers) syncSchedule(ctx context.Context, nsID, jobID uuid.UUID) {
	if h.schedules == nil {
		return
	}
	// The syncer logs and records the failure.
	_ = h.schedules.Sync(ctx, nsID, jobID)
}

// schedule returns the job's schedule; NotFound when it has none.
func (h *handlers) schedule(ctx context.Context, j db.Job) (*ajsv1.JobSchedule, error) {
	row, err := h.q.GetSchedule(ctx, db.GetScheduleParams{NamespaceID: j.NamespaceID, JobID: j.ID})
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && row.Deleted) {
		return nil, notFound("schedule")
	}
	if err != nil {
		return nil, h.internalError(ctx, "get schedule failed", err)
	}
	v, err := h.q.GetJobVersionByID(ctx, db.GetJobVersionByIDParams{NamespaceID: j.NamespaceID, ID: row.JobVersionID})
	if err != nil {
		return nil, h.internalError(ctx, "get scheduled version failed", err)
	}
	return &ajsv1.JobSchedule{
		JobName:            j.Name,
		JobVersion:         v.Version,
		Cron:               row.Cron,
		Timezone:           row.Timezone,
		Overlap:            schedules.OverlapToProto(row.Overlap),
		Paused:             row.Paused,
		PauseNote:          row.PauseNote,
		SyncPending:        row.SyncedGeneration < row.Generation,
		TemporalScheduleId: row.TemporalScheduleID,
		UpdatedAt:          ts(row.UpdatedAt),
	}, nil
}

// GetSchedule returns a job's schedule.
func (s *ScheduleServer) GetSchedule(ctx context.Context, req *connect.Request[ajsv1.GetScheduleRequest]) (*connect.Response[ajsv1.GetScheduleResponse], error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	j, err := s.job(ctx, p.NamespaceID, req.Msg.GetJobName())
	if err != nil {
		return nil, err
	}
	out, err := s.schedule(ctx, j)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&ajsv1.GetScheduleResponse{Schedule: out}), nil
}

// PauseSchedule stops a schedule from starting runs.
func (s *ScheduleServer) PauseSchedule(ctx context.Context, req *connect.Request[ajsv1.PauseScheduleRequest]) (*connect.Response[ajsv1.PauseScheduleResponse], error) {
	if len(req.Msg.GetNote()) > maxPauseNoteBytes {
		return nil, invalidArgument("note is longer than %d bytes", maxPauseNoteBytes)
	}
	out, err := s.setPaused(ctx, req.Msg.GetJobName(), true, req.Msg.GetNote())
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&ajsv1.PauseScheduleResponse{Schedule: out}), nil
}

// ResumeSchedule lets a paused schedule start runs again.
func (s *ScheduleServer) ResumeSchedule(ctx context.Context, req *connect.Request[ajsv1.ResumeScheduleRequest]) (*connect.Response[ajsv1.ResumeScheduleResponse], error) {
	out, err := s.setPaused(ctx, req.Msg.GetJobName(), false, "")
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&ajsv1.ResumeScheduleResponse{Schedule: out}), nil
}

func (s *ScheduleServer) setPaused(ctx context.Context, jobName string, paused bool, note string) (*ajsv1.JobSchedule, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	j, err := s.job(ctx, p.NamespaceID, jobName)
	if err != nil {
		return nil, err
	}
	if _, err := s.q.SetSchedulePaused(ctx, db.SetSchedulePausedParams{
		NamespaceID: p.NamespaceID, JobID: j.ID, Paused: paused, PauseNote: note,
	}); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, notFound("schedule")
		}
		return nil, s.internalError(ctx, "set schedule paused failed", err)
	}
	s.syncSchedule(ctx, p.NamespaceID, j.ID)
	s.logger.InfoContext(ctx, "schedule pause changed", "namespace_id", p.NamespaceID.String(),
		"job", j.Name, "paused", paused)
	return s.schedule(ctx, j)
}
