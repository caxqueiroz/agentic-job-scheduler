package cli

import (
	"context"
	"flag"
	"fmt"
	"io"
	"time"

	"github.com/caxqueiroz/agentic-job-scheduler/internal/fga"
)

const fgaUsage = `usage:
  ajs fga sync [--url URL] [--store-id ID] [--store-name NAME]
      Ensure the OpenFGA store exists and write the embedded authorization
      model when it differs from the latest version. Reads AJS_FGA_URL,
      AJS_FGA_API_TOKEN, AJS_FGA_STORE_ID and AJS_FGA_STORE_NAME by default.
`

func fgaCmd(ctx context.Context, args []string, stdout, stderr io.Writer, env Env) int {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		_, _ = fmt.Fprint(stdout, fgaUsage)
		return exitOK
	}
	if args[0] != "sync" {
		_, _ = fmt.Fprintf(stderr, "ajs fga: unknown subcommand %q\n\n%s", args[0], fgaUsage)
		return exitUsage
	}
	fs := flag.NewFlagSet("ajs fga sync", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { _, _ = fmt.Fprint(stderr, fgaUsage) }
	fgaURL := fs.String("url", "", "OpenFGA URL (default $AJS_FGA_URL)")
	storeID := fs.String("store-id", "", "OpenFGA store ID (default $AJS_FGA_STORE_ID)")
	storeName := fs.String("store-name", "", "OpenFGA store name (default $AJS_FGA_STORE_NAME or ajs)")
	if err := fs.Parse(args[1:]); err != nil {
		return exitUsage
	}
	if fs.NArg() > 0 {
		_, _ = fmt.Fprintf(stderr, "ajs fga sync: unexpected arguments %v\n", fs.Args())
		return exitUsage
	}
	base := *fgaURL
	if base == "" {
		base = env.Getenv("AJS_FGA_URL")
	}
	if base == "" {
		_, _ = fmt.Fprintln(stderr, "ajs fga sync: --url or AJS_FGA_URL is required")
		return exitUsage
	}
	sid := *storeID
	if sid == "" {
		sid = env.Getenv("AJS_FGA_STORE_ID")
	}
	sname := *storeName
	if sname == "" {
		sname = env.Getenv("AJS_FGA_STORE_NAME")
	}

	c, err := fga.NewClient(fga.Config{
		BaseURL:    base,
		APIToken:   env.Getenv("AJS_FGA_API_TOKEN"),
		StoreID:    sid,
		HTTPClient: env.HTTP,
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "ajs fga sync: %v\n", err)
		return exitFail
	}
	syncCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	res, err := c.SyncStoreAndModel(syncCtx, fga.SyncOptions{
		StoreName: sname,
		AutoSync:  true,
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "ajs fga sync: %v\n", err)
		return exitFail
	}
	_, _ = fmt.Fprintf(stdout, "store_id=%s model_id=%s created_store=%v created_model=%v\n",
		res.StoreID, res.ModelID, res.CreatedStore, res.CreatedModel)
	return exitOK
}
