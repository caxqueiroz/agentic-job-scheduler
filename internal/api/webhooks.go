package api

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"regexp"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/types/known/structpb"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1/ajsv1connect"
	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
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

func webhookPath(namespace string, id uuid.UUID) string {
	return WebhookPathPrefix + namespace + "/" + id.String()
}

func webhookToProto(namespace, jobName string, w db.JobWebhook) *ajsv1.Webhook {
	return &ajsv1.Webhook{
		Id:         w.ID.String(),
		JobName:    jobName,
		Path:       webhookPath(namespace, w.ID),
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

// CreateWebhook gives a job a new webhook and secret, revoking the old one.
func (s *WebhookServer) CreateWebhook(ctx context.Context, req *connect.Request[ajsv1.CreateWebhookRequest]) (*connect.Response[ajsv1.CreateWebhookResponse], error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	j, err := s.job(ctx, p.NamespaceID, req.Msg.GetJobName())
	if err != nil {
		return nil, err
	}
	secret, hash, err := newWebhookSecret()
	if err != nil {
		return nil, s.internalError(ctx, "generate webhook secret failed", err)
	}
	var w db.JobWebhook
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := db.New(tx)
		if _, err := q.RevokeJobWebhooks(ctx, db.RevokeJobWebhooksParams{NamespaceID: p.NamespaceID, JobID: j.ID}); err != nil {
			return fmt.Errorf("revoke webhooks: %w", err)
		}
		w, err = q.InsertJobWebhook(ctx, db.InsertJobWebhookParams{NamespaceID: p.NamespaceID, JobID: j.ID, SecretHash: hash})
		if err != nil {
			return fmt.Errorf("insert webhook: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, s.internalError(ctx, "create webhook failed", err)
	}
	s.logger.InfoContext(ctx, "webhook created", "namespace_id", p.NamespaceID.String(), "job", j.Name, "webhook_id", w.ID.String())
	return connect.NewResponse(&ajsv1.CreateWebhookResponse{
		Webhook: webhookToProto(p.NamespaceName, j.Name, w),
		Secret:  secret,
	}), nil
}

// GetWebhook returns a job's webhook.
func (s *WebhookServer) GetWebhook(ctx context.Context, req *connect.Request[ajsv1.GetWebhookRequest]) (*connect.Response[ajsv1.GetWebhookResponse], error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	j, err := s.job(ctx, p.NamespaceID, req.Msg.GetJobName())
	if err != nil {
		return nil, err
	}
	w, err := s.q.GetActiveJobWebhook(ctx, db.GetActiveJobWebhookParams{NamespaceID: p.NamespaceID, JobID: j.ID})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, notFound("webhook")
	}
	if err != nil {
		return nil, s.internalError(ctx, "get webhook failed", err)
	}
	return connect.NewResponse(&ajsv1.GetWebhookResponse{Webhook: webhookToProto(p.NamespaceName, j.Name, w)}), nil
}

// DeleteWebhook revokes a job's webhook.
func (s *WebhookServer) DeleteWebhook(ctx context.Context, req *connect.Request[ajsv1.DeleteWebhookRequest]) (*connect.Response[ajsv1.DeleteWebhookResponse], error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	j, err := s.job(ctx, p.NamespaceID, req.Msg.GetJobName())
	if err != nil {
		return nil, err
	}
	n, err := s.q.RevokeJobWebhooks(ctx, db.RevokeJobWebhooksParams{NamespaceID: p.NamespaceID, JobID: j.ID})
	if err != nil {
		return nil, s.internalError(ctx, "delete webhook failed", err)
	}
	if n == 0 {
		return nil, notFound("webhook")
	}
	s.logger.InfoContext(ctx, "webhook deleted", "namespace_id", p.NamespaceID.String(), "job", j.Name)
	return connect.NewResponse(&ajsv1.DeleteWebhookResponse{}), nil
}

// webhookCaller is who a checked webhook call acts for.
type webhookCaller struct {
	NamespaceID uuid.UUID
	JobID       uuid.UUID
	WebhookID   uuid.UUID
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

// webhookAuth checks a webhook call before its body is read: the namespace
// and webhook ID in the headers must name a webhook that is not revoked, and
// the secret must match. The webhook is looked up by namespace and ID
// together, so an ID of another namespace is never found.
func (h *handlers) webhookAuth(next http.Handler) http.Handler {
	ew := connect.NewErrorWriter()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		c, err := h.checkWebhook(ctx, r.Header)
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

func (h *handlers) checkWebhook(ctx context.Context, hdr http.Header) (webhookCaller, error) {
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
	sum := sha256.Sum256([]byte(secret))
	if subtle.ConstantTimeCompare(sum[:], row.SecretHash) != 1 {
		return webhookCaller{}, refused
	}
	if err := h.q.TouchJobWebhook(ctx, db.TouchJobWebhookParams{NamespaceID: row.NamespaceID, ID: row.ID}); err != nil {
		h.logger.WarnContext(ctx, "record webhook use failed", "error", err)
	}
	return webhookCaller{NamespaceID: row.NamespaceID, JobID: row.JobID, WebhookID: row.ID}, nil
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
