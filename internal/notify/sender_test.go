package notify

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/calendar"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/secretbox"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/testdb"
)

func TestMain(m *testing.M) { testdb.Main(m) }

const (
	hookA = "https://hooks.slack.com/services/T0000/B0000/AAAAAAAA"
	hookB = "https://hooks.slack.com/services/T0000/B0000/BBBBBBBB"
)

// clock is the sender's injected time. It starts a minute ahead of the
// wall clock, so rows the database stamps with now() are due.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func (c *clock) Set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = t
}

// post is one request the fake Slack received.
type post struct{ path, text string }

// fakeSlack answers with the queued statuses, then 200. onPost runs on each
// request.
type fakeSlack struct {
	mu       sync.Mutex
	posts    []post
	statuses []int
	onPost   func()
}

func (f *fakeSlack) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	var body map[string]string
	_ = json.Unmarshal(b, &body)
	f.mu.Lock()
	f.posts = append(f.posts, post{path: r.URL.Path, text: body["text"]})
	status := http.StatusOK
	if len(f.statuses) > 0 {
		status, f.statuses = f.statuses[0], f.statuses[1:]
	}
	onPost := f.onPost
	f.mu.Unlock()
	if onPost != nil {
		onPost()
	}
	w.WriteHeader(status)
}

func (f *fakeSlack) Posts() []post {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]post(nil), f.posts...)
}

func (f *fakeSlack) Answer(statuses ...int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.statuses = append(f.statuses, statuses...)
}

// env is a migrated database with one namespace and job, a fake Slack and
// a sender on an injected clock.
type env struct {
	t       *testing.T
	pool    *pgxpool.Pool
	q       *db.Queries
	box     *secretbox.Box
	ns      uuid.UUID
	job     uuid.UUID
	version uuid.UUID
	slack   *fakeSlack
	srv     *httptest.Server
	clock   *clock
	logs    *syncBuffer
	reader  *sdkmetric.ManualReader
	metrics *Metrics
}

// syncBuffer is a bytes.Buffer safe for concurrent log writes.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func newEnv(t *testing.T) *env {
	t.Helper()
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, testdb.New(t))
	if err != nil {
		t.Fatalf("pool: %v", err)
	}
	t.Cleanup(pool.Close)
	box, err := secretbox.ParseKey(base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32)))
	if err != nil {
		t.Fatal(err)
	}
	reader := sdkmetric.NewManualReader()
	metrics, err := NewMetrics(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatal(err)
	}
	fake := &fakeSlack{}
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	e := &env{
		t: t, pool: pool, q: db.New(pool), box: box, slack: fake, srv: srv,
		clock: &clock{t: time.Now().Add(time.Minute)}, logs: &syncBuffer{}, reader: reader, metrics: metrics,
	}
	ns, err := e.q.EnsureNamespace(ctx, "team-a")
	if err != nil {
		t.Fatalf("namespace: %v", err)
	}
	e.ns = ns.ID
	e.job, e.version = e.newJob("nightly")
	return e
}

func (e *env) newJob(name string) (jobID, versionID uuid.UUID) {
	e.t.Helper()
	ctx := context.Background()
	if err := e.q.EnsureJob(ctx, db.EnsureJobParams{NamespaceID: e.ns, Name: name}); err != nil {
		e.t.Fatalf("job: %v", err)
	}
	job, err := e.q.GetJobByName(ctx, db.GetJobByNameParams{NamespaceID: e.ns, Name: name})
	if err != nil {
		e.t.Fatalf("get job: %v", err)
	}
	spec := []byte(`{"name":"` + name + `"}`)
	sum := sha256.Sum256(spec)
	v, err := e.q.InsertJobVersion(ctx, db.InsertJobVersionParams{
		NamespaceID: e.ns, JobID: job.ID, Version: 1, Spec: spec, CodeRef: "image:1", SpecDigest: sum[:],
	})
	if err != nil {
		e.t.Fatalf("version: %v", err)
	}
	return job.ID, v.ID
}

func (e *env) sender(cfg SenderConfig) *Sender {
	cfg.Now = e.clock.Now
	cfg.Metrics = e.metrics
	logger := slog.New(slog.NewJSONHandler(e.logs, nil))
	return NewSender(e.pool, e.box, Slack{Override: e.srv.URL}, logger, cfg)
}

func (e *env) settings(url string, events ...string) {
	e.t.Helper()
	if len(events) == 0 {
		events = []string{"run_late", "run_failed", "calendar_coverage_ending"}
	}
	if _, err := e.q.UpsertNotificationSettings(context.Background(), db.UpsertNotificationSettingsParams{
		NamespaceID: e.ns, SlackUrlSealed: e.box.Seal([]byte(url), WebhookAAD(e.ns)), SlackHost: "hooks.slack.com",
		Events: events, Jobs: []string{},
	}); err != nil {
		e.t.Fatalf("settings: %v", err)
	}
}

func (e *env) runningRun() uuid.UUID {
	e.t.Helper()
	ctx := context.Background()
	id := uuid.New()
	if _, err := e.q.InsertRun(ctx, db.InsertRunParams{
		ID: id, NamespaceID: e.ns, JobID: e.job, JobVersionID: e.version, Inputs: []byte(`{"api_key":"sk-test-0000"}`),
		WorkflowID: "run-" + id.String(), TriggeredBy: "api",
	}); err != nil {
		e.t.Fatalf("insert run: %v", err)
	}
	if _, err := e.q.OrchestratorMarkRunRunning(ctx, db.OrchestratorMarkRunRunningParams{
		NamespaceID: e.ns, ID: id, StartedAt: time.Now().Add(-time.Hour),
	}); err != nil {
		e.t.Fatal(err)
	}
	return id
}

