package sso

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/caxqueiroz/agentic-job-scheduler/internal/auth"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/secretbox"
)

// HandlerConfig configures the /auth/* HTTP handlers.
type HandlerConfig struct {
	Providers        []*OIDCProvider
	Store            Store
	Authorizer       auth.Authorizer
	SecretKey        *secretbox.Box
	DefaultNamespace string
	AdminEmails      []string
	SessionTTL       time.Duration
	SecureCookies    bool
	TokenLogin       bool
	Logger           *slog.Logger
	Now              func() time.Time
}

// Handler serves /auth/providers, /auth/login/{provider},
// /auth/callback/{provider}, and /auth/logout.
type Handler struct {
	providers        map[string]*OIDCProvider
	providerList     []providerInfo
	store            Store
	authorizer       auth.Authorizer
	secretKey        *secretbox.Box
	defaultNamespace string
	adminEmails      []string
	sessionTTL       time.Duration
	secureCookies    bool
	tokenLogin       bool
	logger           *slog.Logger
	now              func() time.Time
}

type providerInfo struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// NewHandler constructs an SSO HTTP handler.
func NewHandler(cfg HandlerConfig) *Handler {
	pm := make(map[string]*OIDCProvider, len(cfg.Providers))
	plist := make([]providerInfo, 0, len(cfg.Providers))
	for _, p := range cfg.Providers {
		pm[p.ID()] = p
		plist = append(plist, providerInfo{ID: p.ID(), Name: p.DisplayName()})
	}
	admins := make([]string, 0, len(cfg.AdminEmails))
	for _, e := range cfg.AdminEmails {
		e = strings.ToLower(strings.TrimSpace(e))
		if e != "" && !slices.Contains(admins, e) {
			admins = append(admins, e)
		}
	}
	defNS := strings.TrimSpace(cfg.DefaultNamespace)
	if defNS == "" {
		defNS = "default"
	}
	ttl := cfg.SessionTTL
	if ttl <= 0 {
		ttl = 8 * time.Hour
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	return &Handler{
		providers:        pm,
		providerList:     plist,
		store:            cfg.Store,
		authorizer:       cfg.Authorizer,
		secretKey:        cfg.SecretKey,
		defaultNamespace: defNS,
		adminEmails:      admins,
		sessionTTL:       ttl,
		secureCookies:    cfg.SecureCookies,
		tokenLogin:       cfg.TokenLogin,
		logger:           logger,
		now:              now,
	}
}

// Register mounts the /auth/* routes on mux.
func (h *Handler) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /auth/providers", h.handleProviders)
	mux.HandleFunc("GET /auth/login/{provider}", h.handleLogin)
	mux.HandleFunc("GET /auth/callback/{provider}", h.handleCallback)
	mux.HandleFunc("POST /auth/logout", h.handleLogout)
}

func setAuthSecurityHeaders(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
}

func (h *Handler) handleProviders(w http.ResponseWriter, _ *http.Request) {
	setAuthSecurityHeaders(w)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(struct {
		Providers  []providerInfo `json:"providers"`
		TokenLogin bool           `json:"token_login"`
	}{
		Providers:  h.providerList,
		TokenLogin: h.tokenLogin,
	})
}

func (h *Handler) handleLogin(w http.ResponseWriter, r *http.Request) {
	setAuthSecurityHeaders(w)
	provID := r.PathValue("provider")
	prov, ok := h.providers[provID]
	if !ok {
		http.NotFound(w, r)
		return
	}
	state, err := randomURLToken(32)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "sso login: generate state failed", "error", err)
		redirectAuthError(w, r, "auth_failed")
		return
	}
	nonce, err := randomURLToken(32)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "sso login: generate nonce failed", "error", err)
		redirectAuthError(w, r, "auth_failed")
		return
	}
	verifier, challenge, err := NewPKCE()
	if err != nil {
		h.logger.ErrorContext(r.Context(), "sso login: generate pkce failed", "error", err)
		redirectAuthError(w, r, "auth_failed")
		return
	}

	next := SanitizeNext(r.URL.Query().Get("next"))
	sealed, err := sealState(h.secretKey, authState{
		Provider:     provID,
		State:        state,
		Nonce:        nonce,
		CodeVerifier: verifier,
		Next:         next,
		ExpiresUnix:  h.now().Add(StateTTL).Unix(),
	})
	if err != nil {
		h.logger.ErrorContext(r.Context(), "sso login: seal state failed", "error", err)
		redirectAuthError(w, r, "auth_failed")
		return
	}

	authURL, err := prov.AuthCodeURL(r.Context(), state, nonce, challenge)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "sso login: build auth url failed", "provider", provID, "error", err)
		redirectAuthError(w, r, "auth_failed")
		return
	}

	http.SetCookie(w, &http.Cookie{
		Name:     StateCookieName(h.secureCookies),
		Value:    sealed,
		Path:     "/",
		MaxAge:   int(StateTTL.Seconds()),
		HttpOnly: true,
		Secure:   h.secureCookies,
		SameSite: http.SameSiteLaxMode,
	})
	http.Redirect(w, r, authURL, http.StatusFound)
}

