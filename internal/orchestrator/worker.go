package orchestrator

import (
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/workflow"

	"github.com/caxqueiroz/agentic-job-scheduler/internal/runs"
)

// Registry is the part of a Temporal worker (or test environment) that
// registers workflows and activities.
type Registry interface {
	RegisterWorkflowWithOptions(w interface{}, options workflow.RegisterOptions) //nolint:revive // Temporal's signature
	RegisterActivityWithOptions(a interface{}, options activity.RegisterOptions) //nolint:revive // Temporal's signature
}

// Register adds RunJob and the orchestrator's own activities to r. Task
// activities run on the jobs' Python workers, not here.
func Register(r Registry, a *Activities) {
	r.RegisterWorkflowWithOptions(RunJob, workflow.RegisterOptions{Name: runs.WorkflowName})
	r.RegisterActivityWithOptions(a.LoadRun, activity.RegisterOptions{Name: ActivityLoadRun})
	r.RegisterActivityWithOptions(a.IndexRunStarted, activity.RegisterOptions{Name: ActivityRunStarted})
	r.RegisterActivityWithOptions(a.IndexTaskAttempt, activity.RegisterOptions{Name: ActivityTaskAttempt})
	r.RegisterActivityWithOptions(a.IndexRunFinished, activity.RegisterOptions{Name: ActivityRunFinished})
}
