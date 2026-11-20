package mcpserver

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"

	"connectrpc.com/connect"
	sdkauth "github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/auth"
)

// HTTPPath is where the streamable HTTP transport is served.
const HTTPPath = "/mcp"

// NewHTTPHandler serves the streamable HTTP transport. Every request needs
// "Authorization: Bearer <API token>"; a missing, malformed, unknown or
// revoked token gets 401. A session is bound to the token that opened it:
// the SDK refuses requests for that session with another token.
func (s *Server) NewHTTPHandler() http.Handler {
	h := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return s.mcp }, &mcp.StreamableHTTPOptions{
		Logger: s.logger,
	})
	return sdkauth.RequireBearerToken(s.verifyToken, &sdkauth.RequireBearerTokenOptions{
		// API tokens do not expire; they are revoked.
		AllowMissingExpiration: true,
	})(h)
}

// verifyToken checks a bearer token with the API (AuthService.WhoAmI). A
// token the API does not know is refused here. WhoAmI needs scope read, so
// permission_denied means a valid token without read (say, only run): it is
// accepted, and the scopes it holds are checked by the API on every call.
func (s *Server) verifyToken(ctx context.Context, token string, _ *http.Request) (*sdkauth.TokenInfo, error) {
	if _, err := auth.ParseBearer("Bearer " + token); err != nil {
		return nil, sdkauth.ErrInvalidToken
	}
	_, err := s.auth.WhoAmI(withToken(ctx, token), connect.NewRequest(&ajsv1.WhoAmIRequest{}))
	switch connect.CodeOf(err) {
	case connect.CodeUnauthenticated:
		return nil, sdkauth.ErrInvalidToken
	case connect.CodePermissionDenied:
		err = nil
	}
	if err != nil {
		s.logger.WarnContext(ctx, "token check failed", "error", err)
		return nil, fmt.Errorf("check token: %w", err)
	}
	sum := sha256.Sum256([]byte(token))
	return &sdkauth.TokenInfo{
		// UserID binds sessions to one token. A hash, so the secret is not
		// kept as an identifier.
		UserID: hex.EncodeToString(sum[:]),
		Extra:  map[string]any{tokenInfoKey: token},
	}, nil
}
