package api_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/api"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/auth"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/notify"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/secretbox"
)

// Synthetic webhook URLs; no test reaches Slack (see newAlertsHarness).
const (
	hookURL      = "https://hooks.slack.com/services/T0000/B0000/XXXXXXXX"
	hookSecret   = "XXXXXXXX"
	otherHookURL = "https://hooks.slack.com/services/T0000/B0000/YYYYYYYY"
)

// testBox is a box under a synthetic key.
func testBox(t *testing.T) *secretbox.Box {
	t.Helper()
	box, err := secretbox.ParseKey(base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32)))
	if err != nil {
		t.Fatal(err)
	}
	return box
}

type slackPost struct{ path, text string }

// fakeSlack is a local stand-in for Slack's incoming webhooks.
type fakeSlack struct {
	srv    *httptest.Server
	mu     sync.Mutex
	status int
	posts  []slackPost
}

func newFakeSlack(t *testing.T, status int) *fakeSlack {
	t.Helper()
	f := &fakeSlack{status: status}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var msg struct{ Text string }
		_ = json.Unmarshal(body, &msg)
		f.mu.Lock()
		f.posts = append(f.posts, slackPost{path: r.URL.Path, text: msg.Text})
		status := f.status
		f.mu.Unlock()
		w.WriteHeader(status)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeSlack) received() []slackPost {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]slackPost(nil), f.posts...)
}

// alerts is a harness whose API has a secret key, posts to a fake Slack and
// counts notifications on a manual reader.
type alerts struct {
	*harness
	slack  *fakeSlack
	box    *secretbox.Box
	reader *sdkmetric.ManualReader
}

func newAlertsHarness(t *testing.T, slackStatus int) *alerts {
	t.Helper()
	a := &alerts{slack: newFakeSlack(t, slackStatus), box: testBox(t), reader: sdkmetric.NewManualReader()}
	m, err := notify.NewMetrics(sdkmetric.NewMeterProvider(sdkmetric.WithReader(a.reader)).Meter("test"))
	if err != nil {
		t.Fatal(err)
	}
	a.harness = newHarness(t, func(d *api.Deps) {
		d.SecretKey = a.box
		d.Slack = notify.Slack{Override: a.slack.srv.URL}
		d.NotifyMetrics = m
	})
	return a
}

// count is ajs_notifications_total{event, outcome}.
func (a *alerts) count(t *testing.T, event, outcome string) int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := a.reader.Collect(context.Background(), &rm); err != nil {
		t.Fatal(err)
	}
	want := attribute.NewSet(attribute.String("event", event), attribute.String("outcome", outcome))
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "ajs_notifications" {
				continue
			}
			for _, dp := range m.Data.(metricdata.Sum[int64]).DataPoints {
				if dp.Attributes.Equals(&want) {
					return dp.Value
				}
			}
		}
	}
	return 0
}

func setSlack(c clients, url string, events, jobs []string) (*ajsv1.NotificationSettings, error) {
	resp, err := c.notifications.SetSlackWebhook(context.Background(), connect.NewRequest(&ajsv1.SetSlackWebhookRequest{
		Url: url, Events: events, Jobs: jobs,
	}))
	if err != nil {
		return nil, err
	}
	return resp.Msg.GetSettings(), nil
}

func mustSetSlack(t *testing.T, c clients, url string, events, jobs []string) *ajsv1.NotificationSettings {
	t.Helper()
	s, err := setSlack(c, url, events, jobs)
	if err != nil {
		t.Fatalf("set slack webhook: %v", err)
	}
	return s
}

func getSettings(t *testing.T, c clients) *ajsv1.GetNotificationSettingsResponse {
	t.Helper()
	resp, err := c.notifications.GetNotificationSettings(context.Background(), connect.NewRequest(&ajsv1.GetNotificationSettingsRequest{}))
	if err != nil {
		t.Fatalf("get notification settings: %v", err)
	}
	return resp.Msg
}

func sendTest(c clients) (*ajsv1.SendTestNotificationResponse, error) {
	resp, err := c.notifications.SendTestNotification(context.Background(), connect.NewRequest(&ajsv1.SendTestNotificationRequest{}))
	if err != nil {
		return nil, err
	}
	return resp.Msg, nil
}

