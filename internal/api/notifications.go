package api

import (
	"context"
	"errors"
	"fmt"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1/ajsv1connect"
	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/notify"
)

// NotificationServer implements ajs.v1.NotificationService. The webhook URL
// is sealed with the namespace ID as additional data, so a sealed URL copied
// to another namespace's row does not open. It never reaches a response, a
// log line or an error.
type NotificationServer struct{ *handlers }

var _ ajsv1connect.NotificationServiceHandler = (*NotificationServer)(nil)

func noSecretKey() error {
	return connect.NewError(connect.CodeFailedPrecondition, errors.New("alerts need AJS_SECRET_KEY on the API"))
}

// alertEvents validates event names and returns them without duplicates,
// in the order given. Empty means every event.
func alertEvents(in []string) ([]string, error) {
	if len(in) == 0 {
		in = make([]string, 0, len(notify.AllEvents))
		for _, e := range notify.AllEvents {
			in = append(in, string(e))
		}
	}
	out := make([]string, 0, len(in))
	seen := make(map[notify.Event]bool, len(in))
	for _, s := range in {
		e, err := notify.ParseEvent(s)
		if err != nil {
			return nil, invalidArgument("events: %v", err)
		}
		if !seen[e] {
			seen[e] = true
			out = append(out, string(e))
		}
	}
	return out, nil
}

// alertJobs checks that every name is a job of the namespace and returns
// the names without duplicates, in the order given (never nil: the column
// is NOT NULL).
func (h *handlers) alertJobs(ctx context.Context, nsID uuid.UUID, in []string) ([]string, error) {
	out := make([]string, 0, len(in))
	seen := make(map[string]bool, len(in))
	for _, name := range in {
		if seen[name] {
			continue
		}
		seen[name] = true
		if validJobName(name) != nil {
			return nil, invalidArgument("unknown job %q", name)
		}
		_, err := h.q.GetJobByName(ctx, db.GetJobByNameParams{NamespaceID: nsID, Name: name})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, invalidArgument("unknown job %s", name)
		}
		if err != nil {
			return nil, h.internalError(ctx, "get job failed", err)
		}
		out = append(out, name)
	}
	return out, nil
}

func notificationSettingsToProto(s db.NotificationSetting) *ajsv1.NotificationSettings {
	return &ajsv1.NotificationSettings{
		SlackSet:  true,
		SlackHost: s.SlackHost,
		Events:    s.Events,
		Jobs:      s.Jobs,
		UpdatedAt: ts(s.UpdatedAt),
	}
}

// SetSlackWebhook stores the webhook URL, sealed, and the alerts to send.
func (s *NotificationServer) SetSlackWebhook(ctx context.Context, req *connect.Request[ajsv1.SetSlackWebhookRequest]) (*connect.Response[ajsv1.SetSlackWebhookResponse], error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	if s.secretKey == nil {
		return nil, noSecretKey()
	}
	host, err := notify.CheckSlackURL(req.Msg.GetUrl())
	if err != nil {
		return nil, invalidArgument("%v", err)
	}
	events, err := alertEvents(req.Msg.GetEvents())
	if err != nil {
		return nil, err
	}
	jobs, err := s.alertJobs(ctx, p.NamespaceID, req.Msg.GetJobs())
	if err != nil {
		return nil, err
	}
	row, err := s.q.UpsertNotificationSettings(ctx, db.UpsertNotificationSettingsParams{
		NamespaceID:    p.NamespaceID,
		SlackUrlSealed: s.secretKey.Seal([]byte(req.Msg.GetUrl()), notify.WebhookAAD(p.NamespaceID)),
		SlackHost:      host,
		Events:         events,
		Jobs:           jobs,
	})
	if err != nil {
		return nil, s.internalError(ctx, "set slack webhook failed", err)
	}
	s.logger.InfoContext(ctx, "slack webhook set", "namespace_id", p.NamespaceID.String(),
		"events", events, "jobs", len(jobs))
	return connect.NewResponse(&ajsv1.SetSlackWebhookResponse{Settings: notificationSettingsToProto(row)}), nil
}

