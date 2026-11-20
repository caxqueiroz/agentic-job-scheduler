package logging

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"testing"
)

func TestParseLevel(t *testing.T) {
	tests := []struct {
		name    string
		in      string
		want    slog.Level
		wantErr bool
	}{
		{name: "empty defaults to info", in: "", want: slog.LevelInfo},
		{name: "info", in: "info", want: slog.LevelInfo},
		{name: "debug upper case", in: "DEBUG", want: slog.LevelDebug},
		{name: "warn", in: "warn", want: slog.LevelWarn},
		{name: "warning alias", in: "warning", want: slog.LevelWarn},
		{name: "error with spaces", in: " error ", want: slog.LevelError},
		{name: "unknown", in: "loud", want: slog.LevelInfo, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseLevel(tt.in)
			if (err != nil) != tt.wantErr {
				t.Fatalf("ParseLevel(%q) error = %v, wantErr %v", tt.in, err, tt.wantErr)
			}
			if got != tt.want {
				t.Fatalf("ParseLevel(%q) = %v, want %v", tt.in, got, tt.want)
			}
		})
	}
}

func TestNewWritesJSONWithService(t *testing.T) {
	var buf bytes.Buffer
	logger := New(&buf, "api", slog.LevelInfo)
	logger.Debug("hidden")
	logger.Info("starting", "port", "8080")

	var rec map[string]string
	if err := json.Unmarshal(buf.Bytes(), &rec); err != nil {
		t.Fatalf("log line is not one JSON object: %v: %q", err, buf.String())
	}
	if rec["service"] != "api" || rec["msg"] != "starting" || rec["port"] != "8080" {
		t.Fatalf("unexpected record: %v", rec)
	}
}
