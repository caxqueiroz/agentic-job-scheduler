package telemetry

import (
	"context"
	"log/slog"
	"time"

	"connectrpc.com/connect"
	"go.opentelemetry.io/otel/trace"

	"github.com/caxqueiroz/agentic-job-scheduler/internal/auth"
)

// LoggingInterceptor writes one JSON log line per RPC: procedure, code,
// duration, namespace and token IDs, trace ID. It never logs tokens,
// request or response bodies.
type LoggingInterceptor struct {
	logger *slog.Logger
}

var _ connect.Interceptor = (*LoggingInterceptor)(nil)

// NewLoggingInterceptor returns a LoggingInterceptor.
func NewLoggingInterceptor(logger *slog.Logger) *LoggingInterceptor {
	return &LoggingInterceptor{logger: logger}
}

func (l *LoggingInterceptor) log(ctx context.Context, slot *auth.Slot, procedure string, start time.Time, err error) {
	code := "ok"
	level := slog.LevelInfo
	if err != nil {
		c := connect.CodeOf(err)
		code = c.String()
		if c == connect.CodeInternal || c == connect.CodeUnknown || c == connect.CodeDataLoss {
			level = slog.LevelError
		}
	}
	attrs := []slog.Attr{
		slog.String("procedure", procedure),
		slog.String("code", code),
		slog.Int64("duration_ms", time.Since(start).Milliseconds()),
	}
	if p, ok := slot.Principal(); ok {
		if p.NamespaceID != (auth.Principal{}).NamespaceID {
			attrs = append(attrs, slog.String("namespace_id", p.NamespaceID.String()))
		}
		if p.IsSession() {
			attrs = append(attrs,
				slog.String("user_id", p.UserID.String()),
				slog.String("session_id", p.SessionID.String()))
		} else {
			attrs = append(attrs, slog.String("token_id", p.TokenID.String()))
		}
	}
	if sc := trace.SpanContextFromContext(ctx); sc.HasTraceID() {
		attrs = append(attrs, slog.String("trace_id", sc.TraceID().String()))
	}
	l.logger.LogAttrs(ctx, level, "rpc", attrs...)
}

// WrapUnary implements connect.Interceptor.
func (l *LoggingInterceptor) WrapUnary(next connect.UnaryFunc) connect.UnaryFunc {
	return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
		if req.Spec().IsClient {
			return next(ctx, req)
		}
		start := time.Now()
		ctx, slot := auth.WithSlot(ctx)
		resp, err := next(ctx, req)
		l.log(ctx, slot, req.Spec().Procedure, start, err)
		return resp, err
	}
}

// WrapStreamingClient implements connect.Interceptor.
func (l *LoggingInterceptor) WrapStreamingClient(next connect.StreamingClientFunc) connect.StreamingClientFunc {
	return next
}

// WrapStreamingHandler implements connect.Interceptor.
func (l *LoggingInterceptor) WrapStreamingHandler(next connect.StreamingHandlerFunc) connect.StreamingHandlerFunc {
	return func(ctx context.Context, conn connect.StreamingHandlerConn) error {
		start := time.Now()
		ctx, slot := auth.WithSlot(ctx)
		err := next(ctx, conn)
		l.log(ctx, slot, conn.Spec().Procedure, start, err)
		return err
	}
}
