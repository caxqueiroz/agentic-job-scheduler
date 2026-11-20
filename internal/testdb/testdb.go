// Package testdb gives integration tests a fresh, migrated Postgres
// database. It starts one postgres container per test binary with a
// Docker-picked host port (127.0.0.1::5432) and creates a new database per
// call to New.
//
// Environment:
//   - AJS_TEST_DATABASE_URL: use this server instead of Docker (the URL must
//     allow CREATE DATABASE).
//   - AJS_REQUIRE_DOCKER=1: fail instead of skipping when no database is
//     available (set in CI).
//   - AJS_TESTDB=skip: skip database tests without trying Docker.
//
// Packages that call New must call Main from TestMain so the container is
// removed when the tests finish.
package testdb

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/caxqueiroz/agentic-job-scheduler/internal/migrate"
)

const image = "postgres:17-alpine"

var (
	once        sync.Once
	serverURL   string
	containerID string
	startErr    error
)

// Main runs the tests and removes the container afterwards.
func Main(m *testing.M) {
	os.Exit(Run(m))
}

// Run is Main for packages with more to clean up: it runs the tests, removes
// the container and returns the exit code.
func Run(m *testing.M) int {
	code := m.Run()
	if containerID != "" {
		// Best effort: the container was started with --rm.
		_ = exec.Command("docker", "stop", "--time", "1", containerID).Run() //nolint:noctx // cleanup after tests
	}
	return code
}

// New returns the URL of a new, empty database with every migration applied.
func New(t testing.TB) string {
	t.Helper()
	u := NewEmpty(t)
	if _, err := migrate.Up(context.Background(), u); err != nil {
		t.Fatalf("migrate up: %v", err)
	}
	return u
}

// NewEmpty returns the URL of a new database without migrations.
func NewEmpty(t testing.TB) string {
	t.Helper()
	base := server(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	conn, err := pgx.Connect(ctx, base)
	if err != nil {
		t.Fatalf("connect to test server: %v", err)
	}
	defer func() { _ = conn.Close(ctx) }()

	name := "t_" + randomHex(8)
	if _, err := conn.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatalf("create database: %v", err)
	}
	u, err := url.Parse(base)
	if err != nil {
		t.Fatalf("parse server url: %v", err)
	}
	u.Path = "/" + name
	return u.String()
}

func server(t testing.TB) string {
	t.Helper()
	if os.Getenv("AJS_TESTDB") == "skip" {
		skipOrFail(t, errors.New("AJS_TESTDB=skip"))
	}
	once.Do(func() {
		if u := os.Getenv("AJS_TEST_DATABASE_URL"); u != "" {
			serverURL = u
			return
		}
		serverURL, startErr = startContainer()
	})
	if startErr != nil {
		skipOrFail(t, startErr)
	}
	return serverURL
}

func skipOrFail(t testing.TB, err error) {
	t.Helper()
	if os.Getenv("AJS_REQUIRE_DOCKER") == "1" {
		t.Fatalf("test database unavailable: %v", err)
	}
	t.Skipf("test database unavailable (set AJS_REQUIRE_DOCKER=1 to fail): %v", err)
}

func startContainer() (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	if _, err := exec.LookPath("docker"); err != nil {
		return "", fmt.Errorf("docker not found: %w", err)
	}
	out, err := exec.CommandContext(ctx, "docker", "run", "-d", "--rm",
		"-e", "POSTGRES_USER=test",
		"-e", "POSTGRES_PASSWORD=test",
		"-e", "POSTGRES_DB=test",
		"-p", "127.0.0.1::5432",
		image,
		"-c", "fsync=off", "-c", "max_connections=300",
	).Output()
	if err != nil {
		return "", fmt.Errorf("docker run: %w", exitDetail(err))
	}
	containerID = strings.TrimSpace(string(out))

	out, err = exec.CommandContext(ctx, "docker", "port", containerID, "5432/tcp").Output()
	if err != nil {
		return "", fmt.Errorf("docker port: %w", exitDetail(err))
	}
	// Output may hold several lines (IPv4 and IPv6); take the first.
	hostPort := strings.TrimSpace(strings.SplitN(string(out), "\n", 2)[0])
	u := fmt.Sprintf("postgres://test:test@%s/test?sslmode=disable", hostPort)

	for {
		conn, err := pgx.Connect(ctx, u)
		if err == nil {
			pingErr := conn.Ping(ctx)
			_ = conn.Close(ctx)
			if pingErr == nil {
				return u, nil
			}
		}
		select {
		case <-ctx.Done():
			return "", fmt.Errorf("postgres did not become ready: %w", ctx.Err())
		case <-time.After(300 * time.Millisecond):
		}
	}
}

func exitDetail(err error) error {
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(ee.Stderr)))
	}
	return err
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
