package cli

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	"connectrpc.com/connect"
	"golang.org/x/term"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
)

const loginUsage = `usage: ajs login [--api URL] [--json]
  Read an API token from stdin and store it with the API URL in a file only
  you can read (mode 0600) in $AJS_CONFIG_DIR or your config directory.
  On a terminal the token is not echoed. The token is never taken from a
  flag, so it stays out of shell history:

    ajs login --api https://ajs.example
    printenv CI_AJS_TOKEN | ajs login --api https://ajs.example
`

const logoutUsage = `usage: ajs logout [--json]
  Remove the token stored by ajs login.
`

// maxTokenLen bounds what ajs login reads from stdin.
const maxTokenLen = 4096

type loginView struct {
	APIURL          string   `json:"api_url"`
	Namespace       string   `json:"namespace,omitempty"`
	TokenID         string   `json:"token_id,omitempty"`
	Scopes          []string `json:"scopes,omitempty"`
	CredentialsPath string   `json:"credentials_path"`
}

func loginCmd(ctx context.Context, c *cmdEnv, args []string) int {
	fs := c.flags(loginUsage)
	if _, ok := c.parse(fs, args, 0); !ok {
		return c.parseExit
	}
	stored, err := loadCredentials(c.env)
	if err != nil {
		// A bad old file is replaced; only its API URL would have been used.
		stored = nil
	}
	url := c.apiURL(stored)
	token, err := readToken(c.env.Stdin, c.stderr)
	if err != nil {
		return c.fail(err)
	}
	view := loginView{APIURL: url}
	resp, err := newClients(c.env, url, token).auth.WhoAmI(ctx, connect.NewRequest(&ajsv1.WhoAmIRequest{}))
	switch {
	case connect.CodeOf(err) == connect.CodePermissionDenied:
		// A valid token without scope read cannot read its own scopes.
	case err != nil:
		return c.fail(err)
	default:
		view.Namespace = resp.Msg.GetNamespace()
		view.TokenID = resp.Msg.GetTokenId()
		view.Scopes = scopeNames(resp.Msg.GetScopes())
	}
	path, err := saveCredentials(c.env, credentials{APIURL: url, Token: token})
	if err != nil {
		return c.fail(err)
	}
	view.CredentialsPath = path
	if c.json {
		c.printJSON(view)
		return exitOK
	}
	if view.Namespace == "" {
		_, _ = fmt.Fprintf(c.stdout, "Logged in to %s (the token has no scope read, so its namespace is not shown).\n", url)
	} else {
		_, _ = fmt.Fprintf(c.stdout, "Logged in to %s: namespace %s, scopes %s.\n", url, view.Namespace, strings.Join(view.Scopes, ","))
	}
	_, _ = fmt.Fprintf(c.stdout, "Token stored in %s.\n", path)
	return exitOK
}

// readToken reads the token from r: without echo when r is a terminal,
// else the first line of r.
func readToken(r io.Reader, prompt io.Writer) (string, error) {
	var token string
	if f, ok := r.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		_, _ = fmt.Fprint(prompt, "API token: ")
		b, err := term.ReadPassword(int(f.Fd()))
		_, _ = fmt.Fprintln(prompt)
		if err != nil {
			return "", fmt.Errorf("read token: %w", err)
		}
		token = string(b)
	} else {
		line, err := bufio.NewReaderSize(io.LimitReader(r, maxTokenLen+1), maxTokenLen+1).ReadString('\n')
		if err != nil && err != io.EOF {
			return "", fmt.Errorf("read token: %w", err)
		}
		if len(line) > maxTokenLen {
			return "", usageErr("the token on stdin is longer than %d bytes", maxTokenLen)
		}
		token = line
	}
	token = strings.TrimSpace(token)
	if token == "" {
		return "", usageErr("no token on stdin: pipe it in or type it at the prompt")
	}
	if strings.ContainsAny(token, " \t\r\n") {
		return "", usageErr("the token must not contain spaces")
	}
	return token, nil
}

func logoutCmd(_ context.Context, c *cmdEnv, args []string) int {
	fs := c.flags(logoutUsage)
	if _, ok := c.parse(fs, args, 0); !ok {
		return c.parseExit
	}
	removed, err := removeCredentials(c.env)
	if err != nil {
		return c.fail(err)
	}
	if c.json {
		c.printJSON(map[string]bool{"removed": removed})
		return exitOK
	}
	if removed {
		_, _ = fmt.Fprintln(c.stdout, "Logged out: the stored token was removed.")
	} else {
		_, _ = fmt.Fprintln(c.stdout, "Not logged in: no stored token.")
	}
	return exitOK
}

func scopeNames(in []ajsv1.Scope) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		out = append(out, strings.ToLower(strings.TrimPrefix(s.String(), "SCOPE_")))
	}
	return out
}