func wantNoURL(t *testing.T, what, s string) {
	t.Helper()
	if strings.Contains(s, "/services/") || strings.Contains(s, hookSecret) {
		t.Fatalf("%s holds the webhook URL: %s", what, s)
	}
}

var allEvents = []string{"run_late", "run_failed", "calendar_coverage_ending"}

func TestSetSlackWebhookNeedsSecretKey(t *testing.T) {
	h := newHarness(t)
	admin := h.clients(h.token("team-a", auth.ScopeAdmin))

	_, err := setSlack(admin, hookURL, nil, nil)
	wantCode(t, err, connect.CodeFailedPrecondition)
	if !strings.Contains(err.Error(), "alerts need AJS_SECRET_KEY on the API") {
		t.Fatalf("err = %v", err)
	}
	_, err = sendTest(admin)
	wantCode(t, err, connect.CodeFailedPrecondition)
	if !strings.Contains(err.Error(), "AJS_SECRET_KEY") {
		t.Fatalf("err = %v", err)
	}
	if got := getSettings(t, admin).GetSettings(); got.GetSlackSet() {
		t.Fatalf("settings = %v, want none", got)
	}
}

func TestSetSlackWebhookRejectsBadURL(t *testing.T) {
	a := newAlertsHarness(t, http.StatusOK)
	admin := a.clients(a.token("team-a", auth.ScopeAdmin))
	for _, url := range []string{
		"",
		"http://hooks.slack.com/services/T0000/B0000/" + hookSecret,
		"https://hooks.slack.com.evil.test/services/T0000/B0000/" + hookSecret,
		"https://user@hooks.slack.com/services/T0000/B0000/" + hookSecret,
		"https://hooks.slack.com:8443/services/T0000/B0000/" + hookSecret,
		"https://hooks.slack.com/other/" + hookSecret,
		"not a url " + hookSecret,
	} {
		t.Run(url, func(t *testing.T) {
			_, err := setSlack(admin, url, nil, nil)
			wantCode(t, err, connect.CodeInvalidArgument)
			if !strings.Contains(err.Error(), "slack webhook URL must be https://hooks.slack.com/services/") {
				t.Fatalf("err = %v", err)
			}
			if strings.Contains(err.Error(), hookSecret) {
				t.Fatalf("err echoes the URL: %v", err)
			}
		})
	}
	if got := getSettings(t, admin).GetSettings(); got.GetSlackSet() {
		t.Fatalf("settings = %v, want none", got)
	}
	wantNoURL(t, "logs", a.logs.String())
}

func TestSetSlackWebhookStoresSealedURL(t *testing.T) {
	a := newAlertsHarness(t, http.StatusOK)
	ctx := context.Background()
	admin := a.clients(a.token("team-a", auth.ScopeAdmin))
	a.token("team-b", auth.ScopeAdmin)
	mustSetSlack(t, admin, hookURL, nil, nil)

	nsA, nsB := uuid.MustParse(a.namespaceID("team-a")), uuid.MustParse(a.namespaceID("team-b"))
	row, err := a.q.GetNotificationSettings(ctx, nsA)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(row.SlackUrlSealed, []byte(hookURL)) || bytes.Contains(row.SlackUrlSealed, []byte(hookSecret)) {
		t.Fatal("slack_url_sealed holds the URL in the clear")
	}
	if row.SlackHost != "hooks.slack.com" {
		t.Fatalf("slack_host = %q", row.SlackHost)
	}
	got, err := a.box.Open(row.SlackUrlSealed, nsA[:])
	if err != nil || string(got) != hookURL {
		t.Fatalf("Open = %q, %v; want the URL", got, err)
	}
	// Sealed for its namespace: another namespace's additional data fails.
	if _, err := a.box.Open(row.SlackUrlSealed, nsB[:]); err == nil {
		t.Fatal("Open with another namespace's AAD succeeded")
	}

	// Setting again replaces the URL.
	mustSetSlack(t, admin, otherHookURL, nil, nil)
	row, err = a.q.GetNotificationSettings(ctx, nsA)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := a.box.Open(row.SlackUrlSealed, nsA[:]); err != nil || string(got) != otherHookURL {
		t.Fatalf("Open after replace = %q, %v", got, err)
	}
	wantNoURL(t, "logs", a.logs.String())
}

