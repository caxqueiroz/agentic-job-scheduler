// Command api serves the Connect-RPC API used by the UI, the CLI, the MCP
// server and the Python SDK.
package main

import (
	"os"
	// Embeds the IANA time zone database, so schedules in any zone load
	// even on an image without system zoneinfo.
	_ "time/tzdata"

	"github.com/caxqueiroz/agentic-job-scheduler/internal/api"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/app"
)

func main() {
	os.Exit(app.Main(app.Service{Name: "api", DefaultPort: "8080", Setup: api.Setup}))
}