// lateRun queues a run_late alert for a running run that went late 40
// minutes before the clock.
func (e *env) lateRun() uuid.UUID {
	e.t.Helper()
	id := e.runningRun()
	if _, err := e.q.OrchestratorMarkRunLate(context.Background(), db.OrchestratorMarkRunLateParams{
		NamespaceID: e.ns, ID: id, LateAt: e.clock.Now().Add(-40 * time.Minute),
	}); err != nil {
		e.t.Fatalf("mark late: %v", err)
	}
	return id
}

// failedRun queues a run_failed alert for a run that failed with errText.
func (e *env) failedRun(errText string) uuid.UUID {
	e.t.Helper()
	id := e.runningRun()
	if _, err := e.q.OrchestratorFinishRun(context.Background(), db.OrchestratorFinishRunParams{
		NamespaceID: e.ns, ID: id, Status: "failed", Error: pgtype.Text{String: errText, Valid: true},
		FinishedAt: time.Now(),
	}); err != nil {
		e.t.Fatalf("finish run: %v", err)
	}
	return id
}

func (e *env) exec(sql string, args ...any) {
	e.t.Helper()
	if _, err := e.pool.Exec(context.Background(), sql, args...); err != nil {
		e.t.Fatalf("exec %q: %v", sql, err)
	}
}

// row is the outbox state of one alert.
type row struct {
	Status   string
	Attempts int32
	Code     pgtype.Int4
	Key      string
	Next     time.Time
	Created  time.Time
}

func (e *env) rows() []row {
	e.t.Helper()
	rs, err := e.pool.Query(context.Background(),
		`SELECT status, attempts, last_status_code, dedupe_key, next_attempt_at, created_at
		 FROM notifications WHERE namespace_id = $1 ORDER BY created_at, dedupe_key`, e.ns)
	if err != nil {
		e.t.Fatal(err)
	}
	defer rs.Close()
	var out []row
	for rs.Next() {
		var r row
		if err := rs.Scan(&r.Status, &r.Attempts, &r.Code, &r.Key, &r.Next, &r.Created); err != nil {
			e.t.Fatal(err)
		}
		out = append(out, r)
	}
	if err := rs.Err(); err != nil {
		e.t.Fatal(err)
	}
	return out
}

func (e *env) onlyRow() row {
	e.t.Helper()
	rs := e.rows()
	if len(rs) != 1 {
		e.t.Fatalf("rows = %+v, want one", rs)
	}
	return rs[0]
}

func (e *env) sendOnce(s *Sender) int {
	e.t.Helper()
	n, err := s.SendOnce(context.Background())
	if err != nil {
		e.t.Fatalf("SendOnce: %v", err)
	}
	return n
}

