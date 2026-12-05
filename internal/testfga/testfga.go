// Package testfga gives integration tests a fresh OpenFGA store with the
// embedded authorization model synced. It starts one openfga/openfga container
// per test binary on a Docker-picked host port (127.0.0.1::8080) using the
// memory datastore.
//
// Environment:
//   - AJS_TEST_FGA_URL: use this OpenFGA server instead of Docker.
//   - AJS_REQUIRE_DOCKER=1: fail instead of skipping when Docker is unavailable.
//   - AJS_TESTFGA=skip: skip OpenFGA integration tests.
package testfga

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/caxqueiroz/agentic-job-scheduler/internal/fga"
)

const image = "openfga/openfga:v1.8.9"

var (
	once        sync.Once
	serverURL   string
	containerID string
	startErr    error
)

// Main runs the tests and stops the OpenFGA container afterwards.
func Main(m *testing.M) {
	os.Exit(Run(m))
}

// Run runs the tests, stops the container, and returns the exit code.
func Run(m *testing.M) int {
	code := m.Run()
	if containerID != "" {
		_ = exec.Command("docker", "stop", "--time", "1", containerID).Run() //nolint:noctx // cleanup after tests
	}
	return code
}

// New creates a fresh OpenFGA store synced with fga/model.json and returns a
// ready Client.
func New(t testing.TB) *fga.Client {
	t.Helper()
	base := server(t)
	c, err := fga.NewClient(fga.Config{BaseURL: base})
	if err != nil {
		t.Fatalf("new fga client: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if _, err := c.SyncStoreAndModel(ctx, fga.SyncOptions{
		StoreName: "t_" + randomHex(8),
		AutoSync:  true,
	}); err != nil {
		t.Fatalf("sync fga store and model: %v", err)
	}
	return c
}

func server(t testing.TB) string {
	t.Helper()
	if os.Getenv("AJS_TESTFGA") == "skip" {
		skipOrFail(t, errors.New("AJS_TESTFGA=skip"))
	}
	once.Do(func() {
		if u := os.Getenv("AJS_TEST_FGA_URL"); u != "" {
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
		t.Fatalf("test openfga unavailable: %v", err)
	}
	t.Skipf("test openfga unavailable (set AJS_REQUIRE_DOCKER=1 to fail): %v", err)
}

func startContainer() (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	if _, err := exec.LookPath("docker"); err != nil {
		return "", fmt.Errorf("docker not found: %w", err)
	}
	out, err := exec.CommandContext(ctx, "docker", "run", "-d", "--rm",
		"-p", "127.0.0.1::8080",
		image,
		"run", "--datastore-engine=memory",
	).Output()
	if err != nil {
		return "", fmt.Errorf("docker run openfga: %w", err)
	}
	containerID = strings.TrimSpace(string(out))

	out, err = exec.CommandContext(ctx, "docker", "port", containerID, "8080/tcp").Output()
	if err != nil {
		return "", fmt.Errorf("docker port openfga: %w", err)
	}
	hostPort := strings.TrimSpace(strings.SplitN(string(out), "\n", 2)[0])
	baseURL := "http://" + hostPort

	hc := &http.Client{Timeout: time.Second}
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/healthz", nil)
		if err == nil {
			resp, err := hc.Do(req)
			if err == nil {
				_ = resp.Body.Close()
				if resp.StatusCode == http.StatusOK {
					return baseURL, nil
				}
			}
		}
		select {
		case <-ctx.Done():
			return "", fmt.Errorf("openfga did not become ready: %w", ctx.Err())
		case <-time.After(250 * time.Millisecond):
		}
	}
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
