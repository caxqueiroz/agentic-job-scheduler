// Package tokens mints API tokens and looks them up for authentication.
package tokens

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/auth"
)

// MaxNameLength bounds a token name.
const MaxNameLength = 200

// ValidateRequest checks a token name and scopes and returns the scopes
// deduplicated in canonical order.
func ValidateRequest(name string, scopes []auth.Scope) ([]string, error) {
	if name == "" || len(name) > MaxNameLength {
		return nil, fmt.Errorf("token name must be 1 to %d characters", MaxNameLength)
	}
	if len(scopes) == 0 {
		return nil, errors.New("at least one scope is required")
	}
	out := []string{}
	for _, s := range auth.AllScopes {
		if slices.Contains(scopes, s) {
			out = append(out, string(s))
		}
	}
	for _, s := range scopes {
		if !slices.Contains(auth.AllScopes, s) {
			return nil, fmt.Errorf("unknown scope %q", s)
		}
	}
	return out, nil
}

// Mint creates a token in a namespace and returns it with its secret. The
// secret is not stored and cannot be recovered.
func Mint(ctx context.Context, q db.Querier, namespaceID uuid.UUID, name string, scopes []auth.Scope) (db.ApiToken, string, error) {
	canonical, err := ValidateRequest(name, scopes)
	if err != nil {
		return db.ApiToken{}, "", err
	}
	secret, hash, err := auth.NewToken()
	if err != nil {
		return db.ApiToken{}, "", err
	}
	tok, err := q.CreateToken(ctx, db.CreateTokenParams{
		NamespaceID: namespaceID, Name: name, TokenHash: hash, Scopes: canonical,
	})
	if err != nil {
		return db.ApiToken{}, "", fmt.Errorf("insert token: %w", err)
	}
	return tok, secret, nil
}

// Bootstrap creates the namespace if needed and mints a token in it,
// writing to the database directly. It is how the first admin token is made.
func Bootstrap(ctx context.Context, pool *pgxpool.Pool, namespace, name string, scopes []auth.Scope) (db.ApiToken, string, error) {
	var (
		tok    db.ApiToken
		secret string
	)
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		q := db.New(tx)
		ns, err := q.EnsureNamespace(ctx, namespace)
		if err != nil {
			return fmt.Errorf("ensure namespace: %w", err)
		}
		tok, secret, err = Mint(ctx, q, ns.ID, name, scopes)
		return err
	})
	if err != nil {
		return db.ApiToken{}, "", fmt.Errorf("bootstrap token: %w", err)
	}
	return tok, secret, nil
}

// Store implements auth.TokenStore on Postgres.
type Store struct {
	q db.Querier
}

var _ auth.TokenStore = (*Store)(nil)

// NewStore returns a Store.
func NewStore(q db.Querier) *Store { return &Store{q: q} }

// LookupToken returns the principal for an active token.
func (s *Store) LookupToken(ctx context.Context, hash []byte) (auth.Principal, error) {
	row, err := s.q.GetTokenByHash(ctx, hash)
	if errors.Is(err, pgx.ErrNoRows) {
		return auth.Principal{}, auth.ErrTokenNotFound
	}
	if err != nil {
		return auth.Principal{}, fmt.Errorf("look up token: %w", err)
	}
	if row.RevokedAt.Valid {
		return auth.Principal{}, auth.ErrTokenNotFound
	}
	scopes := make([]auth.Scope, 0, len(row.Scopes))
	for _, s := range row.Scopes {
		scopes = append(scopes, auth.Scope(s))
	}
	return auth.Principal{
		TokenID: row.ID, TokenName: row.Name, NamespaceID: row.NamespaceID, NamespaceName: row.NamespaceName, Scopes: scopes,
	}, nil
}

// TouchToken records use of the token (at most once a minute).
func (s *Store) TouchToken(ctx context.Context, p auth.Principal) error {
	if err := s.q.TouchToken(ctx, db.TouchTokenParams{NamespaceID: p.NamespaceID, ID: p.TokenID}); err != nil {
		return fmt.Errorf("touch token: %w", err)
	}
	return nil
}
