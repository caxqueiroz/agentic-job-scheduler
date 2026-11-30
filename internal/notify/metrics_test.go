package notify

import (
	"context"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestMetricsCount(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	m, err := NewMetrics(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	m.Count(ctx, TestEvent, OutcomeSent)
	m.Count(ctx, TestEvent, OutcomeSent)
	m.Count(ctx, string(EventRunLate), OutcomeFailed)

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatal(err)
	}
	got := map[[2]string]int64{}
	for _, sm := range rm.ScopeMetrics {
		for _, md := range sm.Metrics {
			if md.Name != "ajs_notifications" {
				continue
			}
			for _, dp := range md.Data.(metricdata.Sum[int64]).DataPoints {
				if dp.Attributes.Len() != 2 {
					t.Errorf("attributes %v, want only event and outcome", dp.Attributes.ToSlice())
				}
				ev, _ := dp.Attributes.Value(attribute.Key("event"))
				out, _ := dp.Attributes.Value(attribute.Key("outcome"))
				got[[2]string{ev.AsString(), out.AsString()}] = dp.Value
			}
		}
	}
	want := map[[2]string]int64{{"test", "sent"}: 2, {"run_late", "failed"}: 1}
	if len(got) != len(want) {
		t.Fatalf("points = %v, want %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("ajs_notifications%v = %d, want %d", k, got[k], v)
		}
	}
}

// A nil *Metrics records nothing and does not panic.
func TestNilMetricsCount(_ *testing.T) {
	var m *Metrics
	m.Count(context.Background(), TestEvent, OutcomeSent)
}
