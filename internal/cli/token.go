package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5/pgxpool"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1/ajsv1connect"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/auth"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/tokens"
)

const tokenUsage = `usage:
  ajs token create --name NAME --scopes read,run [--api URL]
      Mint a token in the namespace of the admin token in $AJS_TOKEN.
      The API URL defaults to $AJS_API_URL or http://localhost:8080.

  ajs token create --bootstrap --namespace NS --name NAME --scopes admin [--database-url URL]
      Create the first token of a namespace directly in Postgres (the
      namespace is created if needed). The URL defaults to $DATABASE_URL.

The token is printed once on stdout. Scopes: read, run, approve, admin.
`

var protoScopes = map[auth.Scope]ajsv1.Scope{
	auth.ScopeRead:    ajsv1.Scope_SCOPE_READ,
	auth.ScopeRun:     ajsv1.Scope_SCOPE_RUN,
	auth.ScopeApprove: ajsv1.Scope_SCOPE_APPROVE,
	auth.ScopeAdmin:   ajsv1.Scope_SCOPE_ADMIN,
}

func parseScopes(s string) ([]auth.Scope, error) {
	var out []auth.Scope
	for part := range strings.SplitSeq(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		sc, err := auth.ParseScope(part)
		if err != nil {
			return nil, err
		}
		out = append(out, sc)
	}
	if len(out) == 0 {
		return nil, errors.New("--scopes is required")
	}
	return out, nil
}

func tokenCreate(args []string, stdout, stderr io.Writer, env Env) int {
	fs := flag.NewFlagSet("ajs token create", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { _, _ = fmt.Fprint(stderr, tokenUsage) }
	name := fs.String("name", "", "token name")
	scopesFlag := fs.String("scopes", "", "comma-separated scopes")
	apiURL := fs.String("api", "", "API URL")
	bootstrap := fs.Bool("bootstrap", false, "write directly to Postgres")
	namespace := fs.String("namespace", "", "namespace (bootstrap only)")
	databaseURL := fs.String("database-url", "", "Postgres URL (bootstrap only)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	fail := func(format string, a ...any) int {
		_, _ = fmt.Fprintf(stderr, "ajs token create: "+format+"\n", a...)
		return 2
	}
	if fs.NArg() > 0 {
		return fail("unexpected arguments %v", fs.Args())
	}
	if *name == "" {
		return fail("--name is required")
	}
	scopes, err := parseScopes(*scopesFlag)
	if err != nil {
		return fail("%v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	if *bootstrap {
		if *apiURL != "" {
			return fail("--api cannot be used with --bootstrap")
		}
		if *namespace == "" {
			return fail("--namespace is required with --bootstrap")
		}
		dbURL := *databaseURL
		if dbURL == "" {
			dbURL = env.Getenv("DATABASE_URL")
		}
		if dbURL == "" {
			return fail("--database-url or DATABASE_URL is required with --bootstrap")
		}
		pool, err := pgxpool.New(ctx, dbURL)
		if err != nil {
			return fail("open database: %v", err)
		}
		defer pool.Close()
		tok, secret, err := tokens.Bootstrap(ctx, pool, *namespace, *name, scopes)
		if err != nil {
			return fail("%v", err)
		}
		printToken(stdout, secret, *namespace, tok.ID.String(), tok.Scopes)
		return 0
	}

	// API mode: the token belongs to the caller's namespace, so a namespace
	// flag would wrongly suggest cross-namespace authority.
	if *namespace != "" {
		return fail("--namespace is only valid with --bootstrap; the new token belongs to the namespace of $AJS_TOKEN")
	}
	if *databaseURL != "" {
		return fail("--database-url is only valid with --bootstrap")
	}
	adminToken := env.Getenv("AJS_TOKEN")
	if adminToken == "" {
		return fail("AJS_TOKEN must hold an admin token")
	}
	u := *apiURL
	if u == "" {
		u = env.Getenv("AJS_API_URL")
	}
	if u == "" {
		u = "http://localhost:8080"
	}
	req := &ajsv1.CreateTokenRequest{Name: *name}
	for _, s := range scopes {
		req.Scopes = append(req.Scopes, protoScopes[s])
	}
	creq := connect.NewRequest(req)
	creq.Header().Set("Authorization", "Bearer "+adminToken)
	resp, err := ajsv1connect.NewTokenServiceClient(env.HTTP, strings.TrimRight(u, "/")).CreateToken(ctx, creq)
	if err != nil {
		return fail("%v", err)
	}
	var names []string
	for _, s := range resp.Msg.GetToken().GetScopes() {
		names = append(names, strings.ToLower(strings.TrimPrefix(s.String(), "SCOPE_")))
	}
	printToken(stdout, resp.Msg.GetSecret(), resp.Msg.GetNamespace(), resp.Msg.GetToken().GetId(), names)
	return 0
}

func printToken(w io.Writer, secret, namespace, id string, scopes []string) {
	_, _ = fmt.Fprintf(w, "token:     %s\nnamespace: %s\nid:        %s\nscopes:    %s\n",
		secret, namespace, id, strings.Join(scopes, ","))
}
