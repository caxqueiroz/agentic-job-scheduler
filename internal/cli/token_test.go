package cli

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5/pgxpool"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1/ajsv1connect"
	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/auth"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/testdb"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/tokens"
)

func TestMain(m *testing.M) { testdb.Main(m) }

func envOf(vars map[string]string, c *http.Client) Env {
	return Env{Getenv: func(k string) string { return vars[k] }, HTTP: c}
}

func run(t *testing.T, env Env, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := RunEnv(args, &stdout, &stderr, slog.New(slog.DiscardHandler), env)
	return code, stdout.String(), stderr.String()
}

func TestTokenCreateFlags(t *testing.T) {
	env := envOf(map[string]string{"AJS_TOKEN": "x"}, http.DefaultClient)
	tests := []struct {
		name       string
		args       []string
		wantStderr string
	}{
		{"no subcommand", []string{"token"}, "usage: ajs token create"},
		{"no name", []string{"token", "create", "--scopes", "read"}, "--name is required"},
		{"no scopes", []string{"token", "create", "--name", "n"}, "--scopes is required"},
		{"bad scope", []string{"token", "create", "--name", "n", "--scopes", "read,root"}, `unknown scope "root"`},
		{"namespace without bootstrap", []string{"token", "create", "--name", "n", "--scopes", "read", "--namespace", "other"}, "--namespace is only valid with --bootstrap"},
		{"database url without bootstrap", []string{"token", "create", "--name", "n", "--scopes", "read", "--database-url", "postgres://x"}, "only valid with --bootstrap"},
		{"bootstrap without namespace", []string{"token", "create", "--bootstrap", "--name", "n", "--scopes", "admin", "--database-url", "postgres://x"}, "--namespace is required"},
		{"bootstrap without database", []string{"token", "create", "--bootstrap", "--namespace", "a", "--name", "n", "--scopes", "admin"}, "DATABASE_URL is required"},
		{"bootstrap with api", []string{"token", "create", "--bootstrap", "--api", "http://x", "--namespace", "a", "--name", "n", "--scopes", "admin"}, "--api cannot be used"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, _, stderr := run(t, env, tt.args...)
			if code != 2 || !strings.Contains(stderr, tt.wantStderr) {
				t.Fatalf("code %d, stderr %q; want 2 and %q", code, stderr, tt.wantStderr)
			}
		})
	}
	code, _, stderr := run(t, envOf(nil, http.DefaultClient), "token", "create", "--name", "n", "--scopes", "read")
	if code != 2 || !strings.Contains(stderr, "AJS_TOKEN") {
		t.Fatalf("missing AJS_TOKEN: code %d, stderr %q", code, stderr)
	}
}

// fakeTokens records the CreateToken call.
type fakeTokens struct {
	ajsv1connect.UnimplementedTokenServiceHandler
	auth string
	req  *ajsv1.CreateTokenRequest
}

func (f *fakeTokens) CreateToken(_ context.Context, req *connect.Request[ajsv1.CreateTokenRequest]) (*connect.Response[ajsv1.CreateTokenResponse], error) {
	f.auth = req.Header().Get("Authorization")
	f.req = req.Msg
	return connect.NewResponse(&ajsv1.CreateTokenResponse{
		Token:     &ajsv1.Token{Id: "tok-1", Scopes: []ajsv1.Scope{ajsv1.Scope_SCOPE_READ, ajsv1.Scope_SCOPE_RUN}},
		Secret:    "ajs_secret",
		Namespace: "team-a",
	}), nil
}

func TestTokenCreateAPI(t *testing.T) {
	f := &fakeTokens{}
	mux := http.NewServeMux()
	mux.Handle(ajsv1connect.NewTokenServiceHandler(f))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	env := envOf(map[string]string{"AJS_TOKEN": "ajs_admin"}, srv.Client())
	code, stdout, stderr := run(t, env, "token", "create", "--api", srv.URL, "--name", "ci", "--scopes", "read,run")
	if code != 0 {
		t.Fatalf("code %d, stderr %q", code, stderr)
	}
	if f.auth != "Bearer ajs_admin" {
		t.Fatalf("Authorization = %q", f.auth)
	}
	if f.req.GetName() != "ci" || len(f.req.GetScopes()) != 2 {
		t.Fatalf("request = %v", f.req)
	}
	for _, want := range []string{"token:     ajs_secret", "namespace: team-a", "scopes:    read,run"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout %q lacks %q", stdout, want)
		}
	}
}

func TestTokenCreateBootstrap(t *testing.T) {
	dbURL := testdb.New(t)
	env := envOf(map[string]string{"DATABASE_URL": dbURL}, http.DefaultClient)
	code, stdout, stderr := run(t, env, "token", "create", "--bootstrap", "--namespace", "team-a", "--name", "first", "--scopes", "admin")
	if code != 0 {
		t.Fatalf("code %d, stderr %q", code, stderr)
	}
	var secret string
	for line := range strings.SplitSeq(stdout, "\n") {
		if v, ok := strings.CutPrefix(line, "token:"); ok {
			secret = strings.TrimSpace(v)
		}
	}
	if !strings.HasPrefix(secret, auth.TokenPrefix) {
		t.Fatalf("no token in stdout %q", stdout)
	}

	pool, err := pgxpool.New(context.Background(), dbURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	p, err := tokens.NewStore(db.New(pool)).LookupToken(context.Background(), auth.HashToken(secret))
	if err != nil {
		t.Fatalf("lookup minted token: %v", err)
	}
	if p.NamespaceName != "team-a" || !p.Has(auth.ScopeAdmin) {
		t.Fatalf("principal = %+v", p)
	}
}
