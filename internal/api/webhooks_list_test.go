package api_test

import (
	"context"
	"strings"
	"testing"

	"connectrpc.com/connect"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/auth"
)

func TestListWebhooks(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	admin := h.clients(h.token("team-a", auth.ScopeAdmin))
	reader := h.clients(h.token("team-a", auth.ScopeRead))
	other := h.clients(h.token("team-b", auth.ScopeAdmin))
	h.deploy(admin, "a")
	h.deploy(admin, "b")
	h.deploy(other, "a")

	mkEvent := func(c clients, job, event string) string {
		resp, err := c.webhooks.CreateEventWebhook(ctx, connect.NewRequest(&ajsv1.CreateEventWebhookRequest{JobName: job, EventName: event}))
		if err != nil {
			t.Fatal(err)
		}
		return resp.Msg.GetWebhook().GetId()
	}
	// Created in this order; the old webhooks are revoked by their replacements.
	mkEvent(admin, "a", "zeta")
	beta := mkEvent(admin, "a", "beta")
	zeta := mkEvent(admin, "a", "zeta")
	runResp, err := admin.webhooks.CreateWebhook(ctx, connect.NewRequest(&ajsv1.CreateWebhookRequest{JobName: "a"}))
	if err != nil {
		t.Fatal(err)
	}
	runWh := runResp.Msg.GetWebhook().GetId()
	mkEvent(admin, "b", "gamma")
	mkEvent(other, "a", "alpha")

	resp, err := admin.webhooks.ListWebhooks(ctx, connect.NewRequest(&ajsv1.ListWebhooksRequest{JobName: "a"}))
	if err != nil {
		t.Fatalf("ListWebhooks: %v", err)
	}
	got := resp.Msg.GetWebhooks()
	if len(got) != 3 {
		t.Fatalf("webhooks = %v, want run webhook, beta and zeta", got)
	}
	wantIDs := []string{runWh, beta, zeta}
	wantPaths := []string{"/webhooks/v1/team-a/" + runWh, "/webhooks/v1/team-a/events/" + beta, "/webhooks/v1/team-a/events/" + zeta}
	wantEvents := []string{"", "beta", "zeta"}
	for i, w := range got {
		if w.GetId() != wantIDs[i] || w.GetPath() != wantPaths[i] || w.GetEventName() != wantEvents[i] || w.GetJobName() != "a" || w.GetCreatedAt() == nil {
			t.Fatalf("webhook %d = %v, want id %s path %s event %q", i, w, wantIDs[i], wantPaths[i], wantEvents[i])
		}
	}

	t.Run("no secret in the response", func(t *testing.T) {
		if s := resp.Msg.String(); strings.Contains(s, "ajsw_") || strings.Contains(strings.ToLower(s), "secret") {
			t.Fatalf("response holds a secret: %s", s)
		}
		fields := (&ajsv1.Webhook{}).ProtoReflect().Descriptor().Fields()
		for i := 0; i < fields.Len(); i++ {
			if n := string(fields.Get(i).Name()); strings.Contains(n, "secret") || strings.Contains(n, "hash") {
				t.Fatalf("Webhook has field %s", n)
			}
		}
	})
	t.Run("job without webhooks", func(t *testing.T) {
		h.deploy(admin, "bare")
		resp, err := admin.webhooks.ListWebhooks(ctx, connect.NewRequest(&ajsv1.ListWebhooksRequest{JobName: "bare"}))
		if err != nil || len(resp.Msg.GetWebhooks()) != 0 {
			t.Fatalf("webhooks = %v, err %v", resp.Msg.GetWebhooks(), err)
		}
	})
	t.Run("read token is denied", func(t *testing.T) {
		_, err := reader.webhooks.ListWebhooks(ctx, connect.NewRequest(&ajsv1.ListWebhooksRequest{JobName: "a"}))
		wantCode(t, err, connect.CodePermissionDenied)
	})
	t.Run("unknown job", func(t *testing.T) {
		_, err := admin.webhooks.ListWebhooks(ctx, connect.NewRequest(&ajsv1.ListWebhooksRequest{JobName: "nojob"}))
		wantCode(t, err, connect.CodeNotFound)
	})
}
