// Package testtemporal gives tests a client of a shared Temporal dev server
// (the Temporal CLI's, started on a free local port, once per test binary).
//
// Environment:
//   - AJS_TEMPORAL=skip: skip these tests.
//   - AJS_REQUIRE_TEMPORAL=1: fail instead of skipping when the dev server
//     cannot start.
//   - AJS_TEMPORAL_CLI: path of a local temporal binary to use instead of
//     downloading the pinned version.
//
// Packages that call Client must call Stop from TestMain after the tests.
package testtemporal

import (
	"context"
	"log/slog"
	"os"
	"sync"
	"testing"
	"time"

	"go.temporal.io/sdk/client"
	temporallog "go.temporal.io/sdk/log"
	"go.temporal.io/sdk/testsuite"
)

// CLIVersion is the pinned Temporal CLI that provides the dev server. Keep
// it in step with internal/orchestrator's.
const CLIVersion = "v1.4.1"

var (
	once   sync.Once
	server *testsuite.DevServer
	err    error
)

// Client returns a client of the shared dev server, starting it on first use.
func Client(t testing.TB) client.Client {
	t.Helper()
	if os.Getenv("AJS_TEMPORAL") == "skip" {
		t.Skip("AJS_TEMPORAL=skip")
	}
	once.Do(func() {
		logger := temporallog.NewStructuredLogger(slog.New(slog.NewTextHandler(os.Stderr,
			&slog.HandlerOptions{Level: slog.LevelError})))
		opts := testsuite.DevServerOptions{
			ClientOptions: &client.Options{Namespace: "default", Logger: logger, Identity: "ajs-test"},
			LogLevel:      "error",
		}
		if path := os.Getenv("AJS_TEMPORAL_CLI"); path != "" {
			opts.ExistingPath = path
		} else {
			opts.CachedDownload = testsuite.CachedDownload{Version: CLIVersion}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		server, err = testsuite.StartDevServer(ctx, opts)
	})
	if err != nil {
		if os.Getenv("AJS_REQUIRE_TEMPORAL") == "1" {
			t.Fatalf("start Temporal dev server: %v", err)
		}
		t.Skipf("Temporal dev server unavailable: %v", err)
	}
	return server.Client()
}

// Stop stops the dev server if it was started.
func Stop() {
	if server != nil {
		_ = server.Stop()
	}
}
