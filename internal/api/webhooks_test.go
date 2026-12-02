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
	// eventID and deliveredTo are set by event webhooks.
	eventID     string
	deliveredTo []string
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

		EventID     string   `json:"eventId"`
		DeliveredTo []string `json:"deliveredTo"`
	}
	_ = json.Unmarshal(data, &out)
	return webhookReply{status: resp.StatusCode, code: out.Code, msg: out.Message, runID: out.RunID, eventID: out.EventID, deliveredTo: out.DeliveredTo}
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

// createEventWebhook gives job "digest" a webhook for an event name.
func (e *webhookEnv) createEventWebhook(t *testing.T, event string) (path, secret string) {
	t.Helper()
	resp, err := e.admin.webhooks.CreateEventWebhook(context.Background(), connect.NewRequest(&ajsv1.CreateEventWebhookRequest{JobName: "digest", EventName: event}))
	if err != nil {
		t.Fatalf("CreateEventWebhook: %v", err)
	}
	w := resp.Msg.GetWebhook()
	if want := "/webhooks/v1/team-a/events/" + w.GetId(); w.GetPath() != want || w.GetEventName() != event || w.GetJobName() != "digest" {
		t.Fatalf("event webhook = %v, want path %s", w, want)
	}
	return w.GetPath(), resp.Msg.GetSecret()
}

func (e *webhookEnv) eventCount(t *testing.T) int {
	t.Helper()
	var n int
	if err := e.h.pool.QueryRow(context.Background(), "SELECT count(*) FROM job_events").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func (e *webhookEnv) storedBody(t *testing.T, eventID string) (body, source string) {
	t.Helper()
	if err := e.h.pool.QueryRow(context.Background(), "SELECT body::text, source FROM job_events WHERE id = $1", eventID).Scan(&body, &source); err != nil {
		t.Fatal(err)
	}
	return body, source
}

func TestEventWebhookDeliversEvent(t *testing.T) {
	e := newWebhookEnv(t)
	path, secret := e.createEventWebhook(t, "month_end_close")
	run := e.h.start(e.admin, "digest", map[string]any{"topic": "x"})
	e.h.eventWaitRow(run.GetId(), "close", "month_end_close", "waiting")

	r := e.h.post(path, secret, "application/json", []byte(`{"period": "2026-11", "note": "SYNTH-EVENT-BODY"}`))
	if r.status != http.StatusOK || r.eventID == "" || len(r.deliveredTo) != 1 || r.deliveredTo[0] != run.GetId() {
		t.Fatalf("reply = %+v, want 200 delivered to %s", r, run.GetId())
	}
	body, source := e.storedBody(t, r.eventID)
	if source != "webhook" {
		t.Fatalf("source = %q, want webhook", source)
	}
	var got map[string]string
	if err := json.Unmarshal([]byte(body), &got); err != nil || got["period"] != "2026-11" || got["note"] != "SYNTH-EVENT-BODY" || len(got) != 2 {
		t.Fatalf("stored body %q, err %v", body, err)
	}
	if sent := e.h.launcher.sentEvents(); len(sent) != 1 || sent[0].Signal.EventID != r.eventID {
		t.Fatalf("signals = %+v", sent)
	}

	// The Deliver RPC with headers works too; use is recorded; nothing leaks to logs.
	w, err := e.admin.webhooks.GetEventWebhook(context.Background(), connect.NewRequest(&ajsv1.GetEventWebhookRequest{JobName: "digest", EventName: "month_end_close"}))
	if err != nil || w.Msg.GetWebhook().GetPath() != path || w.Msg.GetWebhook().GetLastUsedAt() == nil {
		t.Fatalf("GetEventWebhook: %v, %v", w, err)
	}
	if strings.Contains(e.h.logs.String(), secret) || strings.Contains(e.h.logs.String(), "SYNTH-EVENT-BODY") {
		t.Fatal("logs contain the webhook secret or the event body")
	}
}

func TestEventWebhookEmptyBody(t *testing.T) {
	e := newWebhookEnv(t)
	path, secret := e.createEventWebhook(t, "ping")
	r := e.h.post(path, secret, "application/json", nil)
	if r.status != http.StatusOK || r.eventID == "" {
		t.Fatalf("reply = %+v", r)
	}
	if body, _ := e.storedBody(t, r.eventID); body != "null" {
		t.Fatalf("stored body %q, want null", body)
	}
}

func TestEventWebhookEmptyBodyWithoutContentType(t *testing.T) {
	e := newWebhookEnv(t)
	path, secret := e.createEventWebhook(t, "ping")
	r := e.h.post(path, secret, "", nil)
	if r.status != http.StatusOK || r.eventID == "" {
		t.Fatalf("no content type: %+v", r)
	}
	if body, _ := e.storedBody(t, r.eventID); body != "null" {
		t.Fatalf("stored body %q, want null", body)
	}

	// A chunked body that reads empty (ContentLength -1) is the same.
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, e.h.srv.URL+path, io.NopCloser(strings.NewReader("")))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set(api.HeaderWebhookSecret, secret)
	resp, err := e.h.srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("chunked empty body: %d %s", resp.StatusCode, data)
	}

	// A chunked body with content is passed through unchanged.
	req, err = http.NewRequestWithContext(context.Background(), http.MethodPost, e.h.srv.URL+path, io.NopCloser(strings.NewReader(`{"n":1}`)))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set(api.HeaderWebhookSecret, secret)
	req.Header.Set("Content-Type", "application/json")
	resp, err = e.h.srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	data, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("chunked body: %d %s", resp.StatusCode, data)
	}
}

