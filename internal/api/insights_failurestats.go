package api

import (
	"context"
	"errors"

	"connectrpc.com/connect"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
)

// GetFailureStats is not implemented yet.
func (s *InsightsServer) GetFailureStats(_ context.Context, _ *connect.Request[ajsv1.GetFailureStatsRequest]) (*connect.Response[ajsv1.GetFailureStatsResponse], error) {
	return nil, connect.NewError(connect.CodeUnimplemented, errors.New("GetFailureStats is not implemented"))
}

// GetJobStats is not implemented yet.
func (s *InsightsServer) GetJobStats(_ context.Context, _ *connect.Request[ajsv1.GetJobStatsRequest]) (*connect.Response[ajsv1.GetJobStatsResponse], error) {
	return nil, connect.NewError(connect.CodeUnimplemented, errors.New("GetJobStats is not implemented"))
}
