package api

import (
	"context"

	"connectrpc.com/connect"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1/ajsv1connect"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/version"
)

// HealthServer implements ajs.v1.HealthService. Like every API method it
// requires a token (scope read); the unauthenticated process probe is the
// plain HTTP /healthz endpoint.
type HealthServer struct{}

var _ ajsv1connect.HealthServiceHandler = HealthServer{}

// Check reports that the API is serving.
func (HealthServer) Check(_ context.Context, _ *connect.Request[ajsv1.CheckRequest]) (*connect.Response[ajsv1.CheckResponse], error) {
	return connect.NewResponse(&ajsv1.CheckResponse{
		Status:  ajsv1.CheckResponse_STATUS_SERVING,
		Version: version.Version,
	}), nil
}
