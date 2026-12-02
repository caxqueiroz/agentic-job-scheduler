package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"google.golang.org/protobuf/types/known/structpb"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1/ajsv1connect"
	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/jobspec"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/runs"
)

// Webhook request headers.
const (
	HeaderWebhookSecret    = "Ajs-Webhook-Secret"
	HeaderWebhookNamespace = "Ajs-Webhook-Namespace"
	HeaderWebhookID        = "Ajs-Webhook-Id"
)

// WebhookPathPrefix starts every webhook URL path:
// /webhooks/v1/{namespace}/{webhook_id}.
const WebhookPathPrefix = "/webhooks/v1/"

const (
	webhookSecretPrefix = "ajsw_"
	webhookSecretBytes  = 32
)

// namespaceNameRE matches the CHECK constraint on namespaces.name.
var namespaceNameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

// errWebhookAuth is the one answer to every failed webhook check, so a
// caller learns nothing about which part was wrong.
var errWebhookAuth = errors.New("unknown webhook or wrong secret")

// WebhookServer implements ajs.v1.WebhookService.
type WebhookServer struct{ *handlers }

var _ ajsv1connect.WebhookServiceHandler = (*WebhookServer)(nil)

// webhookPath is the URL path of a webhook; event webhooks live under
// /webhooks/v1/{namespace}/events/.
func webhookPath(namespace string, id uuid.UUID, event pgtype.Text) string {
	if event.Valid {
		return WebhookPathPrefix + namespace + "/events/" + id.String()
	}
	return WebhookPathPrefix + namespace + "/" + id.String()
}

func webhookToProto(namespace, jobName string, w db.JobWebhook) *ajsv1.Webhook {
	return &ajsv1.Webhook{
		Id:         w.ID.String(),
		JobName:    jobName,
		Path:       webhookPath(namespace, w.ID, w.EventName),
		EventName:  w.EventName.String,
		CreatedAt:  ts(w.CreatedAt),
		LastUsedAt: optTS(w.LastUsedAt),
	}
}

func newWebhookSecret() (string, []byte, error) {
	b := make([]byte, webhookSecretBytes)
	if _, err := rand.Read(b); err != nil {
		return "", nil, fmt.Errorf("read random bytes: %w", err)
	}
	secret := webhookSecretPrefix + base64.RawURLEncoding.EncodeToString(b)
	sum := sha256.Sum256([]byte(secret))
	return secret, sum[:], nil
}

// eventNameArg checks an event webhook's event name.
func eventNameArg(name string) (pgtype.Text, error) {
	if !jobspec.EventNameRE.MatchString(name) {
		return pgtype.Text{}, invalidArgument("event name %q must match %s", name, jobspec.EventNameRE)
	}
	return pgtype.Text{String: name, Valid: true}, nil
}

// createWebhook gives a job a new webhook and secret, revoking the old one of
// the same kind: the run webhook when event is null, else that event's.
func (s *WebhookServer) createWebhook(ctx context.Context, jobName string, event pgtype.Text) (*ajsv1.Webhook, string, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, "", err
	}
	j, err := s.job(ctx, p.NamespaceID, jobName)
	if err != nil {
		return nil, "", err
	}
	secret, hash, err := newWebhookSecret()
	if err != nil {
		return nil, "", s.internalError(ctx, "generate webhook secret failed", err)
	}
	var w db.JobWebhook
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := db.New(tx)
		if _, err := q.RevokeJobWebhooks(ctx, db.RevokeJobWebhooksParams{NamespaceID: p.NamespaceID, JobID: j.ID, EventName: event}); err != nil {
			return fmt.Errorf("revoke webhooks: %w", err)
		}
		w, err = q.InsertJobWebhook(ctx, db.InsertJobWebhookParams{NamespaceID: p.NamespaceID, JobID: j.ID, SecretHash: hash, EventName: event})
		if err != nil {
			return fmt.Errorf("insert webhook: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, "", s.internalError(ctx, "create webhook failed", err)
	}
	s.logger.InfoContext(ctx, "webhook created", "namespace_id", p.NamespaceID.String(), "job", j.Name, "event", w.EventName.String, "webhook_id", w.ID.String())
	return webhookToProto(p.NamespaceName, j.Name, w), secret, nil
}

