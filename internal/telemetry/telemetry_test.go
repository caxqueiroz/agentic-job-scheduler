package telemetry

import (
	"context"
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"go.opentelemetry.io/otel"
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

	h, err := otel.Meter(TemporalMeterName).Float64Histogram("temporal_activity_execution_latency")
	if err != nil {
		t.Fatal(err)
	}
	h.Record(context.Background(), 0.004)
	other, err := otel.Meter("other").Float64Histogram("other_latency")
	if err != nil {
		t.Fatal(err)
	}
	other.Record(context.Background(), 0.004)

	rec := httptest.NewRecorder()
	tel.Metrics.ServeHTTP(rec, httptest.NewRequestWithContext(context.Background(), "GET", "/metrics", nil))
	body, _ := io.ReadAll(rec.Body)
	text := string(body)
	if !strings.Contains(text, `temporal_activity_execution_latency_bucket{`) || !strings.Contains(text, `le="0.005"`) {
		t.Fatalf("temporal histogram lacks sub-second buckets:\n%s", grepLines(text, "temporal_activity_execution_latency_bucket"))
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
