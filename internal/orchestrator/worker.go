package orchestrator

import (
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"

	"github.com/caxqueiroz/agentic-job-scheduler/internal/runs"
)

// Register adds RunJob and the orchestrator's own activities to r (a worker
// or a test environment). Task activities run on the jobs' Python workers,
// not here.
func Register(r worker.Registry, a *Activities) {
	r.RegisterWorkflowWithOptions(RunJob, workflow.RegisterOptions{Name: runs.WorkflowName})
	r.RegisterWorkflowWithOptions(SummarizeFailure, workflow.RegisterOptions{Name: runs.SummarizeWorkflowName})
	r.RegisterActivityWithOptions(a.LoadRun, activity.RegisterOptions{Name: ActivityLoadRun})
	r.RegisterActivityWithOptions(a.CreateScheduledRun, activity.RegisterOptions{Name: ActivityCreateScheduledRun})
	r.RegisterActivityWithOptions(a.IndexScheduledRunFinished, activity.RegisterOptions{Name: ActivityScheduledRunFinished})
	r.RegisterActivityWithOptions(a.IndexRunStarted, activity.RegisterOptions{Name: ActivityRunStarted})
	r.RegisterActivityWithOptions(a.IndexTaskAttempt, activity.RegisterOptions{Name: ActivityTaskAttempt})
	r.RegisterActivityWithOptions(a.IndexRunFinished, activity.RegisterOptions{Name: ActivityRunFinished})
	r.RegisterActivityWithOptions(a.IndexRunLate, activity.RegisterOptions{Name: ActivityRunLate})
	r.RegisterActivityWithOptions(a.IndexApproval, activity.RegisterOptions{Name: ActivityApproval})
	r.RegisterActivityWithOptions(a.IndexEventWait, activity.RegisterOptions{Name: ActivityEventWait})
	r.RegisterActivityWithOptions(a.FindEvent, activity.RegisterOptions{Name: ActivityFindEvent})
}