func (h *Handler) handleCallback(w http.ResponseWriter, r *http.Request) {
	setAuthSecurityHeaders(w)
	stateCookieName := StateCookieName(h.secureCookies)
	// Always clear the one-time state cookie immediately.
	clearCookie(w, stateCookieName, h.secureCookies)

	provID := r.PathValue("provider")
	prov, ok := h.providers[provID]
	if !ok {
		http.NotFound(w, r)
		return
	}
	if r.URL.Query().Get("error") != "" {
		redirectAuthError(w, r, "provider_denied")
		return
	}
	code := r.URL.Query().Get("code")
	gotState := r.URL.Query().Get("state")
	if code == "" || gotState == "" {
		redirectAuthError(w, r, "invalid_callback")
		return
	}
	sc, err := r.Cookie(stateCookieName)
	if err != nil || sc.Value == "" {
		redirectAuthError(w, r, "invalid_state")
		return
	}
	st, err := openState(h.secretKey, sc.Value, h.now())
	if err != nil || st.Provider != provID || subtle.ConstantTimeCompare([]byte(st.State), []byte(gotState)) != 1 {
		redirectAuthError(w, r, "invalid_state")
		return
	}

	id, err := prov.ExchangeAndVerify(r.Context(), code, st.CodeVerifier, st.Nonce)
	if err != nil {
		switch {
		case errors.Is(err, ErrDomainNotAllowed):
			h.logger.WarnContext(r.Context(), "sso callback rejected: hosted domain not allowed", "provider", provID)
			redirectAuthError(w, r, "domain_not_allowed")
		case errors.Is(err, ErrEmailNotVerified):
			h.logger.WarnContext(r.Context(), "sso callback rejected: email not verified", "provider", provID)
			redirectAuthError(w, r, "email_not_verified")
		default:
			h.logger.WarnContext(r.Context(), "sso callback verification failed", "provider", provID, "error", err)
			redirectAuthError(w, r, "auth_failed")
		}
		return
	}

	user, err := h.store.UpsertSSOUser(r.Context(), id)
	if errors.Is(err, ErrEmailConflict) {
		h.logger.WarnContext(r.Context(), "sso callback rejected: email conflict", "provider", provID)
		redirectAuthError(w, r, "account_conflict")
		return
	}
	if err != nil {
		h.logger.ErrorContext(r.Context(), "sso callback: upsert user failed", "provider", provID, "error", err)
		redirectAuthError(w, r, "auth_failed")
		return
	}
	if user.Disabled {
		h.logger.WarnContext(r.Context(), "sso callback rejected: user disabled", "user_id", user.ID.String())
		redirectAuthError(w, r, "account_disabled")
		return
	}

	// Provision default OpenFGA viewer (and optional bootstrap admin) only until
	// provisioned_at is recorded, so retries recover from transient FGA errors
	// while admin revocations stick permanently.
	defaultNSID, err := h.provisionFirstLogin(r.Context(), user)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "sso callback: first-login provisioning failed", "user_id", user.ID.String(), "error", err)
		redirectAuthError(w, r, "auth_failed")
		return
	}

	activeNS, err := h.resolveInitialNamespace(r.Context(), user.ID, defaultNSID)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "sso callback: resolve namespace failed", "user_id", user.ID.String(), "error", err)
		redirectAuthError(w, r, "auth_failed")
		return
	}

	// Prevent session fixation by revoking any existing session cookie on this request.
	sessCookieName := auth.SessionCookieName(h.secureCookies)
	if existing, err := r.Cookie(sessCookieName); err == nil && existing.Value != "" {
		if parsed, err := auth.ParseSessionToken(existing.Value); err == nil {
			_ = h.store.RevokeSessionByHash(r.Context(), auth.HashSession(parsed))
		}
	}

	secret, hash, err := auth.NewSessionToken()
	if err != nil {
		h.logger.ErrorContext(r.Context(), "sso callback: generate session failed", "error", err)
		redirectAuthError(w, r, "auth_failed")
		return
	}
	if err := h.store.CreateSession(r.Context(), user.ID, activeNS, hash, h.now().Add(h.sessionTTL)); err != nil {
		h.logger.ErrorContext(r.Context(), "sso callback: create session failed", "user_id", user.ID.String(), "error", err)
		redirectAuthError(w, r, "auth_failed")
		return
	}

	http.SetCookie(w, &http.Cookie{
		Name:     sessCookieName,
		Value:    secret,
		Path:     "/",
		MaxAge:   int(h.sessionTTL.Seconds()),
		HttpOnly: true,
		Secure:   h.secureCookies,
		SameSite: http.SameSiteLaxMode,
	})
	h.logger.InfoContext(r.Context(), "sso sign-in succeeded", "provider", provID, "user_id", user.ID.String())
	http.Redirect(w, r, SanitizeNext(st.Next), http.StatusSeeOther)
}