func TestEventWebhookBodyIsNotHTMLEscaped(t *testing.T) {
	e := newWebhookEnv(t)
	path, secret := e.createEventWebhook(t, "ping")
	// 20000 '<' are 20 KB compact but 120 KB once escaped as \u003c.
	r := e.h.post(path, secret, "application/json", []byte(`"`+strings.Repeat("<", 20000)+`"`))
	if r.status != http.StatusOK || r.eventID == "" {
		t.Fatalf("reply = %+v, want 200", r)
	}
}

func TestEventWebhookBadSecretIsRefused(t *testing.T) {
	e := newWebhookEnv(t)
	h := e.h
	path, secret := e.createEventWebhook(t, "ping")
	other := h.clients(h.token("team-b", auth.ScopeAdmin))
	h.deploy(other, "digest")
	otherHook, err := other.webhooks.CreateEventWebhook(context.Background(), connect.NewRequest(&ajsv1.CreateEventWebhookRequest{JobName: "digest", EventName: "ping"}))
	if err != nil {
		t.Fatal(err)
	}
	id := path[strings.LastIndex(path, "/")+1:]
	body := []byte(`{"n":1}`)

	tests := []struct {
		name    string
		path    string
		secret  string
		headers []string
	}{
		{"missing secret", path, "", nil},
		{"wrong secret", path, "ajsw_" + strings.Repeat("A", 43), nil},
		{"secret of another webhook", path, otherHook.Msg.GetSecret(), nil},
		{"unknown webhook", "/webhooks/v1/team-a/events/" + uuid.NewString(), secret, nil},
		{"malformed webhook id", "/webhooks/v1/team-a/events/not-a-uuid", secret, nil},
		{"unknown namespace", "/webhooks/v1/team-z/events/" + id, secret, nil},
		{"another namespace in the path", "/webhooks/v1/team-b/events/" + id, secret, nil},
		{"path wins over client headers", "/webhooks/v1/team-b/events/" + id, secret,
			[]string{api.HeaderWebhookNamespace, "team-a", api.HeaderWebhookID, id}},
		{"no namespace on the RPC", ajsv1connect.WebhookIngestServiceDeliverEventProcedure, secret,
			[]string{api.HeaderWebhookID, id}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := h.post(tt.path, tt.secret, "application/json", body, tt.headers...)
			if r.status != http.StatusUnauthorized || r.code != "unauthenticated" || r.msg != "unknown webhook or wrong secret" {
				t.Fatalf("reply = %+v, want 401 unauthenticated with the one message", r)
			}
		})
	}
	if r := h.post(path, "wrong", "application/json", []byte("{not json")); r.status != http.StatusUnauthorized {
		t.Fatalf("bad secret with a bad body: %+v, want 401", r)
	}
	if e.eventCount(t) != 0 {
		t.Fatal("a refused webhook call stored an event")
	}

	// Rotating revokes the old secret; deleting revokes the webhook.
	newPath, newSecret := e.createEventWebhook(t, "ping")
	if r := h.post(path, secret, "application/json", body); r.status != http.StatusUnauthorized {
		t.Fatalf("revoked webhook: %+v", r)
	}
	if r := h.post(newPath, newSecret, "application/json", body); r.status != http.StatusOK {
		t.Fatalf("rotated webhook: %+v", r)
	}
	del := connect.NewRequest(&ajsv1.DeleteEventWebhookRequest{JobName: "digest", EventName: "ping"})
	if _, err := e.admin.webhooks.DeleteEventWebhook(context.Background(), del); err != nil {
		t.Fatal(err)
	}
	if r := h.post(newPath, newSecret, "application/json", body); r.status != http.StatusUnauthorized {
		t.Fatalf("deleted webhook: %+v", r)
	}
	_, err = e.admin.webhooks.GetEventWebhook(context.Background(), connect.NewRequest(&ajsv1.GetEventWebhookRequest{JobName: "digest", EventName: "ping"}))
	wantCode(t, err, connect.CodeNotFound)
	_, err = e.admin.webhooks.DeleteEventWebhook(context.Background(), connect.NewRequest(&ajsv1.DeleteEventWebhookRequest{JobName: "digest", EventName: "ping"}))
	wantCode(t, err, connect.CodeNotFound)
}

