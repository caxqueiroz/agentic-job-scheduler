package notify

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const testHook = "https://hooks.slack.com/services/T0000/B0000/XXXX"

func TestCheckSlackURL(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		wantErr bool
	}{
		{"valid", testHook, false},
		{"http", "http://hooks.slack.com/services/T0000/x", true},
		{"lookalike host", "https://hooks.slack.com.evil.test/services/T0000/x", true},
		{"userinfo", "https://user@hooks.slack.com/services/T0000/x", true},
		{"port", "https://hooks.slack.com:8443/services/T0000/x", true},
		{"other path", "https://hooks.slack.com/other/T0000", true},
		{"not a url", "not a url", true},
		{"empty", "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			host, err := CheckSlackURL(tt.raw)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if err != nil {
				if strings.Contains(err.Error(), "T0000") {
					t.Errorf("error leaks URL: %v", err)
				}
				return
			}
			if host != "hooks.slack.com" {
				t.Errorf("host = %q", host)
			}
		})
	}
}

func TestPostSendsTextToOverride(t *testing.T) {
	var path, ctype, text string
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		path, ctype = r.URL.Path, r.Header.Get("Content-Type")
		b, _ := io.ReadAll(r.Body)
		var body map[string]string
		_ = json.Unmarshal(b, &body)
		text = body["text"]
	}))
	defer srv.Close()

	status, err := Slack{Override: srv.URL}.Post(context.Background(), testHook, "hello")
	if err != nil || status != http.StatusOK {
		t.Fatalf("Post = %d, %v", status, err)
	}
	if path != "/services/T0000/B0000/XXXX" {
		t.Errorf("path = %q", path)
	}
	if !strings.HasPrefix(ctype, "application/json") {
		t.Errorf("content type = %q", ctype)
	}
	if text != "hello" {
		t.Errorf("text = %q", text)
	}
}

func TestPostNon2xxReturnsStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()
	status, err := Slack{Override: srv.URL}.Post(context.Background(), testHook, "x")
	if err != nil || status != http.StatusNotFound {
		t.Fatalf("Post = %d, %v", status, err)
	}
}

func TestPostErrorOmitsURL(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()

	status, err := Slack{Override: url}.Post(context.Background(), testHook, "x")
	if err == nil || status != 0 {
		t.Fatalf("Post = %d, %v; want status 0 and an error", status, err)
	}
	for _, leak := range []string{"XXXX", "T0000", url, "/services"} {
		if strings.Contains(err.Error(), leak) {
			t.Errorf("error %q contains %q", err, leak)
		}
	}
}

func TestPermanent(t *testing.T) {
	tests := map[int]bool{200: false, 400: true, 401: false, 403: true, 404: true, 410: true, 429: false, 500: false, 0: false}
	for status, want := range tests {
		if got := Permanent(status); got != want {
			t.Errorf("Permanent(%d) = %v, want %v", status, got, want)
		}
	}
}
