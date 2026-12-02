package api

import (
	"context"
	"errors"
	"strings"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/explain"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/runs"
)

const (
	defaultJobFailures = 5
	maxJobFailures     = 20
)

// ListJobFailures returns the job's most recent failed runs, newest first,
// each with the failure class computed on read and a one-line redacted
// summary. It builds the explanation from the run index only; it never asks
// for a language model summary.
func (s *InsightsServer) ListJobFailures(ctx context.Context, req *connect.Request[ajsv1.ListJobFailuresRequest]) (*connect.Response[ajsv1.ListJobFailuresResponse], error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	n := req.Msg.GetLimit()
	switch {
	case n < 0 || n > maxJobFailures:
		return nil, invalidArgument("limit must be between 0 and %d", maxJobFailures)
	case n == 0:
		n = defaultJobFailures
	}
	job, err := s.q.GetJobByName(ctx, db.GetJobByNameParams{NamespaceID: p.NamespaceID, Name: req.Msg.GetJobName()})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, notFound("job")
		}
		return nil, s.internalError(ctx, "get job failed", err)
	}
	rows, err := s.q.ListRuns(ctx, db.ListRunsParams{
		NamespaceID: p.NamespaceID, JobID: &job.ID, Statuses: []string{runs.StatusFailed},
		Triggers: []string{}, RowLimit: n,
	})
	if err != nil {
		return nil, s.internalError(ctx, "list failed runs failed", err)
	}
	resp := &ajsv1.ListJobFailuresResponse{Failures: []*ajsv1.JobFailure{}}
	for _, row := range rows {
		r := fromListRow(row)
		in, err := s.failureInput(ctx, p.NamespaceID, r)
		if err != nil {
			return nil, err
		}
		e := explain.Failure(in)
		f := &ajsv1.JobFailure{
			RunId:        r.ID.String(),
			FailureClass: e.GetClassification(),
			TaskId:       e.GetFailedTask().GetTaskId(),
			Summary:      firstLine(explain.RedactText(e.GetSummary())),
		}
		if r.FinishedAt.Valid {
			f.FinishedAt = ts(r.FinishedAt.Time)
		}
		resp.Failures = append(resp.Failures, f)
	}
	return connect.NewResponse(resp), nil
}

// firstLine is the first non-empty line of s, trimmed.
func firstLine(s string) string {
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			return l
		}
	}
	return ""
}