func (h *Handler) handleLogout(w http.ResponseWriter, r *http.Request) {
	setAuthSecurityHeaders(w)
	if r.Header.Get("X-AJS-CSRF") != "1" {
		http.Error(w, "missing CSRF header", http.StatusForbidden)
		return
	}
	sessCookieName := auth.SessionCookieName(h.secureCookies)
	if c, err := r.Cookie(sessCookieName); err == nil && c.Value != "" {
		if parsed, err := auth.ParseSessionToken(c.Value); err == nil {
			if err := h.store.RevokeSessionByHash(r.Context(), auth.HashSession(parsed)); err != nil {
				h.logger.WarnContext(r.Context(), "sso logout: revoke session failed", "error", err)
			}
		}
	}
	clearCookie(w, sessCookieName, h.secureCookies)
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) provisionFirstLogin(ctx context.Context, user UserRecord) (uuid.UUID, error) {
	if user.Provisioned || h.authorizer == nil {
		return uuid.Nil, nil
	}
	ns, err := h.store.EnsureNamespace(ctx, h.defaultNamespace)
	if err != nil {
		return uuid.Nil, err
	}
	sub := auth.UserSubject(user.ID)
	obj := auth.NamespaceObject(ns.ID)
	writes := []auth.Tuple{{User: sub, Relation: string(auth.RoleViewer), Object: obj}}
	if slices.Contains(h.adminEmails, strings.ToLower(strings.TrimSpace(user.Email))) {
		writes = append(writes, auth.Tuple{User: sub, Relation: string(auth.RoleAdmin), Object: obj})
	}
	if err := h.authorizer.WriteTuples(ctx, writes, nil); err != nil {
		return uuid.Nil, err
	}
	if err := h.store.MarkUserProvisioned(ctx, user.ID); err != nil {
		return uuid.Nil, err
	}
	h.logger.InfoContext(ctx, "sso user provisioned in openfga",
		"user_id", user.ID.String(), "namespace_id", ns.ID.String(), "roles", len(writes))
	return ns.ID, nil
}

func (h *Handler) resolveInitialNamespace(ctx context.Context, userID, preferID uuid.UUID) (*uuid.UUID, error) {
	if h.authorizer == nil {
		return nil, nil
	}
	objs, err := h.authorizer.ListObjects(ctx, auth.UserSubject(userID), "can_read", "namespace")
	if err != nil {
		return nil, err
	}
	ids := make([]uuid.UUID, 0, len(objs))
	for _, obj := range objs {
		if id, ok := auth.ParseNamespaceObject(obj); ok {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	if preferID != uuid.Nil && slices.Contains(ids, preferID) {
		p := preferID
		return &p, nil
	}
	list, err := h.store.ListNamespacesByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, nil
	}
	first := list[0].ID
	return &first, nil
}

func clearCookie(w http.ResponseWriter, name string, secure bool) {
	http.SetCookie(w, &http.Cookie{
		Name:     name,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
	})
}

func redirectAuthError(w http.ResponseWriter, r *http.Request, code string) {
	http.Redirect(w, r, "/?auth_error="+url.QueryEscape(code), http.StatusSeeOther)
}
