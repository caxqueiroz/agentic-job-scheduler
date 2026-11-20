package api

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"connectrpc.com/connect"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1/ajsv1connect"
)

func TestHealthCheckOverConnect(t *testing.T) {
	mux := http.NewServeMux()
	if err := Register(mux, slog.New(slog.NewTextHandler(io.Discard, nil))); err != nil {
		t.Fatalf("Register: %v", err)
	}
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	tests := []struct {
		name string
		opts []connect.ClientOption
	}{
		{name: "connect protocol"},
		{name: "grpc-web protocol", opts: []connect.ClientOption{connect.WithGRPCWeb()}},
		{name: "json codec", opts: []connect.ClientOption{connect.WithProtoJSON()}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := ajsv1connect.NewHealthServiceClient(srv.Client(), srv.URL, tt.opts...)
			resp, err := client.Check(context.Background(), connect.NewRequest(&ajsv1.CheckRequest{}))
			if err != nil {
				t.Fatalf("Check: %v", err)
			}
			if got := resp.Msg.GetStatus(); got != ajsv1.CheckResponse_STATUS_SERVING {
				t.Fatalf("status = %v, want SERVING", got)
			}
			if resp.Msg.GetVersion() == "" {
				t.Fatal("version is empty")
			}
		})
	}
}
