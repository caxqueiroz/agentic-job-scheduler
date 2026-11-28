package runs_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/runs"
)

// fakeEventStore records the order of store calls. waitsAfterInsert are
// indexed by the "orchestrator" right after the event is inserted, so the
// listing finds them only if it happens after the insert.
type fakeEventStore struct {
	calls            []string
	eventID          uuid.UUID
	receivedAt       time.Time
	waits            []db.ListOpenEventWaitsRow
	waitsAfterInsert []db.ListOpenEventWaitsRow
	inserted         db.InsertJobEventParams
	listed           db.ListOpenEventWaitsParams
}

func (f *fakeEventStore) InsertJobEvent(_ context.Context, arg db.InsertJobEventParams) (db.InsertJobEventRow, error) {
	f.calls = append(f.calls, "insert")
	f.inserted = arg
	f.waits = append(f.waits, f.waitsAfterInsert...)
	return db.InsertJobEventRow{ID: f.eventID, ReceivedAt: f.receivedAt}, nil
}

func (f *fakeEventStore) ListOpenEventWaits(_ context.Context, arg db.ListOpenEventWaitsParams) ([]db.ListOpenEventWaitsRow, error) {
	f.calls = append(f.calls, "list")
	f.listed = arg
	return slices.Clone(f.waits), nil
}

// eventLauncher records signals; workflows not in live answer ErrNotFound.
type eventLauncher struct {
	runs.Launcher
	calls   *[]string
	live    map[string]bool
	signals map[string]runs.EventSignal
	err     map[string]error
}

func (l *eventLauncher) SignalEvent(_ context.Context, wf string, sig runs.EventSignal) error {
	if l.calls != nil {
		*l.calls = append(*l.calls, "signal:"+wf)
	}
	if err := l.err[wf]; err != nil {
		return err
	}
	if !l.live[wf] {
		return runs.ErrNotFound
	}
	l.signals[wf] = sig
	return nil
}

func newEventService(store *fakeEventStore, l *eventLauncher) *runs.Service {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return runs.NewService(nil, l, logger, runs.Config{}).WithEventStore(store)
}

func wait(run uuid.UUID, wf string) db.ListOpenEventWaitsRow {
	return db.ListOpenEventWaitsRow{RunID: run, TaskID: "close", WorkflowID: wf}
}

func TestDeliverEventInterleaving(t *testing.T) {
	runA, runB := uuid.New(), uuid.New()
	store := &fakeEventStore{
		eventID:          uuid.New(),
		receivedAt:       time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC),
		waits:            []db.ListOpenEventWaitsRow{wait(runA, "wf-a")},
		waitsAfterInsert: []db.ListOpenEventWaitsRow{wait(runB, "wf-b")},
	}
	var calls []string
	l := &eventLauncher{calls: &calls, live: map[string]bool{"wf-a": true, "wf-b": true}, signals: map[string]runs.EventSignal{}}
	svc := newEventService(store, l)
	ns, job := uuid.New(), uuid.New()

	got, err := svc.DeliverEvent(context.Background(), ns, job, "month_end_close", json.RawMessage(`{"ok":true}`), "api", nil)
	if err != nil {
		t.Fatalf("DeliverEvent: %v", err)
	}
	if want := []string{"insert", "list"}; !slices.Equal(store.calls, want) {
		t.Fatalf("store calls %v, want %v", store.calls, want)
	}
	// The wait indexed between the insert and the listing is signalled,
	// and every signal follows the listing.
	if want := []string{"signal:wf-a", "signal:wf-b"}; !slices.Equal(calls, want) {
		t.Fatalf("signals %v, want %v", calls, want)
	}
	if want := []uuid.UUID{runA, runB}; !slices.Equal(got.DeliveredTo, want) {
		t.Fatalf("delivered to %v, want %v", got.DeliveredTo, want)
	}
	if got.ID != store.eventID || !got.ReceivedAt.Equal(store.receivedAt) {
		t.Fatalf("delivered event %+v", got)
	}
	sig := l.signals["wf-b"]
	if sig.EventID != store.eventID.String() || sig.Name != "month_end_close" || !sig.ReceivedAt.Equal(store.receivedAt) ||
		string(sig.Body) != `{"ok":true}` {
		t.Fatalf("signal %+v", sig)
	}
	if store.inserted.NamespaceID != ns || store.inserted.JobID != job || store.inserted.Source != "api" ||
		store.inserted.SentByTokenID != nil || string(store.inserted.Body) != `{"ok":true}` {
		t.Fatalf("inserted %+v", store.inserted)
	}
	if store.listed.NamespaceID != ns || store.listed.JobID != job || store.listed.Name != "month_end_close" {
		t.Fatalf("listed %+v", store.listed)
	}
}