// count is ajs_notifications{event, outcome}.
func (e *env) count(event, outcome string) int64 {
	e.t.Helper()
	var rm metricdata.ResourceMetrics
	if err := e.reader.Collect(context.Background(), &rm); err != nil {
		e.t.Fatal(err)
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

// noLeaks checks that the logs hold neither the webhook URLs nor secrets.
func (e *env) noLeaks() {
	e.t.Helper()
	logs := e.logs.String()
	for _, leak := range []string{"AAAAAAAA", "BBBBBBBB", "/services/", "sk-test-0000", e.srv.URL} {
		if strings.Contains(logs, leak) {
			e.t.Errorf("logs contain %q: %s", leak, logs)
		}
	}
}

func TestSenderPostsLateAlert(t *testing.T) {
	e := newEnv(t)
	e.settings(hookA)
	id := e.lateRun()
	s := e.sender(SenderConfig{UIURL: "https://ui.test"})

	if n := e.sendOnce(s); n != 1 {
		t.Fatalf("sent %d, want 1", n)
	}
	posts := e.slack.Posts()
	if len(posts) != 1 {
		t.Fatalf("posts = %+v", posts)
	}
	if posts[0].path != "/services/T0000/B0000/AAAAAAAA" {
		t.Errorf("path = %q", posts[0].path)
	}
	text := posts[0].text
	for _, want := range []string{"nightly", id.String(), "late by 40 min", "<https://ui.test/runs/" + id.String() + "|Open run>"} {
		if !strings.Contains(text, want) {
			t.Errorf("text %q lacks %q", text, want)
		}
	}
	if r := e.onlyRow(); r.Status != "sent" || r.Attempts != 1 || r.Code.Int32 != http.StatusOK {
		t.Errorf("row = %+v", r)
	}
	if got := e.count("run_late", OutcomeSent); got != 1 {
		t.Errorf("sent count = %d", got)
	}
	// Sent alerts are never sent again.
	e.clock.Advance(time.Hour)
	if n := e.sendOnce(s); n != 0 || len(e.slack.Posts()) != 1 {
		t.Fatalf("second pass sent %d, posts %d", n, len(e.slack.Posts()))
	}
	e.noLeaks()
}

// Review focus 5, end to end: the message never carries the run's error
// text or inputs. (Job names cannot hold markup in the database; escaping
// is covered by TestMessageEscapesNames.)
func TestSenderOmitsErrorText(t *testing.T) {
	e := newEnv(t)
	e.settings(hookA)
	id := e.failedRun("token=sk-test-0000")
	e.exec(`INSERT INTO task_runs (namespace_id, run_id, task_id, status, error, error_type)
		VALUES ($1, $2, 'a', 'failed', 'token=sk-test-0000', 'TaskError')`, e.ns, id)

	e.sendOnce(e.sender(SenderConfig{}))
	posts := e.slack.Posts()
	if len(posts) != 1 {
		t.Fatalf("posts = %+v", posts)
	}
	if want := "Run failed: nightly failed. Run " + id.String() + "."; posts[0].text != want {
		t.Errorf("text = %q, want %q", posts[0].text, want)
	}
	if strings.Contains(posts[0].text, "sk-test-0000") {
		t.Errorf("text leaks the error: %q", posts[0].text)
	}
	e.noLeaks()
}

func TestSenderEventNotReceivedText(t *testing.T) {
	e := newEnv(t)
	e.settings(hookA)
	id := e.failedRun("event month_end_close not received within 2h")
	start := time.Now().Add(-3 * time.Hour)
	e.exec(`INSERT INTO task_runs (namespace_id, run_id, task_id, status, error, error_type)
		VALUES ($1, $2, 'wait', 'failed', 'event month_end_close not received', 'EventNotReceived')`, e.ns, id)
	e.exec(`INSERT INTO event_waits (namespace_id, run_id, task_id, job_id, name, since, started_at, deadline, status, ended_at)
		VALUES ($1, $2, 'wait', $3, 'month_end_close', $4, $4, $5, 'timed_out', $5)`, e.ns, id, e.job, start, start.Add(2*time.Hour))
	// A timed out wait of a task that did not fail with EventNotReceived
	// (it was skipped) is not named.
	e.exec(`INSERT INTO event_waits (namespace_id, run_id, task_id, job_id, name, since, started_at, deadline, status, ended_at)
		VALUES ($1, $2, 'other', $3, 'payroll_done', $4, $4, $5, 'timed_out', $5)`, e.ns, id, e.job, start, start.Add(2*time.Hour))

	e.sendOnce(e.sender(SenderConfig{}))
	posts := e.slack.Posts()
	if len(posts) != 1 {
		t.Fatalf("posts = %+v", posts)
	}
	if want := "Run failed: nightly failed: event month_end_close not received. Run " + id.String() + "."; posts[0].text != want {
		t.Errorf("text = %q, want %q", posts[0].text, want)
	}
}

// Review focus 1: settings deleted while a row is pending drop it, never
// sent.
func TestSenderDropsWhenSettingsDeleted(t *testing.T) {
	e := newEnv(t)
	e.settings(hookA)
	e.lateRun()
	if _, err := e.q.DeleteNotificationSettings(context.Background(), e.ns); err != nil {
		t.Fatal(err)
	}

	if n := e.sendOnce(e.sender(SenderConfig{})); n != 0 {
		t.Fatalf("sent %d", n)
	}
	if posts := e.slack.Posts(); len(posts) != 0 {
		t.Fatalf("posts = %+v", posts)
	}
	if r := e.onlyRow(); r.Status != "dropped" {
		t.Errorf("row = %+v", r)
	}
	if got := e.count("run_late", OutcomeDropped); got != 1 {
		t.Errorf("dropped count = %d", got)
	}
}

func TestSenderDropsMissingFacts(t *testing.T) {
	e := newEnv(t)
	e.settings(hookA)
	// The foreign keys keep an outbox row from outliving its run, so a
	// real run alert row without a run (the schema only asks for a run or a
	// calendar) stands in for one whose facts are gone.
	cal := e.coverageCalendar("ops", nil, false)
	e.exec(`INSERT INTO notifications (namespace_id, event, dedupe_key, calendar_id, next_attempt_at)
		VALUES ($1, 'run_late', 'run_late:missing', $2, now())`, e.ns, cal.ID)

	if n := e.sendOnce(e.sender(SenderConfig{})); n != 0 {
		t.Fatalf("sent %d", n)
	}
	if posts := e.slack.Posts(); len(posts) != 0 {
		t.Fatalf("posts = %+v", posts)
	}
	if r := e.onlyRow(); r.Status != "dropped" || r.Attempts != 1 {
		t.Errorf("row = %+v", r)
	}
	if got := e.count("run_late", OutcomeDropped); got != 1 {
		t.Errorf("dropped count = %d", got)
	}
}

// Review focus 1: the URL is opened at send time, so a replaced URL is
// used for rows queued before.
func TestSenderUsesReplacedURL(t *testing.T) {
	e := newEnv(t)
	e.settings(hookA)
	e.lateRun()
	e.settings(hookB)

	e.sendOnce(e.sender(SenderConfig{}))
	posts := e.slack.Posts()
	if len(posts) != 1 || posts[0].path != "/services/T0000/B0000/BBBBBBBB" {
		t.Fatalf("posts = %+v, want one to URL B", posts)
	}
	e.noLeaks()
}

func TestSenderCannotOpenURL(t *testing.T) {
	e := newEnv(t)
	e.settings(hookA)
	e.lateRun()
	// A sealed URL from another namespace does not open here.
	e.exec(`UPDATE notification_settings SET slack_url_sealed = $2 WHERE namespace_id = $1`,
		e.ns, e.box.Seal([]byte(hookA), WebhookAAD(uuid.New())))

	e.sendOnce(e.sender(SenderConfig{}))
	if posts := e.slack.Posts(); len(posts) != 0 {
		t.Fatalf("posts = %+v", posts)
	}
	if r := e.onlyRow(); r.Status != "failed" {
		t.Errorf("row = %+v", r)
	}
	if !strings.Contains(e.logs.String(), "cannot open the slack webhook") {
		t.Errorf("logs = %s", e.logs.String())
	}
	if got := e.count("run_late", OutcomeFailed); got != 1 {
		t.Errorf("failed count = %d", got)
	}
	e.noLeaks()
}

// Review focus 3: 429 and 5xx retry with backoff.
func TestSenderRetriesThenSends(t *testing.T) {
	for _, status := range []int{http.StatusTooManyRequests, http.StatusInternalServerError, http.StatusServiceUnavailable} {
		t.Run(http.StatusText(status), func(t *testing.T) { testRetryThenSend(t, status) })
	}
}

func testRetryThenSend(t *testing.T, status int) {
	e := newEnv(t)
	e.settings(hookA)
	e.lateRun()
	e.slack.Answer(status)
	s := e.sender(SenderConfig{})

	if n := e.sendOnce(s); n != 0 {
		t.Fatalf("first pass sent %d", n)
	}
	r := e.onlyRow()
	if r.Status != "pending" || r.Attempts != 1 || r.Code.Int32 != int32(status) ||
		!r.Next.Equal(e.clock.Now().Add(30*time.Second).Truncate(time.Microsecond)) {
		t.Fatalf("after %d: %+v, now %v", status, r, e.clock.Now())
	}
	// Before the backoff ends, nothing is posted.
	e.clock.Advance(29 * time.Second)
	if n := e.sendOnce(s); n != 0 || len(e.slack.Posts()) != 1 {
		t.Fatalf("pass in backoff sent %d, posts %d", n, len(e.slack.Posts()))
	}
	e.clock.Advance(2 * time.Second)
	if n := e.sendOnce(s); n != 1 || len(e.slack.Posts()) != 2 {
		t.Fatalf("pass after backoff sent %d, posts %d", n, len(e.slack.Posts()))
	}
	if r := e.onlyRow(); r.Status != "sent" || r.Attempts != 2 || r.Code.Int32 != http.StatusOK {
		t.Errorf("row = %+v", r)
	}
	if e.count("run_late", OutcomeRetry) != 1 || e.count("run_late", OutcomeSent) != 1 {
		t.Errorf("retry %d, sent %d", e.count("run_late", OutcomeRetry), e.count("run_late", OutcomeSent))
	}
}

// Review focus 3: a transport error retries.
func TestSenderRetriesTransportError(t *testing.T) {
	e := newEnv(t)
	e.settings(hookA)
	e.lateRun()
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()
	s := NewSender(e.pool, e.box, Slack{Override: closed.URL}, slog.New(slog.NewJSONHandler(e.logs, nil)),
		SenderConfig{Now: e.clock.Now, Metrics: e.metrics})

	if n := e.sendOnce(s); n != 0 {
		t.Fatalf("sent %d", n)
	}
	if r := e.onlyRow(); r.Status != "pending" || r.Code.Valid {
		t.Errorf("row = %+v", r)
	}
	if got := e.count("run_late", OutcomeRetry); got != 1 {
		t.Errorf("retry count = %d", got)
	}
	e.noLeaks()
}

// Review focus 3: retries stop 24 h after the row was queued.
func TestSenderGivesUpAfter24h(t *testing.T) {
	e := newEnv(t)
	e.settings(hookA)
	e.lateRun()
	e.slack.Answer(http.StatusServiceUnavailable, http.StatusTooManyRequests)
	s := e.sender(SenderConfig{})
	e.sendOnce(s)
	created := e.onlyRow().Created

	// The next attempt starts just inside the 24 h and fails retryably
	// after them (the fake moves the clock on): the row fails.
	e.clock.Set(created.Add(24*time.Hour - 30*time.Second))
	e.slack.onPost = func() { e.clock.Advance(time.Minute) }
	if n := e.sendOnce(s); n != 0 {
		t.Fatalf("sent %d", n)
	}
	if posts := e.slack.Posts(); len(posts) != 2 {
		t.Fatalf("posts = %d, want 2", len(posts))
	}
	if r := e.onlyRow(); r.Status != "failed" || r.Code.Int32 != http.StatusTooManyRequests {
		t.Errorf("row = %+v", r)
	}
	if e.count("run_late", OutcomeRetry) != 1 || e.count("run_late", OutcomeFailed) != 1 {
		t.Errorf("retry %d, failed %d", e.count("run_late", OutcomeRetry), e.count("run_late", OutcomeFailed))
	}
}

func TestSenderNeverPostsStaleRow(t *testing.T) {
	e := newEnv(t)
	e.settings(hookA)
	e.lateRun()
	e.exec(`UPDATE notifications SET created_at = $2, next_attempt_at = $2 WHERE namespace_id = $1`,
		e.ns, e.clock.Now().Add(-25*time.Hour))

	if n := e.sendOnce(e.sender(SenderConfig{})); n != 0 {
		t.Fatalf("sent %d", n)
	}
	if posts := e.slack.Posts(); len(posts) != 0 {
		t.Fatalf("posts = %+v", posts)
	}
	if r := e.onlyRow(); r.Status != "failed" || r.Attempts != 1 || r.Code.Valid {
		t.Errorf("row = %+v", r)
	}
	if got := e.count("run_late", OutcomeFailed); got != 1 {
		t.Errorf("failed count = %d", got)
	}
}

// Review focus 3: a revoked or refused hook fails at once.
func TestSenderPermanentFailure(t *testing.T) {
	for _, status := range []int{http.StatusBadRequest, http.StatusForbidden, http.StatusNotFound, http.StatusGone} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			e := newEnv(t)
			e.settings(hookA)
			e.lateRun()
			e.slack.Answer(status)
			s := e.sender(SenderConfig{})

			e.sendOnce(s)
			e.clock.Advance(time.Hour)
			e.sendOnce(s)
			if posts := e.slack.Posts(); len(posts) != 1 {
				t.Fatalf("posts = %d, want 1", len(posts))
			}
			if r := e.onlyRow(); r.Status != "failed" || r.Attempts != 1 || r.Code.Int32 != int32(status) {
				t.Errorf("row = %+v", r)
			}
			if got := e.count("run_late", OutcomeFailed); got != 1 {
				t.Errorf("failed count = %d", got)
			}
		})
	}
}

