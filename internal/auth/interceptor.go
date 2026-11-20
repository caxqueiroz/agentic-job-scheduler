package auth

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"connectrpc.com/connect"
)

// ErrTokenNotFound is returned by a TokenStore for an unknown token.
var ErrTokenNotFound = errors.New("token not found")

// TokenStore finds the principal for a token hash.
type TokenStore interface {
	// LookupToken returns the principal for an active token, ErrTokenNotFound
	// when the token is unknown or revoked, or another error.
	LookupToken(ctx context.Context, hash []byte) (Principal, error)
	// TouchToken records that a token was used. Failures are logged only.
	TouchToken(ctx context.Context, p Principal) error
}

// Interceptor authenticates every Connect call and checks the scope the
// procedure requires. A procedure missing from the scope table is denied.
type Interceptor struct {
	store    TokenStore
	required map[string]Scope
	logger   *slog.Logger
}

var _ connect.Interceptor = (*Interceptor)(nil)

// NewInterceptor returns an interceptor that requires required[procedure]
// for each call.
func NewInterceptor(store TokenStore, required map[string]Scope, logger *slog.Logger) *Interceptor {
	return &Interceptor{store: store, required: required, logger: logger}
}

var (
	errUnauthenticated = errors.New("a valid API token is required")
	errUnknownMethod   = errors.New("method is not available")
)

// Authorize authenticates the Authorization header value and checks the
// scope procedure needs. It returns a context carrying the principal.
func (i *Interceptor) Authorize(ctx context.Context, procedure, authorization string) (context.Context, error) {
	scope, ok := i.required[procedure]
	if !ok {
		return ctx, connect.NewError(connect.CodePermissionDenied, errUnknownMethod)
	}
	if authorization == "" {
		return ctx, connect.NewError(connect.CodeUnauthenticated, errUnauthenticated)
	}
	token, err := ParseBearer(authorization)
	if err != nil {
		return ctx, connect.NewError(connect.CodeUnauthenticated, errUnauthenticated)
	}
	p, err := i.store.LookupToken(ctx, HashToken(token))
	if errors.Is(err, ErrTokenNotFound) {
		return ctx, connect.NewError(connect.CodeUnauthenticated, errUnauthenticated)
	}
	if err != nil {
		i.logger.ErrorContext(ctx, "token lookup failed", "procedure", procedure, "error", err)
		return ctx, connect.NewError(connect.CodeUnavailable, errors.New("authentication is unavailable"))
	}
	if scope != ScopeAuthenticated && !p.Has(scope) {
		return ctx, connect.NewError(connect.CodePermissionDenied, fmt.Errorf("token lacks scope %q", scope))
	}
	if err := i.store.TouchToken(ctx, p); err != nil {
		i.logger.WarnContext(ctx, "record token use failed", "token_id", p.TokenID.String(), "error", err)
	}
	fillSlot(ctx, p)
	return WithPrincipal(ctx, p), nil
}

// WrapUnary implements connect.Interceptor.
func (i *Interceptor) WrapUnary(next connect.UnaryFunc) connect.UnaryFunc {
	return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
		if req.Spec().IsClient {
			return next(ctx, req)
		}
		ctx, err := i.Authorize(ctx, req.Spec().Procedure, req.Header().Get("Authorization"))
		if err != nil {
			return nil, err
		}
		return next(ctx, req)
	}
}

// WrapStreamingClient implements connect.Interceptor.
func (i *Interceptor) WrapStreamingClient(next connect.StreamingClientFunc) connect.StreamingClientFunc {
	return next
}

// WrapStreamingHandler implements connect.Interceptor.
func (i *Interceptor) WrapStreamingHandler(next connect.StreamingHandlerFunc) connect.StreamingHandlerFunc {
	return func(ctx context.Context, conn connect.StreamingHandlerConn) error {
		ctx, err := i.Authorize(ctx, conn.Spec().Procedure, conn.RequestHeader().Get("Authorization"))
		if err != nil {
			return err
		}
		return next(ctx, conn)
	}
}
