// Package version holds the build version, set at link time with
// -ldflags "-X github.com/caxqueiroz/agentic-job-scheduler/internal/version.Version=...".
package version

// Version is the build version. It is "dev" for local builds.
var Version = "dev"