// Review focus 2: two replicas claim with SKIP LOCKED and a lease, so each
// alert is posted once.
func TestTwoSendersPostOnce(t *testing.T) {
	e := newEnv(t)
	e.settings(hookA)
	for range 20 {
		e.lateRun()
	}
	a, b := e.sender(SenderConfig{}), e.sender(SenderConfig{})

	var wg sync.WaitGroup
	sent := make([]int, 2)
	for i, s := range []*Sender{a, b} {
		wg.Go(func() {
			n, err := s.SendOnce(context.Background())
			if err != nil {
				t.Errorf("SendOnce: %v", err)
			}
			sent[i] = n
		})
	}
	wg.Wait()
	if got := len(e.slack.Posts()); got != 20 {
		t.Fatalf("posts = %d, want 20", got)
	}
	if sent[0]+sent[1] != 20 {
		t.Errorf("sent %v", sent)
	}
	for _, r := range e.rows() {
		if r.Status != "sent" || r.Attempts != 1 {
			t.Errorf("row = %+v", r)
		}
	}
	if got := e.count("run_late", OutcomeSent); got != 20 {
		t.Errorf("sent count = %d", got)
	}
}

// Review focus 2: a replica stopping while Slack takes a post still records
// it, so no sender posts it again when the lease ends; and it stops working
// the rest of its batch.
func TestSenderFinishesPostAfterShutdown(t *testing.T) {
	e := newEnv(t)
	e.settings(hookA)
	e.lateRun()
	e.lateRun()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	e.slack.onPost = cancel

	n, err := e.sender(SenderConfig{}).SendOnce(ctx)
	if err != nil && !errors.Is(err, context.Canceled) {
		t.Fatalf("SendOnce: %v", err)
	}
	if n != 1 || len(e.slack.Posts()) != 1 {
		t.Fatalf("sent %d, posts %d; want the one post in flight", n, len(e.slack.Posts()))
	}
	statuses := map[string]int{}
	for _, r := range e.rows() {
		statuses[r.Status]++
	}
	if statuses["sent"] != 1 || statuses["pending"] != 1 {
		t.Fatalf("statuses = %v, want one sent and one left pending", statuses)
	}

	// Another sender after the lease: only the row never posted goes out.
	e.slack.onPost = nil
	e.clock.Advance(3 * time.Minute)
	if n := e.sendOnce(e.sender(SenderConfig{})); n != 1 || len(e.slack.Posts()) != 2 {
		t.Fatalf("second sender sent %d, posts %d", n, len(e.slack.Posts()))
	}
	for _, r := range e.rows() {
		if r.Status != "sent" {
			t.Errorf("row = %+v", r)
		}
	}
}

