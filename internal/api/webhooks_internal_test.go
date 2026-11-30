package api

import (
	"context"
	"log/slog"
	"testing"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/testdb"
)

// A job deleted after webhookAuth checked the caller, but before Deliver
// reads it, answers not_found rather than an internal error.
func TestDeliverForAJobDeletedAfterAuth(t *testing.T) {
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, testdb.New(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	q := db.New(pool)
	ns, err := q.EnsureNamespace(ctx, "team-a")
	if err != nil {
		t.Fatal(err)
	}
	if err := q.EnsureJob(ctx, db.EnsureJobParams{NamespaceID: ns.ID, Name: "digest"}); err != nil {
		t.Fatal(err)
	}
	job, err := q.GetJobByName(ctx, db.GetJobByNameParams{NamespaceID: ns.ID, Name: "digest"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.MarkJobDeleted(ctx, db.MarkJobDeletedParams{NamespaceID: ns.ID, ID: job.ID}); err != nil {
		t.Fatal(err)
	}

	s := &WebhookIngestServer{&handlers{pool: pool, q: q, logger: slog.New(slog.DiscardHandler)}}
	ctx = context.WithValue(ctx, webhookCallerKey{}, webhookCaller{NamespaceID: ns.ID, JobID: job.ID})
	_, err = s.Deliver(ctx, connect.NewRequest(&structpb.Struct{}))
	if connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("Deliver = %v, want not_found", err)
	}
}
