package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/caxqueiroz/agentic-job-scheduler/internal/logging"
)

// syncBuffer is a bytes.Buffer safe for the server goroutine and the test.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func messages(t *testing.T, out string) []string {
	t.Helper()
	var msgs []string
	for line := range strings.SplitSeq(strings.TrimSpace(out), "\n") {
		var rec struct {
			Msg string `json:"msg"`
		}
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("log line is not JSON: %q: %v", line, err)
		}
		msgs = append(msgs, rec.Msg)
	}
	return msgs
}

func TestRunStartsLogsAndStops(t *testing.T) {
	tests := []struct {
		name     string
		register func(*http.ServeMux, *slog.Logger) error
		wantErr  bool
		wantMsgs []string
	}{
		{
			name:     "no routes",
			wantMsgs: []string{"starting", "listening", "shutting down"},
		},
		{
			name: "with routes",
			register: func(mux *http.ServeMux, logger *slog.Logger) error {
				mux.HandleFunc("/extra", func(http.ResponseWriter, *http.Request) {})
				logger.Info("registered")
				return nil
			},
			wantMsgs: []string{"starting", "registered", "listening", "shutting down"},
		},
		{
			name: "register fails",
			register: func(*http.ServeMux, *slog.Logger) error {
				return errors.New("boom")
			},
			wantErr:  true,
			wantMsgs: []string{"starting"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("PORT", "0")
			var out syncBuffer
			logger := logging.New(&out, "test", slog.LevelInfo)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			done := make(chan error, 1)
			go func() { done <- run(ctx, Service{Name: "test", DefaultPort: "1", Register: tt.register}, logger) }()

			if !tt.wantErr {
				deadline := time.Now().Add(5 * time.Second)
				for !strings.Contains(out.String(), `"listening"`) {
					if time.Now().After(deadline) {
						t.Fatalf("server never logged listening: %s", out.String())
					}
					time.Sleep(10 * time.Millisecond)
				}
				cancel()
			}

			select {
			case err := <-done:
				if (err != nil) != tt.wantErr {
					t.Fatalf("run error = %v, wantErr %v", err, tt.wantErr)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("run did not return")
			}

			got := messages(t, out.String())
			if strings.Join(got, ",") != strings.Join(tt.wantMsgs, ",") {
				t.Fatalf("log messages = %v, want %v", got, tt.wantMsgs)
			}
		})
	}
}

// TestRunSetupPortInUse: when the port is taken, run must stop the
// background work started by Setup and return, not wait for it forever.
func TestRunSetupPortInUse(t *testing.T) {
	var lc net.ListenConfig
	busy, err := lc.Listen(t.Context(), "tcp", ":0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = busy.Close() })
	_, port, _ := net.SplitHostPort(busy.Addr().String())
	t.Setenv("PORT", port)

	logger := logging.New(io.Discard, "test", slog.LevelInfo)
	svc := Service{Name: "test", DefaultPort: "1", Setup: func(setupCtx context.Context, _ *http.ServeMux, _ *slog.Logger) (func(), error) {
		done := make(chan struct{})
		go func() { // like the reconciler: runs until its context ends
			<-setupCtx.Done()
			close(done)
		}()
		return func() { <-done }, nil
	}}

	result := make(chan error, 1)
	go func() { result <- run(t.Context(), svc, logger) }()
	select {
	case err := <-result:
		if err == nil || !strings.Contains(err.Error(), "listen") {
			t.Fatalf("run error = %v, want a listen error", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("run hung after a listen error")
	}
}

func TestRunSetupAndCleanup(t *testing.T) {
	tests := []struct {
		name        string
		setupErr    error
		wantErr     bool
		wantCleanup bool
	}{
		{name: "cleanup runs after the server stops", wantCleanup: true},
		{name: "setup fails", setupErr: errors.New("boom"), wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("PORT", "0")
			var out syncBuffer
			logger := logging.New(&out, "test", slog.LevelInfo)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			cleaned := make(chan struct{})
			svc := Service{Name: "test", DefaultPort: "1", Setup: func(setupCtx context.Context, mux *http.ServeMux, _ *slog.Logger) (func(), error) {
				if tt.setupErr != nil {
					return nil, tt.setupErr
				}
				if setupCtx.Err() != nil {
					t.Error("setup context already done")
				}
				mux.HandleFunc("/extra", func(http.ResponseWriter, *http.Request) {})
				return func() { close(cleaned) }, nil
			}}
			done := make(chan error, 1)
			go func() { done <- run(ctx, svc, logger) }()

			if !tt.wantErr {
				deadline := time.Now().Add(5 * time.Second)
				for !strings.Contains(out.String(), `"listening"`) {
					if time.Now().After(deadline) {
						t.Fatalf("server never logged listening: %s", out.String())
					}
					time.Sleep(10 * time.Millisecond)
				}
				cancel()
			}
			select {
			case err := <-done:
				if (err != nil) != tt.wantErr {
					t.Fatalf("run error = %v, wantErr %v", err, tt.wantErr)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("run did not return")
			}
			select {
			case <-cleaned:
				if !tt.wantCleanup {
					t.Fatal("cleanup ran, want not")
				}
			default:
				if tt.wantCleanup {
					t.Fatal("cleanup did not run")
				}
			}
		})
	}
}