// A claimed alert is leased: a second sender does not post it before the
// lease ends.
func TestSenderLeaseHoldsClaimedRows(t *testing.T) {
	e := newEnv(t)
	e.settings(hookA)
	e.lateRun()
	claimed, err := e.q.ClaimDueNotifications(context.Background(), db.ClaimDueNotificationsParams{
		NamespaceID: e.ns, Now: e.clock.Now(), LeaseUntil: e.clock.Now().Add(2 * time.Minute), RowLimit: 20,
	})
	if err != nil || len(claimed) != 1 {
		t.Fatalf("claim = %v, %v", claimed, err)
	}
	s := e.sender(SenderConfig{})
	if n := e.sendOnce(s); n != 0 || len(e.slack.Posts()) != 0 {
		t.Fatalf("sent %d during the lease", n)
	}
	e.clock.Advance(2*time.Minute + time.Second)
	if n := e.sendOnce(s); n != 1 {
		t.Fatalf("sent %d after the lease", n)
	}
	if r := e.onlyRow(); r.Status != "sent" || r.Attempts != 2 {
		t.Errorf("row = %+v", r)
	}
}

// A sender whose lease ran out cannot finish or reschedule the row another
// sender claimed since.
func TestStaleClaimCannotFinish(t *testing.T) {
	e := newEnv(t)
	e.settings(hookA)
	e.lateRun()
	ctx := context.Background()
	claim := func() db.Notification {
		t.Helper()
		rows, err := e.q.ClaimDueNotifications(ctx, db.ClaimDueNotificationsParams{
			NamespaceID: e.ns, Now: e.clock.Now(), LeaseUntil: e.clock.Now().Add(2 * time.Minute), RowLimit: 20,
		})
		if err != nil || len(rows) != 1 {
			t.Fatalf("claim = %v, %v", rows, err)
		}
		return rows[0]
	}
	stale := claim()
	e.clock.Advance(3 * time.Minute)
	fresh := claim()

	n, err := e.q.FinishNotification(ctx, db.FinishNotificationParams{
		NamespaceID: e.ns, ID: stale.ID, Attempts: stale.Attempts, Status: "sent", Now: e.clock.Now(),
	})
	if err != nil || n != 0 {
		t.Fatalf("stale finish = %d, %v", n, err)
	}
	n, err = e.q.RetryNotification(ctx, db.RetryNotificationParams{
		NamespaceID: e.ns, ID: stale.ID, Attempts: stale.Attempts, NextAttemptAt: e.clock.Now(),
	})
	if err != nil || n != 0 {
		t.Fatalf("stale retry = %d, %v", n, err)
	}
	n, err = e.q.FinishNotification(ctx, db.FinishNotificationParams{
		NamespaceID: e.ns, ID: fresh.ID, Attempts: fresh.Attempts, Status: "sent", Now: e.clock.Now(),
	})
	if err != nil || n != 1 {
		t.Fatalf("fresh finish = %d, %v", n, err)
	}
	// A row dropped while claimed (the webhook was deleted) stays dropped.
	e.lateRun()
	claimed := claim()
	if _, err := e.q.DropPendingNotifications(ctx, e.ns); err != nil {
		t.Fatal(err)
	}
	n, err = e.q.FinishNotification(ctx, db.FinishNotificationParams{
		NamespaceID: e.ns, ID: claimed.ID, Attempts: claimed.Attempts, Status: "sent", Now: e.clock.Now(),
	})
	if err != nil || n != 0 {
		t.Fatalf("finish of a dropped row = %d, %v", n, err)
	}
}

