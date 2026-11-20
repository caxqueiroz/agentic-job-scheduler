package api

import (
	"context"
	"errors"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/inputschema"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/runs"
)

// callerTrigger maps the trigger a StartRun caller declares. Schedule and
// webhook runs are started by the server only.
func callerTrigger(t ajsv1.RunTrigger) (string, error) {
	switch t {
	case ajsv1.RunTrigger_RUN_TRIGGER_UNSPECIFIED, ajsv1.RunTrigger_RUN_TRIGGER_API:
		return runs.TriggerAPI, nil
	case ajsv1.RunTrigger_RUN_TRIGGER_MANUAL:
		return runs.TriggerManual, nil
	case ajsv1.RunTrigger_RUN_TRIGGER_AGENT:
		return runs.TriggerAgent, nil
	default:
		return "", invalidArgument("trigger must be MANUAL, AGENT or API")
	}
}

// startRun validates inputs against the version's input schema, records the
// run and starts its workflow. Every query is scoped by nsID.
func (h *handlers) startRun(ctx context.Context, nsID uuid.UUID, j db.Job, v db.JobVersion, inputs map[string]any, trigger string) (runRow, error) {
	inputsJSON, err := inputschema.Canonical(inputs)
	if err != nil {
		return runRow{}, invalidArgument("inputs: %v", err)
	}
	if len(inputsJSON) > maxInputBytes {
		return runRow{}, invalidArgument("inputs are larger than %d bytes", maxInputBytes)
	}
	schema, err := h.schemas.get(v)
	if err != nil {
		return runRow{}, h.internalError(ctx, "compile stored input schema failed", err)
	}
	if err := schema.Validate(inputsJSON); err != nil {
		var ve *inputschema.ValidationError
		if errors.As(err, &ve) {
			return runRow{}, connect.NewError(connect.CodeInvalidArgument, ve)
		}
		return runRow{}, invalidArgument("inputs: %v", err)
	}

	id, err := uuid.NewV7()
	if err != nil {
		return runRow{}, h.internalError(ctx, "generate run id failed", err)
	}
	if _, err := h.q.InsertRun(ctx, db.InsertRunParams{
		ID: id, NamespaceID: nsID, JobID: j.ID, JobVersionID: v.ID,
		Inputs: inputsJSON, WorkflowID: runs.WorkflowID(id), TriggeredBy: trigger,
	}); err != nil {
		return runRow{}, h.internalError(ctx, "insert run failed", err)
	}
	launchErr := h.runs.Launch(ctx, nsID, id, v.ID)
	if launchErr != nil && !errors.Is(launchErr, runs.ErrRejected) {
		return runRow{}, h.internalError(ctx, "start run failed", launchErr)
	}
	run, err := h.getRun(ctx, nsID, id)
	if err != nil {
		return runRow{}, err
	}
	h.logger.InfoContext(ctx, "run started", "namespace_id", nsID.String(),
		"run_id", id.String(), "job", j.Name, "version", v.Version, "status", run.Status, "trigger", trigger)
	if launchErr != nil {
		return runRow{}, connect.NewError(connect.CodeFailedPrecondition,
			errors.New("Temporal rejected the workflow start; run "+id.String()+" is marked failed"))
	}
	return run, nil
}

func (h *handlers) getRun(ctx context.Context, nsID, id uuid.UUID) (runRow, error) {
	r, err := h.q.GetRun(ctx, db.GetRunParams{NamespaceID: nsID, ID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return runRow{}, notFound("run")
	}
	if err != nil {
		return runRow{}, h.internalError(ctx, "get run failed", err)
	}
	return fromGetRow(r), nil
}
