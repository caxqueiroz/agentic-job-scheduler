package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/google/uuid"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1/ajsv1connect"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/api"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/auth"
)

type webhookReply struct {
	status int
	code   string // Connect error code, empty on success
	msg    string
	runID  string
}

// post calls a webhook URL path the way an outside sender does.
func (h *harness) post(path, secret, contentType string, body []byte, headers ...string) webhookReply {
	h.t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, h.srv.URL+path, bytes.NewReader(body))
	if err != nil {
		h.t.Fatal(err)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if secret != "" {
		req.Header.Set(api.HeaderWebhookSecret, secret)
	}
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	resp, err := h.srv.Client().Do(req)
	if err != nil {
		h.t.Fatalf("post: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		h.t.Fatal(err)
	}
	var out struct {
		Code    string `json:"code"`
		Message string `json:"message"`
		RunID   string `json:"runId"`
	}
	_ = json.Unmarshal(data, &out)
	return webhookReply{status: resp.StatusCode, code: out.Code, msg: out.Message, runID: out.RunID}
}

func (h *harness) runCount() int {
	h.t.Helper()
	var n int
	if err := h.pool.QueryRow(context.Background(), "SELECT count(*) FROM runs").Scan(&n); err != nil {
		h.t.Fatal(err)
	}
	return n
}

type webhookEnv struct {
	h      *harness
	admin  clients
	path   string
	secret string
	id     string
}

// newWebhookEnv deploys job "digest" in team-a (inputs need a string
// "topic") and gives it a webhook.
func newWebhookEnv(t *testing.T) *webhookEnv {
	t.Helper()
	h := newHarness(t)
	admin := h.clients(h.token("team-a", auth.ScopeAdmin))
	h.deploy(admin, "digest")
	resp, err := admin.webhooks.CreateWebhook(context.Background(), connect.NewRequest(&ajsv1.CreateWebhookRequest{JobName: "digest"}))
	if err != nil {
		t.Fatalf("CreateWebhook: %v", err)
	}
	w := resp.Msg.GetWebhook()
	if want := "/webhooks/v1/team-a/" + w.GetId(); w.GetPath() != want || w.GetJobName() != "digest" {
		t.Fatalf("webhook = %v, want path %s", w, want)
	}
	if !strings.HasPrefix(resp.Msg.GetSecret(), "ajsw_") {
		t.Fatalf("secret has no prefix")
	}
	return &webhookEnv{h: h, admin: admin, path: w.GetPath(), secret: resp.Msg.GetSecret(), id: w.GetId()}
}

func TestWebhookStartsRun(t *testing.T) {
	e := newWebhookEnv(t)
	ctx := context.Background()
	r := e.h.post(e.path, e.secret, "application/json", []byte(`{"topic":"weather","limit":3}`))
	if r.status != http.StatusOK || r.runID == "" {
		t.Fatalf("reply = %+v", r)
	}
	run, err := e.admin.runs.GetRun(ctx, connect.NewRequest(&ajsv1.GetRunRequest{RunId: r.runID}))
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	got := run.Msg.GetRun()
	if got.GetTrigger() != ajsv1.RunTrigger_RUN_TRIGGER_WEBHOOK || got.GetJobName() != "digest" ||
		got.GetInputs().AsMap()["topic"] != "weather" || got.GetInputs().AsMap()["limit"] != float64(3) {
		t.Fatalf("run = %v", got)
	}
	if got.GetStatus() != ajsv1.RunStatus_RUN_STATUS_RUNNING {
		t.Fatalf("status = %v", got.GetStatus())
	}

	// The Deliver RPC itself, with the namespace and ID in headers, works too.
	ingest := ajsv1connect.NewWebhookIngestServiceClient(e.h.srv.Client(), e.h.srv.URL, connect.WithProtoJSON())
	req := connect.NewRequest(mustStruct(t, map[string]any{"topic": "tides"}))
	req.Header().Set(api.HeaderWebhookNamespace, "team-a")
	req.Header().Set(api.HeaderWebhookID, e.id)
	req.Header().Set(api.HeaderWebhookSecret, e.secret)
	if resp, err := ingest.Deliver(ctx, req); err != nil || resp.Msg.GetRunId() == "" {
		t.Fatalf("Deliver: %v", err)
	}

	// The secret is shown once; Get never returns it. Last use is recorded.
	w, err := e.admin.webhooks.GetWebhook(ctx, connect.NewRequest(&ajsv1.GetWebhookRequest{JobName: "digest"}))
	if err != nil || w.Msg.GetWebhook().GetPath() != e.path || w.Msg.GetWebhook().GetLastUsedAt() == nil {
		t.Fatalf("GetWebhook: %v, %v", w, err)
	}
	if strings.Contains(e.h.logs.String(), e.secret) || strings.Contains(e.h.logs.String(), "weather") {
		t.Fatal("logs contain the webhook secret or the request body")
	}
}

func TestWebhookBadSecretIsRefused(t *testing.T) {
	e := newWebhookEnv(t)
	h := e.h
	other := h.clients(h.token("team-b", auth.ScopeAdmin))
	h.deploy(other, "digest")
	otherHook, err := other.webhooks.CreateWebhook(context.Background(), connect.NewRequest(&ajsv1.CreateWebhookRequest{JobName: "digest"}))
	if err != nil {
		t.Fatal(err)
	}
	body := []byte(`{"topic":"weather"}`)
	before := h.runCount()

	tests := []struct {
		name    string
		path    string
		secret  string
		headers []string
	}{
		{"missing secret", e.path, "", nil},
		{"wrong secret", e.path, "ajsw_" + strings.Repeat("A", 43), nil},
		{"secret of another webhook", e.path, otherHook.Msg.GetSecret(), nil},
		{"unknown webhook", "/webhooks/v1/team-a/" + uuid.NewString(), e.secret, nil},
		{"malformed webhook id", "/webhooks/v1/team-a/not-a-uuid", e.secret, nil},
		{"unknown namespace", "/webhooks/v1/team-z/" + e.id, e.secret, nil},
		{"another namespace in the path", "/webhooks/v1/team-b/" + e.id, e.secret, nil},
		{"path wins over client headers", "/webhooks/v1/team-b/" + e.id, e.secret,
			[]string{api.HeaderWebhookNamespace, "team-a", api.HeaderWebhookID, e.id}},
		{"no namespace on the RPC", ajsv1connect.WebhookIngestServiceDeliverProcedure, e.secret,
			[]string{api.HeaderWebhookID, e.id}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := h.post(tt.path, tt.secret, "application/json", body, tt.headers...)
			if r.status != http.StatusUnauthorized || r.code != "unauthenticated" {
				t.Fatalf("reply = %+v, want 401 unauthenticated", r)
			}
			if r.msg != "unknown webhook or wrong secret" {
				t.Fatalf("message %q tells the caller more than it should", r.msg)
			}
		})
	}
	// The secret is checked before the body is read.
	if r := h.post(e.path, "wrong", "application/json", []byte("{not json")); r.status != http.StatusUnauthorized {
		t.Fatalf("bad secret with a bad body: %+v, want 401", r)
	}
	if h.runCount() != before {
		t.Fatal("a refused webhook call recorded a run")
	}

	// Rotating revokes the old secret; deleting revokes the webhook.
	rot, err := e.admin.webhooks.CreateWebhook(context.Background(), connect.NewRequest(&ajsv1.CreateWebhookRequest{JobName: "digest"}))
	if err != nil {
		t.Fatal(err)
	}
	if r := h.post(e.path, e.secret, "application/json", body); r.status != http.StatusUnauthorized {
		t.Fatalf("revoked webhook: %+v", r)
	}
	newPath := rot.Msg.GetWebhook().GetPath()
	if r := h.post(newPath, rot.Msg.GetSecret(), "application/json", body); r.status != http.StatusOK {
		t.Fatalf("rotated webhook: %+v", r)
	}
	if _, err := e.admin.webhooks.DeleteWebhook(context.Background(), connect.NewRequest(&ajsv1.DeleteWebhookRequest{JobName: "digest"})); err != nil {
		t.Fatal(err)
	}
	if r := h.post(newPath, rot.Msg.GetSecret(), "application/json", body); r.status != http.StatusUnauthorized {
		t.Fatalf("deleted webhook: %+v", r)
	}
	_, err = e.admin.webhooks.GetWebhook(context.Background(), connect.NewRequest(&ajsv1.GetWebhookRequest{JobName: "digest"}))
	wantCode(t, err, connect.CodeNotFound)
	_, err = e.admin.webhooks.DeleteWebhook(context.Background(), connect.NewRequest(&ajsv1.DeleteWebhookRequest{JobName: "digest"}))
	wantCode(t, err, connect.CodeNotFound)
}

