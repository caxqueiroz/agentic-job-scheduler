// Command api serves the Connect-RPC API used by the UI, the CLI, the MCP
// server and the Python SDK.
package main

import (
	"os"

	"github.com/caxqueiroz/agentic-job-scheduler/internal/api"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/app"
)

func main() {
	os.Exit(app.Main(app.Service{Name: "api", DefaultPort: "8080", Register: api.Register}))
}
