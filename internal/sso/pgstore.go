package sso

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/auth"
)

// ErrEmailConflict is returned when a new (provider, subject) attempts to sign
// in with an email already bound to another user record. We never auto-link
// accounts by email alone.
var ErrEmailConflict = errors.New("email is already associated with another account")

// UserRecord is the minimal user state SSO login needs.
type UserRecord struct {
	ID          uuid.UUID
	Email       string
	DisplayName string
	Provisioned bool
	Disabled    bool
}

// NamespaceRecord is a namespace ID and name.
type NamespaceRecord struct {
	ID   uuid.UUID
	Name string
}

// SessionRecord is an active browser SSO session resolved from persistence.
type SessionRecord struct {
	ID            uuid.UUID
	UserID        uuid.UUID
	Email         string
	DisplayName   string
	NamespaceID   *uuid.UUID
	NamespaceName string
	CreatedAt     time.Time
	LastUsedAt    time.Time
	ExpiresAt     time.Time
}

// Store is the persistence contract required by SSO HTTP handlers.
type Store interface {
	UpsertSSOUser(ctx context.Context, id Identity) (UserRecord, error)
	MarkUserProvisioned(ctx context.Context, userID uuid.UUID) error
	EnsureNamespace(ctx context.Context, name string) (NamespaceRecord, error)
	ListNamespacesByIDs(ctx context.Context, ids []uuid.UUID) ([]NamespaceRecord, error)
	CreateSession(ctx context.Context, userID uuid.UUID, namespaceID *uuid.UUID, hash []byte, expiresAt time.Time) error
	LookupSession(ctx context.Context, hash []byte, now time.Time, maxAge time.Duration) (SessionRecord, error)
	TouchSession(ctx context.Context, sessionID uuid.UUID, newExpiresAt time.Time) error
	UpdateSessionNamespace(ctx context.Context, sessionID, userID uuid.UUID, namespaceID *uuid.UUID) error
	RevokeSessionByHash(ctx context.Context, hash []byte) error
}

// PGStore implements Store on Postgres.
type PGStore struct {
	pool *pgxpool.Pool
	q    *db.Queries
}

var _ Store = (*PGStore)(nil)

// NewPGStore returns a Postgres-backed sso.Store.
func NewPGStore(pool *pgxpool.Pool) *PGStore {
	return &PGStore{pool: pool, q: db.New(pool)}
}

// UpsertSSOUser finds the user by (provider, subject) or creates a new user +
// identity in one transaction. It never links a different (provider, subject)
// to an existing user by email.
func (s *PGStore) UpsertSSOUser(ctx context.Context, id Identity) (UserRecord, error) {
	var out UserRecord
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := db.New(tx)
		u, err := q.GetUserByIdentity(ctx, db.GetUserByIdentityParams{
			Provider: id.Provider,
			Subject:  id.Subject,
		})
		if err == nil {
			if u.Email != id.Email || u.DisplayName != id.DisplayName {
				u, err = q.UpdateUserProfile(ctx, db.UpdateUserProfileParams{
					ID:          u.ID,
					Email:       id.Email,
					DisplayName: id.DisplayName,
				})
				if err != nil {
					return mapPGError(err)
				}
				if err := q.UpdateUserIdentityEmail(ctx, db.UpdateUserIdentityEmailParams{
					Provider: id.Provider,
					Subject:  id.Subject,
					Email:    id.Email,
				}); err != nil {
					return fmt.Errorf("update identity email: %w", err)
				}
			}
			out = toUserRecord(u)
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("get user by identity: %w", err)
		}

		u, err = q.CreateUser(ctx, db.CreateUserParams{
			Email:       id.Email,
			DisplayName: id.DisplayName,
		})
		if err != nil {
			return mapPGError(err)
		}
		if err := q.CreateUserIdentity(ctx, db.CreateUserIdentityParams{
			UserID:   u.ID,
			Provider: id.Provider,
			Subject:  id.Subject,
			Email:    id.Email,
		}); err != nil {
			return fmt.Errorf("create user identity: %w", err)
		}
		out = toUserRecord(u)
		return nil
	})
	if err != nil {
		return UserRecord{}, err
	}
	return out, nil
}

// MarkUserProvisioned records that initial OpenFGA provisioning succeeded.
func (s *PGStore) MarkUserProvisioned(ctx context.Context, userID uuid.UUID) error {
	if err := s.q.MarkUserProvisioned(ctx, userID); err != nil {
		return fmt.Errorf("mark user provisioned: %w", err)
	}
	return nil
}

