package auth

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"connectrpc.com/connect"
	"github.com/google/uuid"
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
// It supports both API bearer tokens and HttpOnly SSO session cookies
// authorized through OpenFGA.
type Interceptor struct {
	store           TokenStore
	sessions        SessionStore
	authorizer      Authorizer
	sessionCookie   string
	sessionAuthOnly map[string]bool
	required        map[string]Scope
	logger          *slog.Logger
}

var _ connect.Interceptor = (*Interceptor)(nil)

// NewInterceptor returns an interceptor that requires required[procedure]
// for each call.
func NewInterceptor(store TokenStore, required map[string]Scope, logger *slog.Logger) *Interceptor {
	return &Interceptor{
		store:         store,
		sessionCookie: SessionCookieName(false),
		required:      required,
		logger:        logger,
	}
}

// WithSSO enables cookie-based SSO authentication backed by sessions and
// OpenFGA authorization. Procedures listed in sessionAuthOnly skip the active
// namespace OpenFGA check for SSO sessions (e.g. WhoAmI, SwitchNamespace).
func (i *Interceptor) WithSSO(sessions SessionStore, authorizer Authorizer, secureCookies bool, sessionAuthOnly ...string) *Interceptor {
	i.sessions = sessions
	i.authorizer = authorizer
	i.sessionCookie = SessionCookieName(secureCookies)
	i.sessionAuthOnly = make(map[string]bool, len(sessionAuthOnly))
	for _, proc := range sessionAuthOnly {
		i.sessionAuthOnly[proc] = true
	}
	return i
}

var (
	errUnauthenticated = errors.New("authentication is required")
	errUnknownMethod   = errors.New("method is not available")
	errCSRFCheckFailed = errors.New("cross-site request rejected")
	errNoNamespace     = errors.New("no active namespace selected")
)

// Authorize authenticates the Authorization header value and checks the
// scope procedure needs. It returns a context carrying the principal.
func (i *Interceptor) Authorize(ctx context.Context, procedure, authorization string) (context.Context, error) {
	h := make(http.Header)
	if authorization != "" {
		h.Set("Authorization", authorization)
	}
	return i.AuthorizeHeaders(ctx, procedure, http.MethodPost, h)
}

// AuthorizeHeaders authenticates an incoming Connect call using either a
// Bearer API token or an SSO session cookie + OpenFGA check.
func (i *Interceptor) AuthorizeHeaders(ctx context.Context, procedure, httpMethod string, headers http.Header) (context.Context, error) {
	scope, ok := i.required[procedure]
	if !ok {
		return ctx, connect.NewError(connect.CodePermissionDenied, errUnknownMethod)
	}

	if authorization := headers.Get("Authorization"); authorization != "" {
		return i.authorizeToken(ctx, procedure, scope, authorization)
	}
	if i.sessions != nil {
		if rawCookie, found := ExtractSessionCookie(headers.Get("Cookie"), i.sessionCookie); found {
			return i.authorizeSession(ctx, procedure, scope, httpMethod, headers, rawCookie)
		}
	}
	return ctx, connect.NewError(connect.CodeUnauthenticated, errUnauthenticated)
}

func (i *Interceptor) authorizeToken(ctx context.Context, procedure string, scope Scope, authorization string) (context.Context, error) {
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
	if p.Kind == "" {
		p.Kind = KindToken
	}
	if !p.Has(scope) {
		return ctx, connect.NewError(connect.CodePermissionDenied, fmt.Errorf("token lacks scope %q", scope))
	}
	if err := i.store.TouchToken(ctx, p); err != nil {
		i.logger.WarnContext(ctx, "record token use failed", "token_id", p.TokenID.String(), "error", err)
	}
	fillSlot(ctx, p)
	return WithPrincipal(ctx, p), nil
}

func (i *Interceptor) authorizeSession(ctx context.Context, procedure string, scope Scope, httpMethod string, headers http.Header, rawCookie string) (context.Context, error) {
	// Cookie-authenticated Connect calls require POST, reject cross-site
	// browser requests, and require a non-simple header (Connect-Protocol-Version
	// is set automatically by Connect-Web).
	if httpMethod != "" && httpMethod != http.MethodPost {
		return ctx, connect.NewError(connect.CodePermissionDenied, errCSRFCheckFailed)
	}
	if strings.EqualFold(strings.TrimSpace(headers.Get("Sec-Fetch-Site")), "cross-site") {
		return ctx, connect.NewError(connect.CodePermissionDenied, errCSRFCheckFailed)
	}
	if strings.TrimSpace(headers.Get("Connect-Protocol-Version")) == "" && headers.Get(CSRFHeader) != "1" {
		return ctx, connect.NewError(connect.CodePermissionDenied, errCSRFCheckFailed)
	}

	secret, err := ParseSessionToken(rawCookie)
	if err != nil {
		return ctx, connect.NewError(connect.CodeUnauthenticated, errUnauthenticated)
	}
	p, err := i.sessions.LookupSession(ctx, HashSession(secret))
	if errors.Is(err, ErrSessionNotFound) {
		return ctx, connect.NewError(connect.CodeUnauthenticated, errUnauthenticated)
	}
	if err != nil {
		i.logger.ErrorContext(ctx, "session lookup failed", "procedure", procedure, "error", err)
		return ctx, connect.NewError(connect.CodeUnavailable, errors.New("authentication is unavailable"))
	}
	p.Kind = KindSession

	if !i.sessionAuthOnly[procedure] {
		if p.NamespaceID == uuid.Nil {
			return ctx, connect.NewError(connect.CodePermissionDenied, errNoNamespace)
		}
		if i.authorizer == nil {
			i.logger.ErrorContext(ctx, "openfga authorizer not configured", "procedure", procedure)
			return ctx, connect.NewError(connect.CodeUnavailable, errors.New("authorization is unavailable"))
		}
		rel, err := ScopeRelation(scope)
		if err != nil {
			return ctx, connect.NewError(connect.CodePermissionDenied, errUnknownMethod)
		}
		allowed, err := i.authorizer.Check(ctx, CheckRequest{
			Subject:  UserSubject(p.UserID),
			Relation: rel,
			Object:   NamespaceObject(p.NamespaceID),
		})
		if err != nil {
			i.logger.ErrorContext(ctx, "authorization check failed",
				"procedure", procedure, "user_id", p.UserID.String(), "error", err)
			return ctx, connect.NewError(connect.CodeUnavailable, errors.New("authorization is unavailable"))
		}
		if !allowed {
			return ctx, connect.NewError(connect.CodePermissionDenied, fmt.Errorf("permission %q denied", scope))
		}
	}

	if err := i.sessions.TouchSession(ctx, p); err != nil {
		i.logger.WarnContext(ctx, "record session use failed", "session_id", p.SessionID.String(), "error", err)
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
		ctx, err := i.AuthorizeHeaders(ctx, req.Spec().Procedure, req.HTTPMethod(), req.Header())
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
		ctx, err := i.AuthorizeHeaders(ctx, conn.Spec().Procedure, http.MethodPost, conn.RequestHeader())
		if err != nil {
			return err
		}
		return next(ctx, conn)
	}
}