// getWebhook returns a job's active webhook of one kind.
func (s *WebhookServer) getWebhook(ctx context.Context, jobName string, event pgtype.Text) (*ajsv1.Webhook, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	j, err := s.job(ctx, p.NamespaceID, jobName)
	if err != nil {
		return nil, err
	}
	w, err := s.q.GetActiveJobWebhook(ctx, db.GetActiveJobWebhookParams{NamespaceID: p.NamespaceID, JobID: j.ID, EventName: event})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, notFound("webhook")
	}
	if err != nil {
		return nil, s.internalError(ctx, "get webhook failed", err)
	}
	return webhookToProto(p.NamespaceName, j.Name, w), nil
}

// deleteWebhook revokes a job's webhook of one kind.
func (s *WebhookServer) deleteWebhook(ctx context.Context, jobName string, event pgtype.Text) error {
	p, err := principal(ctx)
	if err != nil {
		return err
	}
	j, err := s.job(ctx, p.NamespaceID, jobName)
	if err != nil {
		return err
	}
	n, err := s.q.RevokeJobWebhooks(ctx, db.RevokeJobWebhooksParams{NamespaceID: p.NamespaceID, JobID: j.ID, EventName: event})
	if err != nil {
		return s.internalError(ctx, "delete webhook failed", err)
	}
	if n == 0 {
		return notFound("webhook")
	}
	s.logger.InfoContext(ctx, "webhook deleted", "namespace_id", p.NamespaceID.String(), "job", j.Name, "event", event.String)
	return nil
}

// CreateWebhook gives a job a new webhook and secret, revoking the old one.
func (s *WebhookServer) CreateWebhook(ctx context.Context, req *connect.Request[ajsv1.CreateWebhookRequest]) (*connect.Response[ajsv1.CreateWebhookResponse], error) {
	w, secret, err := s.createWebhook(ctx, req.Msg.GetJobName(), pgtype.Text{})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&ajsv1.CreateWebhookResponse{Webhook: w, Secret: secret}), nil
}

// GetWebhook returns a job's webhook.
func (s *WebhookServer) GetWebhook(ctx context.Context, req *connect.Request[ajsv1.GetWebhookRequest]) (*connect.Response[ajsv1.GetWebhookResponse], error) {
	w, err := s.getWebhook(ctx, req.Msg.GetJobName(), pgtype.Text{})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&ajsv1.GetWebhookResponse{Webhook: w}), nil
}

// DeleteWebhook revokes a job's webhook.
func (s *WebhookServer) DeleteWebhook(ctx context.Context, req *connect.Request[ajsv1.DeleteWebhookRequest]) (*connect.Response[ajsv1.DeleteWebhookResponse], error) {
	if err := s.deleteWebhook(ctx, req.Msg.GetJobName(), pgtype.Text{}); err != nil {
		return nil, err
	}
	return connect.NewResponse(&ajsv1.DeleteWebhookResponse{}), nil
}

// CreateEventWebhook gives a job's event a new webhook and secret, revoking
// the event's old one.
func (s *WebhookServer) CreateEventWebhook(ctx context.Context, req *connect.Request[ajsv1.CreateEventWebhookRequest]) (*connect.Response[ajsv1.CreateEventWebhookResponse], error) {
	event, err := eventNameArg(req.Msg.GetEventName())
	if err != nil {
		return nil, err
	}
	w, secret, err := s.createWebhook(ctx, req.Msg.GetJobName(), event)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&ajsv1.CreateEventWebhookResponse{Webhook: w, Secret: secret}), nil
}

// GetEventWebhook returns the webhook of a job's event.
func (s *WebhookServer) GetEventWebhook(ctx context.Context, req *connect.Request[ajsv1.GetEventWebhookRequest]) (*connect.Response[ajsv1.GetEventWebhookResponse], error) {
	event, err := eventNameArg(req.Msg.GetEventName())
	if err != nil {
		return nil, err
	}
	w, err := s.getWebhook(ctx, req.Msg.GetJobName(), event)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&ajsv1.GetEventWebhookResponse{Webhook: w}), nil
}