func TestGetNotificationSettingsHidesURL(t *testing.T) {
	a := newAlertsHarness(t, http.StatusOK)
	admin := a.clients(a.token("team-a", auth.ScopeAdmin))

	if got := getSettings(t, admin).GetSettings(); got.GetSlackSet() || got.GetSlackHost() != "" || len(got.GetEvents()) != 0 {
		t.Fatalf("before set: %v, want not set", got)
	}

	set := mustSetSlack(t, admin, hookURL, nil, nil)
	resp := getSettings(t, admin)
	for what, js := range map[string][]byte{
		"set response": mustJSON(t, &ajsv1.SetSlackWebhookResponse{Settings: set}),
		"get response": mustJSON(t, resp),
	} {
		wantNoURL(t, what, string(js))
	}
	s := resp.GetSettings()
	if !s.GetSlackSet() || s.GetSlackHost() != "hooks.slack.com" {
		t.Fatalf("settings = %v, want set with host hooks.slack.com", s)
	}
	if !slices.Equal(s.GetEvents(), allEvents) || len(s.GetJobs()) != 0 {
		t.Fatalf("events %v jobs %v, want all events and no job filter", s.GetEvents(), s.GetJobs())
	}
	if s.GetUpdatedAt() == nil {
		t.Fatal("updated_at missing")
	}
}

