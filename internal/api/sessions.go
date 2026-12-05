package api

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/auth"
)

const (
	// DefaultSessionTTL is the idle lifetime of a browser SSO session.
	DefaultSessionTTL = 8 * time.Hour
	// DefaultSessionMaxAge is the absolute maximum lifetime of a browser SSO session.
	DefaultSessionMaxAge = 24 * time.Hour
)

// SessionStore implements auth.SessionStore on Postgres.
type SessionStore struct {
	q      db.Querier
	ttl    time.Duration
	maxAge time.Duration
	now    func() time.Time
}

var _ auth.SessionStore = (*SessionStore)(nil)

// NewSessionStore returns a Postgres-backed auth.SessionStore.
func NewSessionStore(q db.Querier, ttl, maxAge time.Duration, now func() time.Time) *SessionStore {
	if ttl <= 0 {
		ttl = DefaultSessionTTL
	}
	if maxAge <= 0 {
		maxAge = DefaultSessionMaxAge
	}
	if now == nil {
		now = time.Now
	}
	return &SessionStore{q: q, ttl: ttl, maxAge: maxAge, now: now}
}

// LookupSession resolves a session hash into a session Principal, rejecting
// revoked, expired, max-age-exceeded, or disabled-user sessions.
func (s *SessionStore) LookupSession(ctx context.Context, hash []byte) (auth.Principal, error) {
	row, err := s.q.GetUserSessionByHash(ctx, hash)
	if errors.Is(err, pgx.ErrNoRows) {
		return auth.Principal{}, auth.ErrSessionNotFound
	}
	if err != nil {
		return auth.Principal{}, fmt.Errorf("look up session: %w", err)
	}
	now := s.now()
	if row.RevokedAt.Valid || row.DisabledAt.Valid {
		return auth.Principal{}, auth.ErrSessionNotFound
	}
	if !row.ExpiresAt.After(now) || !row.CreatedAt.Add(s.maxAge).After(now) {
		return auth.Principal{}, auth.ErrSessionNotFound
	}
	var nsID uuid.UUID
	if row.NamespaceID != nil {
		nsID = *row.NamespaceID
	}
	return auth.Principal{
		Kind:          auth.KindSession,
		UserID:        row.UserID,
		SessionID:     row.ID,
		DisplayName:   row.DisplayName,
		NamespaceID:   nsID,
		NamespaceName: row.NamespaceName,
	}, nil
}

// TouchSession records activity and slides expires_at forward up to maxAge.
func (s *SessionStore) TouchSession(ctx context.Context, p auth.Principal) error {
	newExp := s.now().Add(s.ttl)
	if err := s.q.TouchUserSession(ctx, db.TouchUserSessionParams{
		ID:           p.SessionID,
		NewExpiresAt: newExp,
	}); err != nil {
		return fmt.Errorf("touch session: %w", err)
	}
	return nil
}
