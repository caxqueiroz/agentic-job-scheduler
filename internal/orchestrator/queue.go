// Package orchestrator runs jobs: the RunJob Temporal workflow walks a job
// version's task graph and starts each task as an activity on the job's
// Python task queue, and local activities keep the run index in Postgres up
// to date.
package orchestrator

// TaskQueueFor returns the Temporal task queue the Python worker of a job
// polls: "ajs.<namespace id>.<job name>". Every version of a job shares it.
// Job names match ^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$, so the result is a
// valid queue name.
func TaskQueueFor(namespaceID, jobName string) string {
	return "ajs." + namespaceID + "." + jobName
}
