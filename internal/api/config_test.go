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

func TestConfigSSOAndFGA(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example.test/ajs")
	validKey := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{9}, 32))

	t.Run("complete google sso config", func(t *testing.T) {
		t.Setenv("AJS_SECRET_KEY", validKey)
		t.Setenv("AJS_UI_URL", "https://ajs.example.test/")
		t.Setenv("AJS_FGA_URL", "http://openfga:8080/")
		t.Setenv("AJS_OIDC_GOOGLE_CLIENT_ID", "cid")
		t.Setenv("AJS_OIDC_GOOGLE_CLIENT_SECRET", "csec")
		t.Setenv("AJS_OIDC_GOOGLE_ALLOWED_DOMAINS", "Example.Test, sub.example.test ")
		t.Setenv("AJS_SSO_ADMIN_EMAILS", "Admin@Example.Test")
		cfg, err := api.ConfigFromEnv()
		if err != nil {
			t.Fatalf("ConfigFromEnv: %v", err)
		}
		if cfg.FGAURL != "http://openfga:8080" || len(cfg.GoogleAllowedDomains) != 2 || cfg.GoogleAllowedDomains[0] != "example.test" {
			t.Fatalf("unexpected cfg: %+v", cfg)
		}
		if len(cfg.SSOAdminEmails) != 1 || cfg.SSOAdminEmails[0] != "admin@example.test" {
			t.Fatalf("admin emails = %v", cfg.SSOAdminEmails)
		}
	})

	t.Run("partial google sso rejected", func(t *testing.T) {
		t.Setenv("AJS_OIDC_GOOGLE_CLIENT_ID", "cid")
		t.Setenv("AJS_OIDC_GOOGLE_CLIENT_SECRET", "")
		if _, err := api.ConfigFromEnv(); err == nil {
			t.Fatal("expected error when secret missing")
		}
	})

	t.Run("missing allowed domains rejected", func(t *testing.T) {
		t.Setenv("AJS_SECRET_KEY", validKey)
		t.Setenv("AJS_UI_URL", "https://ajs.example.test")
		t.Setenv("AJS_FGA_URL", "http://openfga:8080")
		t.Setenv("AJS_OIDC_GOOGLE_CLIENT_ID", "cid")
		t.Setenv("AJS_OIDC_GOOGLE_CLIENT_SECRET", "csec")
		t.Setenv("AJS_OIDC_GOOGLE_ALLOWED_DOMAINS", "")
		if _, err := api.ConfigFromEnv(); err == nil || !strings.Contains(err.Error(), "AJS_OIDC_GOOGLE_ALLOWED_DOMAINS") {
			t.Fatalf("err = %v, want AJS_OIDC_GOOGLE_ALLOWED_DOMAINS error", err)
		}
	})

	t.Run("session max age shorter than ttl rejected", func(t *testing.T) {
		t.Setenv("AJS_SESSION_TTL", "12h")
		t.Setenv("AJS_SESSION_MAX_AGE", "4h")
		if _, err := api.ConfigFromEnv(); err == nil {
			t.Fatal("expected error when max age < ttl")
		}
	})
}