// ListWebhooks lists a job's active webhooks: the run webhook first, then the
// event webhooks by event name. With an empty job_name it lists the active
// webhooks of every job in the namespace, by job name first. No secret is
// stored or returned.
func (s *WebhookServer) ListWebhooks(ctx context.Context, req *connect.Request[ajsv1.ListWebhooksRequest]) (*connect.Response[ajsv1.ListWebhooksResponse], error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	if req.Msg.GetJobName() == "" {
		all, err := s.q.ListActiveNamespaceWebhooks(ctx, p.NamespaceID)
		if err != nil {
			return nil, s.internalError(ctx, "list webhooks failed", err)
		}
		out := make([]*ajsv1.Webhook, 0, len(all))
		for _, r := range all {
			out = append(out, webhookToProto(p.NamespaceName, r.JobName, db.JobWebhook{
				ID: r.ID, NamespaceID: r.NamespaceID, JobID: r.JobID, SecretHash: r.SecretHash,
				EventName: r.EventName, CreatedAt: r.CreatedAt, LastUsedAt: r.LastUsedAt, RevokedAt: r.RevokedAt,
			}))
		}
		return connect.NewResponse(&ajsv1.ListWebhooksResponse{Webhooks: out}), nil
	}
	j, err := s.job(ctx, p.NamespaceID, req.Msg.GetJobName())
	if err != nil {
		return nil, err
	}
	rows, err := s.q.ListActiveJobWebhooks(ctx, db.ListActiveJobWebhooksParams{NamespaceID: p.NamespaceID, JobID: j.ID})
	if err != nil {
		return nil, s.internalError(ctx, "list webhooks failed", err)
	}
	out := make([]*ajsv1.Webhook, 0, len(rows))
	for _, w := range rows {
		out = append(out, webhookToProto(p.NamespaceName, j.Name, w))
	}
	return connect.NewResponse(&ajsv1.ListWebhooksResponse{Webhooks: out}), nil
}

// DeleteEventWebhook revokes the webhook of a job's event.
func (s *WebhookServer) DeleteEventWebhook(ctx context.Context, req *connect.Request[ajsv1.DeleteEventWebhookRequest]) (*connect.Response[ajsv1.DeleteEventWebhookResponse], error) {
	event, err := eventNameArg(req.Msg.GetEventName())
	if err != nil {
		return nil, err
	}
	if err := s.deleteWebhook(ctx, req.Msg.GetJobName(), event); err != nil {
		return nil, err
	}
	return connect.NewResponse(&ajsv1.DeleteEventWebhookResponse{}), nil
}

// webhookCaller is who a checked webhook call acts for.
type webhookCaller struct {
	NamespaceID uuid.UUID
	JobID       uuid.UUID
	WebhookID   uuid.UUID
	// EventName is set for an event webhook.
	EventName string
}

type webhookCallerKey struct{}

// WebhookIngestServer implements ajs.v1.WebhookIngestService.
type WebhookIngestServer struct{ *handlers }

var _ ajsv1connect.WebhookIngestServiceHandler = (*WebhookIngestServer)(nil)

// Deliver starts a run of the webhook's job with the request as inputs.
// webhookAuth has checked the caller before the body was read.
func (s *WebhookIngestServer) Deliver(ctx context.Context, req *connect.Request[structpb.Struct]) (*connect.Response[ajsv1.DeliverResponse], error) {
	c, ok := ctx.Value(webhookCallerKey{}).(webhookCaller)
	if !ok {
		return nil, connect.NewError(connect.CodeInternal, errors.New("no webhook caller"))
	}
	j, err := s.q.GetJobByID(ctx, db.GetJobByIDParams{NamespaceID: c.NamespaceID, ID: c.JobID})
	if errors.Is(err, pgx.ErrNoRows) {
		// The job was deleted after webhookAuth checked the caller.
		return nil, notFound("job")
	}
	if err != nil {
		return nil, s.internalError(ctx, "get webhook job failed", err)
	}
	v, err := s.jobVersion(ctx, j, 0)
	if err != nil {
		return nil, err
	}
	run, err := s.startRun(ctx, c.NamespaceID, j, v, req.Msg.AsMap(), runs.TriggerWebhook)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&ajsv1.DeliverResponse{RunId: run.ID.String()}), nil
}

// DeliverEvent stores an event for the webhook's job and event name and
// signals the runs waiting for it. webhookAuth has checked the caller before
// the body was read. The body is never logged.
func (s *WebhookIngestServer) DeliverEvent(ctx context.Context, req *connect.Request[structpb.Value]) (*connect.Response[ajsv1.DeliverEventResponse], error) {
	c, ok := ctx.Value(webhookCallerKey{}).(webhookCaller)
	if !ok {
		return nil, connect.NewError(connect.CodeInternal, errors.New("no webhook caller"))
	}
	body, err := marshalEventBody(req.Msg)
	if err != nil {
		return nil, invalidArgument("event body is not valid JSON")
	}
	got, err := s.runs.DeliverEvent(ctx, c.NamespaceID, c.JobID, c.EventName, body, "webhook", nil)
	if err != nil {
		return nil, s.eventDeliveryError(ctx, got, err)
	}
	delivered := make([]string, 0, len(got.DeliveredTo))
	for _, id := range got.DeliveredTo {
		delivered = append(delivered, id.String())
	}
	return connect.NewResponse(&ajsv1.DeliverEventResponse{EventId: got.ID.String(), DeliveredTo: delivered}), nil
}