// A token of another namespace cannot see or change a namespace's webhook.
func TestWebhookAdminIsNamespaced(t *testing.T) {
	e := newWebhookEnv(t)
	ctx := context.Background()
	other := e.h.clients(e.h.token("team-b", auth.ScopeAdmin))
	_, err := other.webhooks.GetWebhook(ctx, connect.NewRequest(&ajsv1.GetWebhookRequest{JobName: "digest"}))
	wantCode(t, err, connect.CodeNotFound)
	_, err = other.webhooks.DeleteWebhook(ctx, connect.NewRequest(&ajsv1.DeleteWebhookRequest{JobName: "digest"}))
	wantCode(t, err, connect.CodeNotFound)
	if r := e.h.post(e.path, e.secret, "application/json", []byte(`{"topic":"x"}`)); r.status != http.StatusOK {
		t.Fatalf("webhook after another namespace's calls: %+v", r)
	}
}

func TestWebhookInputValidation(t *testing.T) {
	e := newWebhookEnv(t)
	h := e.h
	before := h.runCount()
	tests := []struct {
		name        string
		contentType string
		body        []byte
		status      int
		code        string
		msg         string
	}{
		{"not json", "application/json", []byte(`{"topic":`), http.StatusBadRequest, "invalid_argument", ""},
		{"not an object", "application/json", []byte(`["weather"]`), http.StatusBadRequest, "invalid_argument", ""},
		{"missing required input", "application/json", []byte(`{"limit":3}`), http.StatusBadRequest, "invalid_argument", "topic"},
		{"wrong type", "application/json", []byte(`{"topic":"x","limit":"three"}`), http.StatusBadRequest, "invalid_argument", "limit"},
		{"too large", "application/json", []byte(`{"topic":"` + strings.Repeat("x", 1<<20) + `"}`), http.StatusTooManyRequests, "resource_exhausted", ""},
		{"not json content", "text/plain", []byte(`{"topic":"x"}`), http.StatusUnsupportedMediaType, "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := h.post(e.path, e.secret, tt.contentType, tt.body)
			if r.status != tt.status || r.code != tt.code {
				t.Fatalf("reply = %+v, want %d %s", r, tt.status, tt.code)
			}
			if !strings.Contains(r.msg, tt.msg) {
				t.Fatalf("message %q does not mention %q", r.msg, tt.msg)
			}
		})
	}
	if h.runCount() != before {
		t.Fatal("an invalid webhook call recorded a run")
	}
}