func TestDeliverEventTwoRuns(t *testing.T) {
	runA, runB := uuid.New(), uuid.New()
	store := &fakeEventStore{eventID: uuid.New(), waits: []db.ListOpenEventWaitsRow{wait(runA, "wf-a"), wait(runB, "wf-b")}}
	l := &eventLauncher{live: map[string]bool{"wf-a": true, "wf-b": true}, signals: map[string]runs.EventSignal{}}
	svc := newEventService(store, l)

	got, err := svc.DeliverEvent(context.Background(), uuid.New(), uuid.New(), "month_end_close", nil, "api", nil)
	if err != nil {
		t.Fatalf("DeliverEvent: %v", err)
	}
	if want := []uuid.UUID{runA, runB}; !slices.Equal(got.DeliveredTo, want) {
		t.Fatalf("delivered to %v, want %v", got.DeliveredTo, want)
	}
	if len(l.signals) != 2 {
		t.Fatalf("signals %v", l.signals)
	}
	if string(l.signals["wf-a"].Body) != "null" || string(store.inserted.Body) != "null" {
		t.Fatalf("an empty body must be null: %q / %q", l.signals["wf-a"].Body, store.inserted.Body)
	}
}

func TestDeliverEventSkipsFinishedRun(t *testing.T) {
	runA, gone := uuid.New(), uuid.New()
	store := &fakeEventStore{eventID: uuid.New(), waits: []db.ListOpenEventWaitsRow{wait(gone, "wf-gone"), wait(runA, "wf-a")}}
	l := &eventLauncher{live: map[string]bool{"wf-a": true}, signals: map[string]runs.EventSignal{}}
	svc := newEventService(store, l)

	got, err := svc.DeliverEvent(context.Background(), uuid.New(), uuid.New(), "month_end_close", json.RawMessage(`1`), "webhook", nil)
	if err != nil {
		t.Fatalf("DeliverEvent: %v", err)
	}
	if want := []uuid.UUID{runA}; !slices.Equal(got.DeliveredTo, want) {
		t.Fatalf("delivered to %v, want %v", got.DeliveredTo, want)
	}
}

func TestDeliverEventSignalFailure(t *testing.T) {
	runA, broken, runC := uuid.New(), uuid.New(), uuid.New()
	store := &fakeEventStore{eventID: uuid.New(), waits: []db.ListOpenEventWaitsRow{
		wait(runA, "wf-a"), wait(broken, "wf-broken"), wait(runC, "wf-c"),
	}}
	l := &eventLauncher{
		live:    map[string]bool{"wf-a": true, "wf-c": true},
		signals: map[string]runs.EventSignal{},
		err:     map[string]error{"wf-broken": errors.New("temporal unavailable")},
	}
	svc := newEventService(store, l)

	got, err := svc.DeliverEvent(context.Background(), uuid.New(), uuid.New(), "month_end_close", json.RawMessage(`1`), "api", nil)
	if !errors.Is(err, runs.ErrEventNotDelivered) {
		t.Fatalf("err = %v, want ErrEventNotDelivered", err)
	}
	var nd *runs.EventNotDeliveredError
	if !errors.As(err, &nd) || nd.Failed != 1 {
		t.Fatalf("err = %#v", err)
	}
	// Every other wait is still signalled, and the event is reported.
	if want := []uuid.UUID{runA, runC}; !slices.Equal(got.DeliveredTo, want) {
		t.Fatalf("delivered to %v, want %v", got.DeliveredTo, want)
	}
	if got.ID != store.eventID {
		t.Fatalf("event %+v", got)
	}
}

func TestDeliverEventBodyLimit(t *testing.T) {
	tests := []struct {
		name string
		size int
		ok   bool
	}{
		{"at the limit", runs.MaxEventBodyBytes, true},
		{"over the limit", runs.MaxEventBodyBytes + 1, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			store := &fakeEventStore{eventID: uuid.New()}
			svc := newEventService(store, &eventLauncher{})
			body := json.RawMessage(`"` + strings.Repeat("x", tc.size-2) + `"`)
			_, err := svc.DeliverEvent(context.Background(), uuid.New(), uuid.New(), "e", body, "api", nil)
			if tc.ok != (err == nil) || (!tc.ok && !errors.Is(err, runs.ErrEventTooLarge)) {
				t.Fatalf("err = %v", err)
			}
			if !tc.ok && len(store.calls) != 0 {
				t.Fatalf("a too large event was stored: %v", store.calls)
			}
		})
	}
}