// GetNotificationSettings returns the settings without the URL; slack_set
// is false when none are stored.
func (s *NotificationServer) GetNotificationSettings(ctx context.Context, _ *connect.Request[ajsv1.GetNotificationSettingsRequest]) (*connect.Response[ajsv1.GetNotificationSettingsResponse], error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	row, err := s.q.GetNotificationSettings(ctx, p.NamespaceID)
	if errors.Is(err, pgx.ErrNoRows) {
		return connect.NewResponse(&ajsv1.GetNotificationSettingsResponse{Settings: &ajsv1.NotificationSettings{}}), nil
	}
	if err != nil {
		return nil, s.internalError(ctx, "get notification settings failed", err)
	}
	return connect.NewResponse(&ajsv1.GetNotificationSettingsResponse{Settings: notificationSettingsToProto(row)}), nil
}

// DeleteSlackWebhook deletes the settings and drops the alerts not yet
// sent, in one transaction. With no settings it is not_found, after
// dropping any pending alert left behind.
func (s *NotificationServer) DeleteSlackWebhook(ctx context.Context, _ *connect.Request[ajsv1.DeleteSlackWebhookRequest]) (*connect.Response[ajsv1.DeleteSlackWebhookResponse], error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	var deleted, dropped int64
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := db.New(tx)
		var err error
		if deleted, err = q.DeleteNotificationSettings(ctx, p.NamespaceID); err != nil {
			return fmt.Errorf("delete settings: %w", err)
		}
		if dropped, err = q.DropPendingNotifications(ctx, p.NamespaceID); err != nil {
			return fmt.Errorf("drop pending notifications: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, s.internalError(ctx, "delete slack webhook failed", err)
	}
	if deleted == 0 {
		return nil, notFound("slack webhook")
	}
	s.logger.InfoContext(ctx, "slack webhook deleted", "namespace_id", p.NamespaceID.String(), "dropped", dropped)
	return connect.NewResponse(&ajsv1.DeleteSlackWebhookResponse{}), nil
}

// SendTestNotification posts a test alert to the stored webhook now.
func (s *NotificationServer) SendTestNotification(ctx context.Context, _ *connect.Request[ajsv1.SendTestNotificationRequest]) (*connect.Response[ajsv1.SendTestNotificationResponse], error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	if s.secretKey == nil {
		return nil, noSecretKey()
	}
	row, err := s.q.GetNotificationSettings(ctx, p.NamespaceID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("no Slack webhook is set"))
	}
	if err != nil {
		return nil, s.internalError(ctx, "get notification settings failed", err)
	}
	url, err := s.secretKey.Open(row.SlackUrlSealed, notify.WebhookAAD(p.NamespaceID))
	if err != nil {
		s.logger.WarnContext(ctx, "cannot open the slack webhook", "namespace_id", p.NamespaceID.String())
		return nil, connect.NewError(connect.CodeFailedPrecondition,
			errors.New("the stored Slack webhook cannot be opened with this AJS_SECRET_KEY; set it again"))
	}
	status, err := s.slack.Post(ctx, string(url), notify.TestMessage(p.NamespaceName))
	if err != nil {
		s.notifyMetrics.Count(ctx, notify.TestEvent, notify.OutcomeFailed)
		// Post's errors never contain the URL.
		s.logger.WarnContext(ctx, "test notification failed", "namespace_id", p.NamespaceID.String(), "error", err)
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("post to slack failed"))
	}
	if status < 200 || status > 299 {
		s.notifyMetrics.Count(ctx, notify.TestEvent, notify.OutcomeFailed)
		s.logger.WarnContext(ctx, "test notification refused", "namespace_id", p.NamespaceID.String(), "status", status)
		return nil, connect.NewError(connect.CodeUnavailable, fmt.Errorf("slack answered HTTP %d", status))
	}
	s.notifyMetrics.Count(ctx, notify.TestEvent, notify.OutcomeSent)
	s.logger.InfoContext(ctx, "test notification sent", "namespace_id", p.NamespaceID.String(), "status", status)
	return connect.NewResponse(&ajsv1.SendTestNotificationResponse{SlackStatus: int32(status)}), nil
}
