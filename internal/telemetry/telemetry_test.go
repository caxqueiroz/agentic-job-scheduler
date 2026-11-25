package telemetry

import (
	"context"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	temporalotel "go.temporal.io/sdk/contrib/opentelemetry"
)

// Temporal's SDK times its work in seconds, mostly well under one: its
// histograms get sub-second buckets instead of the default 0, 5, 10, ...
func TestTemporalLatencyBuckets(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", "")
	tel, err := Setup(context.Background(), "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tel.Shutdown(context.Background()) })

	// Through Temporal's own handler (its default meter), as the orchestrator
	// records: a renamed meter would lose the buckets and fail here.
	temporalotel.NewMetricsHandler(temporalotel.MetricsHandlerOptions{}).
		Timer("temporal_activity_execution_latency").Record(4 * time.Millisecond)
	other, err := otel.Meter("other").Float64Histogram("other_latency")
	if err != nil {
		t.Fatal(err)
	}
	other.Record(context.Background(), 0.004)

	rec := httptest.NewRecorder()
	tel.Metrics.ServeHTTP(rec, httptest.NewRequestWithContext(context.Background(), "GET", "/metrics", nil))
	body, _ := io.ReadAll(rec.Body)
	text := string(body)
	lines := grepLines(text, "temporal_activity_execution_latency_seconds_bucket")
	if !strings.Contains(lines, `le="0.005"`) {
		t.Fatalf("temporal histogram lacks sub-second buckets:\n%s", lines)
	}
	if strings.Contains(grepLines(text, "other_latency_bucket"), `le="0.005"`) {
		t.Fatalf("other histograms got Temporal's buckets:\n%s", grepLines(text, "other_latency_bucket"))
	}
}

func grepLines(s, sub string) string {
	var out []string
	for line := range strings.SplitSeq(s, "\n") {
		if strings.Contains(line, sub) {
			out = append(out, line)
		}
	}
	return strings.Join(out, "\n")
}
