// Command mcp serves the MCP server for agents, over streamable HTTP (the
// default, at /mcp) or over stdio.
//
// Environment:
//
//	AJS_API_URL        API base URL (default http://localhost:8080)
//	AJS_MCP_TRANSPORT  http (default) or stdio
//	AJS_TOKEN          API token; required for stdio, ignored for http,
//	                   where each request sends Authorization: Bearer
//	PORT               HTTP port (default 8082)
//	LOG_LEVEL          debug, info, warn or error
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/caxqueiroz/agentic-job-scheduler/internal/app"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/auth"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/logging"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/mcpserver"
)

const serviceName = "mcp"

func main() {
	switch t := os.Getenv("AJS_MCP_TRANSPORT"); t {
	case "", "http":
		os.Exit(app.Main(app.Service{Name: serviceName, DefaultPort: "8082", Register: registerHTTP}))
	case "stdio":
		os.Exit(mainStdio())
	default:
		fmt.Fprintf(os.Stderr, "AJS_MCP_TRANSPORT must be http or stdio, got %q\n", t)
		os.Exit(2)
	}
}

func apiURL() string {
	if v := os.Getenv("AJS_API_URL"); v != "" {
		return v
	}
	return "http://localhost:8080"
}

func registerHTTP(mux *http.ServeMux, logger *slog.Logger) error {
	srv, err := mcpserver.New(mcpserver.Config{APIURL: apiURL(), Logger: logger})
	if err != nil {
		return fmt.Errorf("create MCP server: %w", err)
	}
	mux.Handle(mcpserver.HTTPPath, srv.NewHTTPHandler())
	logger.Info("serving MCP over streamable HTTP", "path", mcpserver.HTTPPath, "api_url", apiURL())
	return nil
}

// mainStdio serves one MCP session on stdin and stdout. Logs go to stderr:
// stdout carries the protocol.
func mainStdio() int {
	level, err := logging.ParseLevel(os.Getenv("LOG_LEVEL"))
	logger := logging.New(os.Stderr, serviceName, level)
	if err != nil {
		logger.Warn("invalid LOG_LEVEL, using info", "error", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := runStdio(ctx, os.Getenv("AJS_TOKEN"), apiURL(), &mcp.StdioTransport{}, logger); err != nil {
		logger.Error("exited with error", "error", err)
		return 1
	}
	return 0
}

// runStdio serves the MCP server over t with a fixed token.
func runStdio(ctx context.Context, token, url string, t mcp.Transport, logger *slog.Logger) error {
	if token == "" {
		return errors.New("AJS_TOKEN is not set: the stdio transport needs an API token")
	}
	if _, err := auth.ParseBearer("Bearer " + token); err != nil {
		return errors.New("AJS_TOKEN is not an API token (ajs_...)")
	}
	srv, err := mcpserver.New(mcpserver.Config{APIURL: url, Token: token, Logger: logger})
	if err != nil {
		return fmt.Errorf("create MCP server: %w", err)
	}
	logger.Info("serving MCP over stdio", "api_url", url)
	if err := srv.MCP().Run(ctx, t); err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, io.EOF) {
		return fmt.Errorf("serve stdio: %w", err)
	}
	return nil
}