// webhookAuth checks a webhook call before its body is read: the namespace
// and webhook ID in the headers must name a webhook that is not revoked, and
// the secret must match. The webhook is looked up by namespace and ID
// together, so an ID of another namespace is never found.
func (h *handlers) webhookAuth(next http.Handler) http.Handler {
	ew := connect.NewErrorWriter()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		c, err := h.checkWebhook(ctx, r.Header, r.URL.Path == ajsv1connect.WebhookIngestServiceDeliverEventProcedure)
		if err != nil {
			if connect.CodeOf(err) == connect.CodeUnauthenticated {
				h.logger.InfoContext(ctx, "webhook call refused")
			}
			_ = ew.Write(w, r, err)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(ctx, webhookCallerKey{}, c)))
	})
}

// checkWebhook also requires the webhook to be of the kind the route serves:
// an event webhook on the events route, a run webhook on the others.
func (h *handlers) checkWebhook(ctx context.Context, hdr http.Header, wantEvent bool) (webhookCaller, error) {
	refused := connect.NewError(connect.CodeUnauthenticated, errWebhookAuth)
	ns := hdr.Get(HeaderWebhookNamespace)
	id, err := uuid.Parse(hdr.Get(HeaderWebhookID))
	secret := hdr.Get(HeaderWebhookSecret)
	if err != nil || !namespaceNameRE.MatchString(ns) || secret == "" {
		return webhookCaller{}, refused
	}
	row, err := h.q.GetWebhookForDelivery(ctx, db.GetWebhookForDeliveryParams{NamespaceName: ns, ID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return webhookCaller{}, refused
	}
	if err != nil {
		return webhookCaller{}, h.internalError(ctx, "look up webhook failed", err)
	}
	if row.EventName.Valid != wantEvent {
		return webhookCaller{}, refused
	}
	sum := sha256.Sum256([]byte(secret))
	if subtle.ConstantTimeCompare(sum[:], row.SecretHash) != 1 {
		return webhookCaller{}, refused
	}
	if err := h.q.TouchJobWebhook(ctx, db.TouchJobWebhookParams{NamespaceID: row.NamespaceID, ID: row.ID}); err != nil {
		h.logger.WarnContext(ctx, "record webhook use failed", "error", err)
	}
	return webhookCaller{NamespaceID: row.NamespaceID, JobID: row.JobID, WebhookID: row.ID, EventName: row.EventName.String}, nil
}

// webhookAlias serves POST /webhooks/v1/{namespace}/{webhook_id}: it moves
// the namespace and ID from the path to headers (replacing any the client
// sent) and hands the request to the Deliver RPC.
func webhookAlias(ingest http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r2 := r.Clone(r.Context())
		r2.Header.Set(HeaderWebhookNamespace, r.PathValue("namespace"))
		r2.Header.Set(HeaderWebhookID, r.PathValue("webhook_id"))
		r2.URL.Path = ajsv1connect.WebhookIngestServiceDeliverProcedure
		r2.URL.RawPath = ""
		ingest.ServeHTTP(w, r2)
	})
}

// eventWebhookAlias serves POST /webhooks/v1/{namespace}/events/{webhook_id}
// like webhookAlias, for the DeliverEvent RPC. An empty body becomes the JSON
// value null.
func eventWebhookAlias(ingest http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r2 := r.Clone(r.Context())
		r2.Header.Set(HeaderWebhookNamespace, r.PathValue("namespace"))
		r2.Header.Set(HeaderWebhookID, r.PathValue("webhook_id"))
		r2.URL.Path = ajsv1connect.WebhookIngestServiceDeliverEventProcedure
		r2.URL.RawPath = ""
		empty := r.ContentLength == 0
		if !empty && r.ContentLength < 0 && r.Body != nil {
			// A chunked body: read one byte to see whether it is empty.
			var first [1]byte
			n, err := io.ReadFull(r.Body, first[:])
			if n == 0 && err != nil {
				empty = errors.Is(err, io.EOF)
			} else {
				r2.Body = struct {
					io.Reader
					io.Closer
				}{io.MultiReader(bytes.NewReader(first[:n]), r.Body), r.Body}
			}
		}
		if empty {
			r2.Body = io.NopCloser(strings.NewReader("null"))
			r2.ContentLength = int64(len("null"))
			r2.Header.Set("Content-Type", "application/json")
		}
		ingest.ServeHTTP(w, r2)
	})
}
