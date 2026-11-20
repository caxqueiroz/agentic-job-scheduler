// Command mcp will serve the MCP server for agents. For now it starts, logs
// and serves /healthz.
package main

import (
	"os"

	"github.com/caxqueiroz/agentic-job-scheduler/internal/app"
)

func main() {
	os.Exit(app.Main(app.Service{Name: "mcp", DefaultPort: "8082"}))
}
