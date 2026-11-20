// Command orchestrator will run the RunJob Temporal workflow worker. For now
// it starts, logs and serves /healthz.
package main

import (
	"os"

	"github.com/caxqueiroz/agentic-job-scheduler/internal/app"
)

func main() {
	os.Exit(app.Main(app.Service{Name: "orchestrator", DefaultPort: "8081"}))
}