// A run webhook's ID is refused on the events path and the other way round.
func TestWebhookKindMismatch(t *testing.T) {
	e := newWebhookEnv(t)
	evPath, evSecret := e.createEventWebhook(t, "ping")
	evID := evPath[strings.LastIndex(evPath, "/")+1:]
	before := e.h.runCount()
	tests := []struct {
		name         string
		path, secret string
		body         string
	}{
		{"event webhook on the run path", "/webhooks/v1/team-a/" + evID, evSecret, `{"topic":"x"}`},
		{"run webhook on the events path", "/webhooks/v1/team-a/events/" + e.id, e.secret, `{"n":1}`},
		{"event webhook on the Deliver RPC", ajsv1connect.WebhookIngestServiceDeliverProcedure, evSecret, `{"topic":"x"}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var hdr []string
			if strings.HasPrefix(tt.path, "/ajs.v1.") {
				hdr = []string{api.HeaderWebhookNamespace, "team-a", api.HeaderWebhookID, evID}
			}
			r := e.h.post(tt.path, tt.secret, "application/json", []byte(tt.body), hdr...)
			if r.status != http.StatusUnauthorized || r.msg != "unknown webhook or wrong secret" {
				t.Fatalf("reply = %+v, want 401 unknown webhook or wrong secret", r)
			}
		})
	}
	if e.h.runCount() != before || e.eventCount(t) != 0 {
		t.Fatal("a mismatched webhook call started a run or stored an event")
	}
	// Both kinds still work on their own paths.
	if r := e.h.post(e.path, e.secret, "application/json", []byte(`{"topic":"x"}`)); r.status != http.StatusOK {
		t.Fatalf("run webhook: %+v", r)
	}
	if r := e.h.post(evPath, evSecret, "application/json", []byte(`{}`)); r.status != http.StatusOK {
		t.Fatalf("event webhook: %+v", r)
	}
}

func TestEventWebhookPerEventName(t *testing.T) {
	e := newWebhookEnv(t)
	aPath, aSecret := e.createEventWebhook(t, "alpha")
	bPath, bSecret := e.createEventWebhook(t, "beta")
	if aPath == bPath || aSecret == bSecret {
		t.Fatal("two event names share a webhook")
	}
	// Each secret works for its own webhook only.
	if r := e.h.post(aPath, bSecret, "application/json", []byte(`1`)); r.status != http.StatusUnauthorized {
		t.Fatalf("beta secret on alpha: %+v", r)
	}
	// Rotating alpha leaves beta, and the run webhook, working.
	_, _ = e.createEventWebhook(t, "alpha")
	if r := e.h.post(aPath, aSecret, "application/json", []byte(`1`)); r.status != http.StatusUnauthorized {
		t.Fatalf("rotated alpha: %+v", r)
	}
	if r := e.h.post(bPath, bSecret, "application/json", []byte(`2`)); r.status != http.StatusOK {
		t.Fatalf("beta after rotating alpha: %+v", r)
	}
	if r := e.h.post(e.path, e.secret, "application/json", []byte(`{"topic":"x"}`)); r.status != http.StatusOK {
		t.Fatalf("run webhook after rotating alpha: %+v", r)
	}
	// The event name comes from the webhook, not the caller.
	var name string
	if err := e.h.pool.QueryRow(context.Background(), "SELECT name FROM job_events ORDER BY received_at LIMIT 1").Scan(&name); err != nil || name != "beta" {
		t.Fatalf("stored event name %q, %v", name, err)
	}
	// An invalid event name is refused at creation.
	_, err := e.admin.webhooks.CreateEventWebhook(context.Background(), connect.NewRequest(&ajsv1.CreateEventWebhookRequest{JobName: "digest", EventName: "Bad-Name"}))
	wantCode(t, err, connect.CodeInvalidArgument)
}

func TestEventWebhookTooLarge(t *testing.T) {
	e := newWebhookEnv(t)
	path, secret := e.createEventWebhook(t, "ping")
	r := e.h.post(path, secret, "application/json", []byte(`"`+strings.Repeat("x", 70<<10)+`"`))
	if r.status != http.StatusBadRequest || r.code != "invalid_argument" || r.msg != "event body is larger than 64 KiB" {
		t.Fatalf("70 KiB: %+v", r)
	}
	r = e.h.post(path, secret, "application/json", []byte(`"`+strings.Repeat("x", 2<<20)+`"`))
	if r.status != http.StatusTooManyRequests || r.code != "resource_exhausted" {
		t.Fatalf("2 MiB: %+v", r)
	}
	if e.eventCount(t) != 0 {
		t.Fatal("an oversized event was stored")
	}
}

func TestEventWebhookAdminIsNamespaced(t *testing.T) {
	e := newWebhookEnv(t)
	ctx := context.Background()
	path, secret := e.createEventWebhook(t, "ping")
	other := e.h.clients(e.h.token("team-b", auth.ScopeAdmin))
	_, err := other.webhooks.GetEventWebhook(ctx, connect.NewRequest(&ajsv1.GetEventWebhookRequest{JobName: "digest", EventName: "ping"}))
	wantCode(t, err, connect.CodeNotFound)
	_, err = other.webhooks.DeleteEventWebhook(ctx, connect.NewRequest(&ajsv1.DeleteEventWebhookRequest{JobName: "digest", EventName: "ping"}))
	wantCode(t, err, connect.CodeNotFound)
	runner := e.h.clients(e.h.token("team-a", auth.ScopeRun))
	_, err = runner.webhooks.CreateEventWebhook(ctx, connect.NewRequest(&ajsv1.CreateEventWebhookRequest{JobName: "digest", EventName: "ping"}))
	wantCode(t, err, connect.CodePermissionDenied)
	if r := e.h.post(path, secret, "application/json", []byte(`{}`)); r.status != http.StatusOK {
		t.Fatalf("webhook after another namespace's calls: %+v", r)
	}
	// Run webhook management does not see event webhooks.
	_, err = e.admin.webhooks.DeleteWebhook(ctx, connect.NewRequest(&ajsv1.DeleteWebhookRequest{JobName: "digest"}))
	if err != nil {
		t.Fatal(err)
	}
	if r := e.h.post(path, secret, "application/json", []byte(`{}`)); r.status != http.StatusOK {
		t.Fatalf("event webhook after deleting the run webhook: %+v", r)
	}
}

func TestEventWebhookNotJSON(t *testing.T) {
	e := newWebhookEnv(t)
	path, secret := e.createEventWebhook(t, "ping")
	r := e.h.post(path, secret, "application/json", []byte(`{"period":`))
	if r.status != http.StatusBadRequest || r.code != "invalid_argument" {
		t.Fatalf("reply = %+v, want 400 invalid_argument", r)
	}
	if e.eventCount(t) != 0 {
		t.Fatal("a non-JSON body stored an event")
	}
}