func mustJSON(t *testing.T, m proto.Message) []byte {
	t.Helper()
	b, err := protojson.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestSetSlackWebhookEvents(t *testing.T) {
	a := newAlertsHarness(t, http.StatusOK)
	admin := a.clients(a.token("team-a", auth.ScopeAdmin))

	_, err := setSlack(admin, hookURL, []string{"run_late", "run_exploded"}, nil)
	wantCode(t, err, connect.CodeInvalidArgument)
	if !strings.Contains(err.Error(), "run_exploded") {
		t.Fatalf("err = %v, want it to name the event", err)
	}

	s := mustSetSlack(t, admin, hookURL, []string{"run_failed", "run_late", "run_failed"}, nil)
	if want := []string{"run_failed", "run_late"}; !slices.Equal(s.GetEvents(), want) {
		t.Fatalf("events = %v, want %v", s.GetEvents(), want)
	}
}

func TestSetSlackWebhookUnknownJob(t *testing.T) {
	a := newAlertsHarness(t, http.StatusOK)
	admin := a.clients(a.token("team-a", auth.ScopeAdmin))
	other := a.clients(a.token("team-b", auth.ScopeAdmin))
	a.deploy(admin, "catalogue")
	a.deploy(admin, "report")
	a.deploy(other, "billing")

	tests := []struct {
		name string
		jobs []string
		want string
	}{
		{"unknown", []string{"catalogue", "nope"}, "unknown job nope"},
		{"other namespace's job", []string{"billing"}, "unknown job billing"},
		{"invalid name", []string{"Not A Job"}, `unknown job "Not A Job"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := setSlack(admin, hookURL, nil, tt.jobs)
			wantCode(t, err, connect.CodeInvalidArgument)
			if !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want %q", err, tt.want)
			}
		})
	}

	s := mustSetSlack(t, admin, hookURL, nil, []string{"report", "catalogue", "report"})
	if want := []string{"report", "catalogue"}; !slices.Equal(s.GetJobs(), want) {
		t.Fatalf("jobs = %v, want %v (duplicates removed, order kept)", s.GetJobs(), want)
	}
	if got := getSettings(t, admin).GetSettings().GetJobs(); !slices.Equal(got, []string{"report", "catalogue"}) {
		t.Fatalf("stored jobs = %v", got)
	}
}

// queueCalendarAlert inserts an outbox row about calendar name of namespace
// ns with the given status, and returns its id.
func (h *harness) queueCalendarAlert(ns, calendar, status string) uuid.UUID {
	h.t.Helper()
	nsID := h.namespaceID(ns)
	var id uuid.UUID
	err := h.pool.QueryRow(context.Background(), `
		INSERT INTO notifications (namespace_id, event, dedupe_key, calendar_id, status)
		SELECT c.namespace_id, 'calendar_coverage_ending', 'calendar_coverage_ending:' || c.id || ':' || $3, c.id, $3
		FROM calendars c WHERE c.namespace_id = $1 AND c.name = $2
		RETURNING id`, nsID, calendar, status).Scan(&id)
	if err != nil {
		h.t.Fatalf("queue alert: %v", err)
	}
	return id
}

func (h *harness) notificationStatus(id uuid.UUID) (status string, finished bool) {
	h.t.Helper()
	if err := h.pool.QueryRow(context.Background(),
		"SELECT status, finished_at IS NOT NULL FROM notifications WHERE id = $1", id).Scan(&status, &finished); err != nil {
		h.t.Fatalf("notification %s: %v", id, err)
	}
	return status, finished
}

func TestDeleteSlackWebhookDropsPending(t *testing.T) {
	a := newAlertsHarness(t, http.StatusOK)
	ctx := context.Background()
	admin := a.clients(a.token("team-a", auth.ScopeAdmin))
	other := a.clients(a.token("team-b", auth.ScopeAdmin))
	mustSetSlack(t, admin, hookURL, nil, nil)
	mustSetSlack(t, other, otherHookURL, nil, nil)
	createCalendar(t, admin, "br")
	createCalendar(t, other, "br")
	pending := a.queueCalendarAlert("team-a", "br", "pending")
	sent := a.queueCalendarAlert("team-a", "br", "sent")
	otherPending := a.queueCalendarAlert("team-b", "br", "pending")

	if _, err := admin.notifications.DeleteSlackWebhook(ctx, connect.NewRequest(&ajsv1.DeleteSlackWebhookRequest{})); err != nil {
		t.Fatal(err)
	}
	if got := getSettings(t, admin).GetSettings(); got.GetSlackSet() {
		t.Fatalf("settings after delete = %v", got)
	}
	if st, fin := a.notificationStatus(pending); st != "dropped" || !fin {
		t.Fatalf("pending row = %s (finished %v), want dropped", st, fin)
	}
	if st, _ := a.notificationStatus(sent); st != "sent" {
		t.Fatalf("sent row = %s, want sent", st)
	}
	if st, _ := a.notificationStatus(otherPending); st != "pending" {
		t.Fatalf("team-b's row = %s, want pending", st)
	}
	if !getSettings(t, other).GetSettings().GetSlackSet() {
		t.Fatal("team-b's settings were deleted")
	}

	_, err := admin.notifications.DeleteSlackWebhook(ctx, connect.NewRequest(&ajsv1.DeleteSlackWebhookRequest{}))
	wantCode(t, err, connect.CodeNotFound)
}

func TestSendTestNotificationPosts(t *testing.T) {
	a := newAlertsHarness(t, http.StatusOK)
	admin := a.clients(a.token("team-a", auth.ScopeAdmin))

	_, err := sendTest(admin)
	wantCode(t, err, connect.CodeFailedPrecondition)
	if !strings.Contains(err.Error(), "no Slack webhook is set") {
		t.Fatalf("err = %v", err)
	}
	if len(a.slack.received()) != 0 {
		t.Fatal("posted without settings")
	}

	mustSetSlack(t, admin, hookURL, []string{"run_late"}, nil)
	resp, err := sendTest(admin)
	if err != nil {
		t.Fatal(err)
	}
	if resp.GetSlackStatus() != http.StatusOK {
		t.Fatalf("slack_status = %d", resp.GetSlackStatus())
	}
	want := []slackPost{{path: "/services/T0000/B0000/XXXXXXXX", text: notify.TestMessage("team-a")}}
	if got := a.slack.received(); !slices.Equal(got, want) {
		t.Fatalf("fake slack got %v, want %v", got, want)
	}
	if got := a.count(t, "test", "sent"); got != 1 {
		t.Fatalf(`ajs_notifications{event="test",outcome="sent"} = %d, want 1`, got)
	}
	wantNoURL(t, "logs", a.logs.String())
}

func TestSendTestNotificationSlackRefuses(t *testing.T) {
	a := newAlertsHarness(t, http.StatusNotFound)
	admin := a.clients(a.token("team-a", auth.ScopeAdmin))
	mustSetSlack(t, admin, hookURL, nil, nil)

	_, err := sendTest(admin)
	wantCode(t, err, connect.CodeUnavailable)
	if !strings.Contains(err.Error(), "slack answered HTTP 404") {
		t.Fatalf("err = %v", err)
	}
	wantNoURL(t, "error", err.Error())
	if got := a.count(t, "test", "failed"); got != 1 {
		t.Fatalf(`ajs_notifications{event="test",outcome="failed"} = %d, want 1`, got)
	}
	if got := a.count(t, "test", "sent"); got != 0 {
		t.Fatalf(`ajs_notifications{event="test",outcome="sent"} = %d, want 0`, got)
	}
	wantNoURL(t, "logs", a.logs.String())
}

func TestSendTestNotificationSlackUnreachable(t *testing.T) {
	a := newAlertsHarness(t, http.StatusOK)
	admin := a.clients(a.token("team-a", auth.ScopeAdmin))
	mustSetSlack(t, admin, hookURL, nil, nil)
	a.slack.srv.Close()

	_, err := sendTest(admin)
	wantCode(t, err, connect.CodeUnavailable)
	wantNoURL(t, "error", err.Error())
	if got := a.count(t, "test", "failed"); got != 1 {
		t.Fatalf(`ajs_notifications{event="test",outcome="failed"} = %d, want 1`, got)
	}
	wantNoURL(t, "logs", a.logs.String())
}

// A webhook sealed under another key (AJS_SECRET_KEY changed) cannot be
// used: the admin is told to set it again.
func TestSendTestNotificationKeyChanged(t *testing.T) {
	a := newAlertsHarness(t, http.StatusOK)
	admin := a.clients(a.token("team-a", auth.ScopeAdmin))
	mustSetSlack(t, admin, hookURL, nil, nil)
	if _, err := a.pool.Exec(context.Background(),
		"UPDATE notification_settings SET slack_url_sealed = $1", bytes.Repeat([]byte{1}, 64)); err != nil {
		t.Fatal(err)
	}

	_, err := sendTest(admin)
	wantCode(t, err, connect.CodeFailedPrecondition)
	if !strings.Contains(err.Error(), "set it again") {
		t.Fatalf("err = %v", err)
	}
	if len(a.slack.received()) != 0 {
		t.Fatal("posted with a webhook that cannot be opened")
	}
}

func TestNotificationServiceNeedsAdmin(t *testing.T) {
	a := newAlertsHarness(t, http.StatusOK)
	ctx := context.Background()
	run := a.clients(a.token("team-a", auth.ScopeRun))
	n := run.notifications
	for name, call := range map[string]func() error{
		"set": func() error {
			_, err := n.SetSlackWebhook(ctx, connect.NewRequest(&ajsv1.SetSlackWebhookRequest{Url: hookURL}))
			return err
		},
		"get": func() error {
			_, err := n.GetNotificationSettings(ctx, connect.NewRequest(&ajsv1.GetNotificationSettingsRequest{}))
			return err
		},
		"delete": func() error {
			_, err := n.DeleteSlackWebhook(ctx, connect.NewRequest(&ajsv1.DeleteSlackWebhookRequest{}))
			return err
		},
		"test": func() error {
			_, err := n.SendTestNotification(ctx, connect.NewRequest(&ajsv1.SendTestNotificationRequest{}))
			return err
		},
	} {
		t.Run(name, func(t *testing.T) { wantCode(t, call(), connect.CodePermissionDenied) })
	}
}

func TestNotificationSettingsNamespaces(t *testing.T) {
	a := newAlertsHarness(t, http.StatusOK)
	ctx := context.Background()
	admin := a.clients(a.token("team-a", auth.ScopeAdmin))
	other := a.clients(a.token("team-b", auth.ScopeAdmin))
	mustSetSlack(t, admin, hookURL, nil, nil)

	if got := getSettings(t, other).GetSettings(); got.GetSlackSet() {
		t.Fatalf("team-b sees %v", got)
	}
	_, err := sendTest(other)
	wantCode(t, err, connect.CodeFailedPrecondition)
	_, err = other.notifications.DeleteSlackWebhook(ctx, connect.NewRequest(&ajsv1.DeleteSlackWebhookRequest{}))
	wantCode(t, err, connect.CodeNotFound)
	if !getSettings(t, admin).GetSettings().GetSlackSet() {
		t.Fatal("team-a's settings were deleted by team-b")
	}
	if len(a.slack.received()) != 0 {
		t.Fatal("team-b's test posted to team-a's webhook")
	}
}
