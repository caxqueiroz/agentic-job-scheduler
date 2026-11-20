// Command orchestrator runs the RunJob Temporal workflow worker: it walks
// each run's task graph, starts tasks on the jobs' Python task queues and
// keeps the run index in Postgres up to date. It serves /healthz.
package main

import (
	"os"

	"github.com/caxqueiroz/agentic-job-scheduler/internal/app"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/orchestrator"
)

func main() {
	os.Exit(app.Main(app.Service{Name: "orchestrator", DefaultPort: "8081", Setup: orchestrator.Setup}))
}
