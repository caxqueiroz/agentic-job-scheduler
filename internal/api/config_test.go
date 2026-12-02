package api_test

import (
	"bytes"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/caxqueiroz/agentic-job-scheduler/internal/api"
)

func TestConfigSecretKey(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example.test/ajs")

	t.Run("unset is nil", func(t *testing.T) {
		t.Setenv("AJS_SECRET_KEY", "")
		cfg, err := api.ConfigFromEnv()
		if err != nil {
			t.Fatal(err)
		}
		if cfg.SecretKey != nil {
			t.Fatal("SecretKey is set without AJS_SECRET_KEY")
		}
	})
	t.Run("valid", func(t *testing.T) {
		t.Setenv("AJS_SECRET_KEY", base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{3}, 32)))
		cfg, err := api.ConfigFromEnv()
		if err != nil {
			t.Fatal(err)
		}
		if cfg.SecretKey == nil {
			t.Fatal("SecretKey is nil")
		}
	})
	t.Run("invalid never echoes the value", func(t *testing.T) {
		const bad = "short-key-value"
		t.Setenv("AJS_SECRET_KEY", bad)
		_, err := api.ConfigFromEnv()
		if err == nil || !strings.Contains(err.Error(), "invalid AJS_SECRET_KEY") {
			t.Fatalf("err = %v, want invalid AJS_SECRET_KEY", err)
		}
		if strings.Contains(err.Error(), bad) {
			t.Fatalf("error %q echoes the key", err)
		}
	})
}

func TestConfigURLs(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example.test/ajs")
	tests := []struct {
		name, key, val, want, wantErr string
	}{
		{"ui unset", "AJS_UI_URL", "", "", ""},
		{"ui trims slash", "AJS_UI_URL", "https://ajs.example.test/", "https://ajs.example.test", ""},
		{"ui ftp", "AJS_UI_URL", "ftp://x", "", "invalid AJS_UI_URL"},
		{"ui relative", "AJS_UI_URL", "ajs.example.test", "", "invalid AJS_UI_URL"},
		{"slack override unset", "AJS_SLACK_URL_OVERRIDE", "", "", ""},
		{"slack override ok", "AJS_SLACK_URL_OVERRIDE", "http://127.0.0.1:8080", "http://127.0.0.1:8080", ""},
		{"slack override bad", "AJS_SLACK_URL_OVERRIDE", "ftp://x", "", "invalid AJS_SLACK_URL_OVERRIDE"},
		{"slack override no host", "AJS_SLACK_URL_OVERRIDE", "http://", "", "invalid AJS_SLACK_URL_OVERRIDE"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("AJS_UI_URL", "")
			t.Setenv("AJS_SLACK_URL_OVERRIDE", "")
			t.Setenv(tt.key, tt.val)
			cfg, err := api.ConfigFromEnv()
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			got := cfg.UIURL
			if tt.key == "AJS_SLACK_URL_OVERRIDE" {
				got = cfg.SlackURLOverride
			}
			if got != tt.want {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestConfigFailureClassifierInterval(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example.test/ajs")
	tests := []struct {
		name, val, wantErr string
		want               time.Duration
	}{
		{"unset", "", "", 30 * time.Second},
		{"set", "2s", "", 2 * time.Second},
		{"zero", "0s", "invalid AJS_FAILURE_CLASSIFIER_INTERVAL", 0},
		{"garbage", "often", "invalid AJS_FAILURE_CLASSIFIER_INTERVAL", 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("AJS_FAILURE_CLASSIFIER_INTERVAL", tt.val)
			cfg, err := api.ConfigFromEnv()
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if cfg.FailureClassifierInterval != tt.want {
				t.Fatalf("interval = %v, want %v", cfg.FailureClassifierInterval, tt.want)
			}
		})
	}
}