// Review I1: a post starts only while the lease still holds the reads, the
// post, the outcome write and a margin (30 s), so another sender never
// claims a row whose post is still running. The first post here takes long
// enough (on the clock) to leave the second row 29 s or 31 s of lease.
func TestSenderReservesLeaseForPostAndWrite(t *testing.T) {
	tests := []struct {
		name      string
		left      time.Duration
		wantPosts int
	}{
		{"below the reserve", 29 * time.Second, 1},
		{"above the reserve", 31 * time.Second, 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newEnv(t)
			e.settings(hookA)
			e.lateRun()
			e.lateRun()
			var once sync.Once
			e.slack.onPost = func() { once.Do(func() { e.clock.Advance(2*time.Minute - tt.left) }) }

			e.sendOnce(e.sender(SenderConfig{Lease: 2 * time.Minute}))
			if got := len(e.slack.Posts()); got != tt.wantPosts {
				t.Fatalf("posts = %d, want %d", got, tt.wantPosts)
			}
			statuses := map[string]int{}
			for _, r := range e.rows() {
				statuses[r.Status]++
			}
			if statuses["sent"] != tt.wantPosts || statuses["pending"] != 2-tt.wantPosts {
				t.Errorf("statuses = %v", statuses)
			}
		})
	}
}

// Review I1: a Lease too short to hold one post and its outcome write is
// raised to one minute, which leaves 30 s of work past the reserve.
func TestNewSenderClampsLease(t *testing.T) {
	e := newEnv(t)
	tests := map[time.Duration]time.Duration{
		0:                2 * time.Minute,
		time.Second:      time.Minute,
		25 * time.Second: time.Minute,
		time.Minute:      time.Minute,
		5 * time.Minute:  5 * time.Minute,
	}
	for in, want := range tests {
		if got := e.sender(SenderConfig{Lease: in}).cfg.Lease; got != want {
			t.Errorf("Lease %v -> %v, want %v", in, got, want)
		}
	}

	// A sender configured with a tiny lease still posts.
	e.settings(hookA)
	e.lateRun()
	if n := e.sendOnce(e.sender(SenderConfig{Lease: time.Second})); n != 1 {
		t.Fatalf("sent %d with a clamped lease, want 1", n)
	}
}