// EnsureNamespace ensures name exists and returns its ID and name.
func (s *PGStore) EnsureNamespace(ctx context.Context, name string) (NamespaceRecord, error) {
	ns, err := s.q.EnsureNamespace(ctx, name)
	if err != nil {
		return NamespaceRecord{}, fmt.Errorf("ensure namespace %q: %w", name, err)
	}
	return NamespaceRecord{ID: ns.ID, Name: ns.Name}, nil
}

// ListNamespacesByIDs returns namespaces sorted by name.
func (s *PGStore) ListNamespacesByIDs(ctx context.Context, ids []uuid.UUID) ([]NamespaceRecord, error) {
	rows, err := s.q.ListNamespacesByIDs(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("list namespaces: %w", err)
	}
	out := make([]NamespaceRecord, 0, len(rows))
	for _, r := range rows {
		out = append(out, NamespaceRecord{ID: r.ID, Name: r.Name})
	}
	return out, nil
}

// CreateSession inserts a new hashed browser session.
func (s *PGStore) CreateSession(ctx context.Context, userID uuid.UUID, namespaceID *uuid.UUID, hash []byte, expiresAt time.Time) error {
	_, err := s.q.CreateUserSession(ctx, db.CreateUserSessionParams{
		UserID:      userID,
		NamespaceID: namespaceID,
		SessionHash: hash,
		ExpiresAt:   expiresAt,
	})
	if err != nil {
		return fmt.Errorf("create user session: %w", err)
	}
	return nil
}

// LookupSession resolves an active, non-expired, non-revoked browser session
// for an enabled user and enforces the absolute session maxAge bound.
func (s *PGStore) LookupSession(ctx context.Context, hash []byte, now time.Time, maxAge time.Duration) (SessionRecord, error) {
	row, err := s.q.GetUserSessionByHash(ctx, hash)
	if errors.Is(err, pgx.ErrNoRows) {
		return SessionRecord{}, auth.ErrSessionNotFound
	}
	if err != nil {
		return SessionRecord{}, fmt.Errorf("look up user session: %w", err)
	}
	if row.RevokedAt.Valid || row.DisabledAt.Valid {
		return SessionRecord{}, auth.ErrSessionNotFound
	}
	if !row.ExpiresAt.After(now) {
		return SessionRecord{}, auth.ErrSessionNotFound
	}
	if maxAge > 0 && !row.CreatedAt.Add(maxAge).After(now) {
		return SessionRecord{}, auth.ErrSessionNotFound
	}
	return SessionRecord{
		ID:            row.ID,
		UserID:        row.UserID,
		Email:         row.Email,
		DisplayName:   row.DisplayName,
		NamespaceID:   row.NamespaceID,
		NamespaceName: row.NamespaceName,
		CreatedAt:     row.CreatedAt,
		LastUsedAt:    row.LastUsedAt,
		ExpiresAt:     row.ExpiresAt,
	}, nil
}

// TouchSession records activity and slides the idle expiry forward.
func (s *PGStore) TouchSession(ctx context.Context, sessionID uuid.UUID, newExpiresAt time.Time) error {
	if err := s.q.TouchUserSession(ctx, db.TouchUserSessionParams{
		ID:           sessionID,
		NewExpiresAt: newExpiresAt,
	}); err != nil {
		return fmt.Errorf("touch user session: %w", err)
	}
	return nil
}

// UpdateSessionNamespace updates the active namespace stored on a session.
func (s *PGStore) UpdateSessionNamespace(ctx context.Context, sessionID, userID uuid.UUID, namespaceID *uuid.UUID) error {
	if _, err := s.q.UpdateUserSessionNamespace(ctx, db.UpdateUserSessionNamespaceParams{
		ID:          sessionID,
		UserID:      userID,
		NamespaceID: namespaceID,
	}); err != nil {
		return fmt.Errorf("update user session namespace: %w", err)
	}
	return nil
}

// RevokeSessionByHash marks a browser session revoked.
func (s *PGStore) RevokeSessionByHash(ctx context.Context, hash []byte) error {
	if err := s.q.RevokeUserSessionByHash(ctx, hash); err != nil {
		return fmt.Errorf("revoke user session: %w", err)
	}
	return nil
}

func toUserRecord(u db.User) UserRecord {
	return UserRecord{
		ID:          u.ID,
		Email:       u.Email,
		DisplayName: u.DisplayName,
		Provisioned: u.ProvisionedAt.Valid,
		Disabled:    u.DisabledAt.Valid,
	}
}

func mapPGError(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "users_email_lower_idx" {
		return ErrEmailConflict
	}
	return err
}
