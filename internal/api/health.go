// Package api implements the Connect-RPC services served by cmd/api.
package api

import (
	"context"
	"log/slog"
	"net/http"

	"connectrpc.com/connect"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1/ajsv1connect"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/version"
)

// HealthServer implements ajs.v1.HealthService.
type HealthServer struct{}

var _ ajsv1connect.HealthServiceHandler = HealthServer{}

// Check reports that the API is serving.
func (HealthServer) Check(_ context.Context, _ *connect.Request[ajsv1.CheckRequest]) (*connect.Response[ajsv1.CheckResponse], error) {
	return connect.NewResponse(&ajsv1.CheckResponse{
		Status:  ajsv1.CheckResponse_STATUS_SERVING,
		Version: version.Version,
	}), nil
}

// Register mounts the API services on mux.
func Register(mux *http.ServeMux, logger *slog.Logger) error {
	path, h := ajsv1connect.NewHealthServiceHandler(HealthServer{})
	mux.Handle(path, h)
	logger.Info("registered service", "path", path)
	return nil
}
