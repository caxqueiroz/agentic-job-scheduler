package api_test

import (
	"context"
	"log/slog"

	"github.com/google/uuid"
)

func (h *harness) logger() *slog.Logger {
	return slog.New(slog.NewJSONHandler(h.logs, nil))
}

// namespaceUUID returns the ID of namespace name, creating it if needed.
func (h *harness) namespaceUUID(name string) uuid.UUID {
	h.t.Helper()
	ns, err := h.q.EnsureNamespace(context.Background(), name)
	if err != nil {
		h.t.Fatalf("namespace: %v", err)
	}
	return ns.ID
}