// Review I1: the reads before a post are bounded, so a stuck database read
// cannot eat the lease the post and its outcome write need.
func TestSenderBoundsReadsBeforePost(t *testing.T) {
	e := newEnv(t)
	e.settings(hookA)
	e.lateRun()
	ctx := context.Background()
	tx, err := e.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	release := sync.OnceFunc(func() { _ = tx.Rollback(ctx) })
	defer release()
	if _, err := tx.Exec(ctx, `LOCK TABLE notification_settings IN ACCESS EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}

	done := make(chan int, 1)
	go func() {
		n, err := e.sender(SenderConfig{}).SendOnce(ctx)
		if err != nil {
			t.Errorf("SendOnce: %v", err)
		}
		done <- n
	}()
	select {
	case n := <-done:
		if n != 0 {
			t.Errorf("sent %d", n)
		}
	case <-time.After(15 * time.Second):
		release()
		<-done
		t.Fatal("SendOnce still reading after 15 s")
	}
	release()
	if posts := e.slack.Posts(); len(posts) != 0 {
		t.Fatalf("posts = %+v", posts)
	}
	if r := e.onlyRow(); r.Status != "pending" || r.Attempts != 1 {
		t.Errorf("row = %+v", r)
	}
	if !strings.Contains(e.logs.String(), "notification send failed") {
		t.Errorf("logs = %s", e.logs.String())
	}
}

// Review must-fix 1: a sender whose claim went stale still posts, but its
// outcome write matches no row. That is logged (the alert's ID and event
// only) and not counted, and the newer claim is left alone.
func TestSenderStaleClaimNotCounted(t *testing.T) {
	tests := []struct {
		status  int
		outcome string
	}{
		{http.StatusOK, OutcomeSent},
		{http.StatusServiceUnavailable, OutcomeRetry},
		{http.StatusNotFound, OutcomeFailed},
	}
	for _, tt := range tests {
		t.Run(http.StatusText(tt.status), func(t *testing.T) {
			e := newEnv(t)
			e.settings(hookA)
			e.lateRun()
			ctx := context.Background()
			claim := func() db.Notification {
				t.Helper()
				rows, err := e.q.ClaimDueNotifications(ctx, db.ClaimDueNotificationsParams{
					NamespaceID: e.ns, Now: e.clock.Now(), LeaseUntil: e.clock.Now().Add(2 * time.Minute), RowLimit: 20,
				})
				if err != nil || len(rows) != 1 {
					t.Fatalf("claim = %v, %v", rows, err)
				}
				return rows[0]
			}
			stale := claim()
			e.clock.Advance(3 * time.Minute)
			claim()
			e.slack.Answer(tt.status)

			sent, err := e.sender(SenderConfig{}).send(ctx, stale)
			if err != nil || sent {
				t.Fatalf("send = %v, %v; want not sent, no error", sent, err)
			}
			if got := len(e.slack.Posts()); got != 1 {
				t.Fatalf("posts = %d, want the stale holder's one", got)
			}
			if got := e.count("run_late", tt.outcome); got != 0 {
				t.Errorf("%s count = %d, want 0", tt.outcome, got)
			}
			if r := e.onlyRow(); r.Status != "pending" || r.Attempts != 2 || r.Code.Valid {
				t.Errorf("row = %+v, want the newer claim untouched", r)
			}
			var warned bool
			for line := range strings.Lines(e.logs.String()) {
				var rec map[string]any
				if err := json.Unmarshal([]byte(line), &rec); err != nil {
					t.Fatalf("log line %q: %v", line, err)
				}
				switch rec["msg"] {
				case "notification state changed while claimed":
					warned = true
					delete(rec, "time")
					want := map[string]any{"level": "WARN", "msg": rec["msg"],
						"notification_id": stale.ID.String(), "event": "run_late"}
					if len(rec) != len(want) || rec["level"] != want["level"] ||
						rec["notification_id"] != want["notification_id"] || rec["event"] != want["event"] {
						t.Errorf("warning = %v, want only %v", rec, want)
					}
				case "notification sent", "notification refused", "notification will be retried":
					t.Errorf("logged %q for an outcome that was not recorded", rec["msg"])
				}
			}
			if !warned {
				t.Errorf("no warning in logs: %s", e.logs.String())
			}
			e.noLeaks()
		})
	}
}

func TestBackoff(t *testing.T) {
	tests := map[int32]time.Duration{
		1: 30 * time.Second, 2: time.Minute, 3: 2 * time.Minute, 4: 4 * time.Minute, 5: 8 * time.Minute,
		6: 16 * time.Minute, 7: 30 * time.Minute, 8: 30 * time.Minute, 64: 30 * time.Minute, 1000: 30 * time.Minute,
		0: 30 * time.Second,
	}
	for attempts, want := range tests {
		if got := backoff(attempts); got != want {
			t.Errorf("backoff(%d) = %v, want %v", attempts, got, want)
		}
	}
}

// coverageCalendar creates calendar name with holidays through the given
// date (nil: none) and, when used, a current schedule of a new job naming
// it.
func (e *env) coverageCalendar(name string, through *calendar.Date, used bool) db.Calendar {
	e.t.Helper()
	ctx := context.Background()
	cal, err := e.q.InsertCalendar(ctx, db.InsertCalendarParams{NamespaceID: e.ns, Name: name, WeekendDays: []int16{6, 7}})
	if err != nil {
		e.t.Fatalf("calendar: %v", err)
	}
	if through != nil {
		cal = e.setThrough(cal, *through)
	}
	if used {
		job, version := e.newJob("job-" + name)
		if _, err := e.q.PutScheduleWanted(ctx, db.PutScheduleWantedParams{
			NamespaceID: e.ns, JobID: job, JobVersionID: version, TemporalScheduleID: "sched-" + name,
			Cron: "0 7 * * *", Timezone: "UTC", Overlap: "skip", CalendarID: &cal.ID,
		}); err != nil {
			e.t.Fatalf("schedule: %v", err)
		}
	}
	return cal
}

func (e *env) setThrough(cal db.Calendar, d calendar.Date) db.Calendar {
	e.t.Helper()
	out, err := e.q.SetCalendarHolidaysThrough(context.Background(), db.SetCalendarHolidaysThroughParams{
		NamespaceID: e.ns, ID: cal.ID,
		HolidaysThrough: pgtype.Date{Time: time.Date(d.Year, d.Month, d.Day, 0, 0, 0, 0, time.UTC), Valid: true},
	})
	if err != nil {
		e.t.Fatalf("holidays through: %v", err)
	}
	return out
}

func (e *env) today() calendar.Date {
	y, m, d := e.clock.Now().UTC().Date()
	return calendar.Date{Year: y, Month: m, Day: d}
}

func (e *env) checkCoverage(s *Sender) int {
	e.t.Helper()
	n, err := s.CheckCoverageOnce(context.Background())
	if err != nil {
		e.t.Fatalf("CheckCoverageOnce: %v", err)
	}
	return n
}

// One alert per holiday list; extending the list within the window queues
// a new alert under the new key.
func TestCoverageQueuesOncePerHolidayList(t *testing.T) {
	e := newEnv(t)
	e.settings(hookA)
	through := e.today().AddDays(30)
	cal := e.coverageCalendar("de", &through, true)
	s := e.sender(SenderConfig{})

	if n := e.checkCoverage(s); n != 1 {
		t.Fatalf("first pass queued %d", n)
	}
	if n := e.checkCoverage(s); n != 0 {
		t.Fatalf("second pass queued %d", n)
	}
	wantKey := "calendar_coverage_ending:" + cal.ID.String() + ":" + through.String()
	if r := e.onlyRow(); r.Key != wantKey || r.Status != "pending" {
		t.Fatalf("row = %+v, want key %s", r, wantKey)
	}
	e.sendOnce(s)
	posts := e.slack.Posts()
	if want := "Calendar de: holidays end " + through.String() + "; runs after that ignore holidays."; len(posts) != 1 || posts[0].text != want {
		t.Fatalf("posts = %+v, want %q", posts, want)
	}
	if got := e.count(string(EventCoverageEnding), OutcomeSent); got != 1 {
		t.Errorf("sent count = %d", got)
	}

	extended := e.today().AddDays(40)
	e.setThrough(cal, extended)
	if n := e.checkCoverage(s); n != 1 {
		t.Fatalf("pass after extending queued %d", n)
	}
	rows := e.rows()
	if len(rows) != 2 || rows[1].Key != "calendar_coverage_ending:"+cal.ID.String()+":"+extended.String() {
		t.Fatalf("rows = %+v", rows)
	}
}

func TestCoverageNoHolidaysKey(t *testing.T) {
	e := newEnv(t)
	e.settings(hookA)
	cal := e.coverageCalendar("br", nil, true)
	s := e.sender(SenderConfig{})
	if n := e.checkCoverage(s); n != 1 {
		t.Fatalf("queued %d", n)
	}
	if r := e.onlyRow(); r.Key != "calendar_coverage_ending:"+cal.ID.String()+":none" {
		t.Fatalf("row = %+v", r)
	}
	e.sendOnce(s)
	if posts := e.slack.Posts(); len(posts) != 1 || posts[0].text != "Calendar br has no holidays entered; runs ignore holidays." {
		t.Fatalf("posts = %+v", posts)
	}
}

func TestCoverageIgnoresUnusedCalendars(t *testing.T) {
	tests := []struct {
		name  string
		setup func(e *env)
	}{
		{"no schedule names it", func(e *env) {
			e.settings(hookA)
			e.coverageCalendar("unused", nil, false)
		}},
		{"only a tombstone named it", func(e *env) {
			e.settings(hookA)
			e.coverageCalendar("old", nil, true)
			job, err := e.q.GetJobByName(context.Background(), db.GetJobByNameParams{NamespaceID: e.ns, Name: "job-old"})
			if err != nil {
				e.t.Fatal(err)
			}
			if _, err := e.q.TombstoneSchedule(context.Background(), db.TombstoneScheduleParams{NamespaceID: e.ns, JobID: job.ID}); err != nil {
				e.t.Fatal(err)
			}
		}},
		{"holidays far ahead", func(e *env) {
			e.settings(hookA)
			far := e.today().AddDays(200)
			e.coverageCalendar("far", &far, true)
		}},
		{"event not selected", func(e *env) {
			e.settings(hookA, "run_late", "run_failed")
			e.coverageCalendar("de", nil, true)
		}},
		{"no settings", func(e *env) {
			e.coverageCalendar("de", nil, true)
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newEnv(t)
			tt.setup(e)
			if n := e.checkCoverage(e.sender(SenderConfig{})); n != 0 {
				t.Fatalf("queued %d", n)
			}
			if rs := e.rows(); len(rs) != 0 {
				t.Fatalf("rows = %+v", rs)
			}
		})
	}
}

// Run sends and checks coverage once at start, then on its tickers, and
// returns when the context ends.
func TestSenderRunPassesAtStart(t *testing.T) {
	e := newEnv(t)
	e.settings(hookA)
	e.lateRun()
	e.coverageCalendar("de", nil, true)
	// Long tickers: both posts can only come from the passes at start.
	s := e.sender(SenderConfig{Interval: time.Hour, CoverageEvery: time.Hour})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.Run(ctx)
	}()
	deadline := time.Now().Add(10 * time.Second)
	for len(e.slack.Posts()) < 2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done
	if got := len(e.slack.Posts()); got != 2 {
		t.Fatalf("posts = %d, want the late alert and the coverage alert", got)
	}
}

func TestSenderCallsOnPassAfterSendPass(t *testing.T) {
	e := newEnv(t)
	var mu sync.Mutex
	var got []time.Duration
	s := e.sender(SenderConfig{Interval: 10 * time.Millisecond, OnPass: func(_ context.Context, d time.Duration) {
		mu.Lock()
		defer mu.Unlock()
		got = append(got, d)
	}})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); s.Run(ctx) }()
	deadline := time.Now().Add(10 * time.Second)
	for {
		mu.Lock()
		n := len(got)
		mu.Unlock()
		if n >= 2 { // the start pass and a ticked one
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("OnPass was not called after send passes")
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-done
	mu.Lock()
	defer mu.Unlock()
	for _, d := range got {
		if d != 10*time.Millisecond {
			t.Errorf("OnPass interval = %v, want 10ms", d)
		}
	}
}

func TestSenderSkipsOnPassWhenSendPassFails(t *testing.T) {
	e := newEnv(t)
	called := make(chan struct{}, 1)
	s := e.sender(SenderConfig{Interval: 10 * time.Millisecond, OnPass: func(context.Context, time.Duration) { called <- struct{}{} }})
	e.pool.Close() // every pass now fails
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	s.Run(ctx)
	select {
	case <-called:
		t.Error("OnPass was called after a failed pass")
	default:
	}
}
