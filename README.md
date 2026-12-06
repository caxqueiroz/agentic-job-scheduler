# Agentic Job Scheduler

A job scheduler for agentic AI work. You write jobs in Python. They run
durably on Temporal. A Go service exposes a Connect-RPC API, a web UI lets
people follow runs and understand failures, and an MCP server lets agents
start and inspect jobs.

Read [`SPEC.md`](SPEC.md) for what we build and in what order, and
[`AGENTS.md`](AGENTS.md) for the rules every change follows.

## Layout

| Path | What |
|------|------|
| `cmd/api` | Connect-RPC API service |
| `cmd/orchestrator` | Temporal worker for the `RunJob` workflow |
| `cmd/mcp` | MCP server for agents (see [docs/mcp.md](docs/mcp.md)) |
| `cmd/ajs` | `ajs` command line (see [docs/cli.md](docs/cli.md)) |
| `examples/` | Example jobs, synthetic data only (see [examples/README.md](examples/README.md)) |
| `docs/` | Guides: [writing jobs](docs/writing-jobs.md), [running locally](docs/running-locally.md), [deploying](docs/deploying.md), [Guia SSO Google Workspace + OpenFGA (pt-BR)](docs/google-workspace-sso-setup.pt-BR.md), and the [API](docs/api.md), [CLI](docs/cli.md), [MCP](docs/mcp.md) and [orchestrator](docs/orchestrator.md) references |
| `internal/` | Go packages shared by the binaries |
| `proto/ajs/v1` | API definitions (`buf.yaml`, `buf.gen.yaml` at the root) |
| `gen/` | Generated code. Do not edit it; run `make generate` |
| `sql/migrations`, `sql/queries` | goose migrations and sqlc queries |
| `sdk/python` | `ajs` Python package (uv, pytest) |
| `ui/` | Web UI (Vite, React, TypeScript) |
| `deploy/` | Dockerfiles and the local `compose.yaml` |
| `tools/` | Pinned Go tools: buf, protoc-gen-go, protoc-gen-connect-go, sqlc, goose |

## Prerequisites

- Go (the version in `go.mod`)
- Docker with Compose v2
- [uv](https://docs.astral.sh/uv/) (installs Python 3.12+ for the SDK)
- Node.js 22 and npm
- [golangci-lint](https://golangci-lint.run) v2

buf, the protoc plugins, sqlc and goose don't need a separate install. They
run from `tools/go.mod` with `go tool`, and every buf plugin is local; no
remote plugins are used.

## Run it locally

```bash
make dev     # build and start the stack in the background (UI on http://127.0.0.1:3000)
make down    # stop it
```

[docs/running-locally.md](docs/running-locally.md) lists every service and
port, mints the first token, starts the Python worker and runs the
[example jobs](examples/README.md) with the `ajs` command line. To write
your own jobs, read [docs/writing-jobs.md](docs/writing-jobs.md); to run
the scheduler elsewhere, [docs/deploying.md](docs/deploying.md).

## Develop

```bash
make generate         # buf generate + sqlc generate
make check-generated  # fail if gen/ differs from what is committed, including new files
make test             # Go tests (with -race) and Python tests; DB tests start Postgres in Docker
make lint             # golangci-lint + buf lint, ruff + mypy, eslint
make build            # Go binaries into bin/
make smoke            # start the stack on Docker-assigned ports, check every service, stop it
DATABASE_URL=postgres://ajs:ajs@127.0.0.1:5432/ajs?sslmode=disable make migrate-up
```

The UI: sign in at http://127.0.0.1:3000 with a token that has scope
`read`. See [ui/README.md](ui/README.md) for the dev server, code
generation, Vitest and the Playwright flow (`make e2e`).
The Python SDK: `cd sdk/python && uv sync && uv run pytest`.

CI (`.github/workflows/ci.yml`) runs on every pull request. It runs
generation and lint and tests for Go, Python and the UI, plus a stack job
that starts the compose stack, checks every service answers, runs every
example job through the API, the `ajs` command line and MCP
(`make e2e-jobs`), and runs the UI's Playwright flow.

The fixed ports above are for `make dev` only. Tests and CI add
`deploy/compose.test.yaml`, which lets Docker pick every host port
(`127.0.0.1::PORT`), and run under a unique compose project name, so several
runs can share a machine. `deploy/smoke.sh` finds the ports with
`docker compose port`.

## Security checks

Every pull request runs the **Dependency vulnerabilities** CI job. It fails the
PR when a dependency has a known vulnerability:

| Check | Command | Fails on |
|-------|---------|----------|
| Go | `make vuln-go`: `govulncheck ./...`, pinned in `tools/go.mod` | a known vulnerability in code we actually call |
| UI | `make vuln-ui`: `npm audit --omit=dev --audit-level=high` on `ui/package-lock.json` | a high or critical advisory in a runtime dependency |
| Python SDK | `make vuln-python`: `pip-audit` on the runtime dependencies locked in `sdk/python/uv.lock` | **any** known vulnerability (pip-audit has no severity filter) |

Run all three locally with `make vuln`. `make vuln-selftest` checks that the
gates work. It builds throwaway projects in a temporary directory, each pinned
to a release with a published advisory, and expects every check to fail on them
and pass on this tree. It needs network access and is not run in CI.

What the tools send: none of them uploads source code. `npm audit` sends the
package names and versions from the lockfile to the npm registry. `pip-audit`
looks up each locked package name and version in the PyPI vulnerability API.
`govulncheck` downloads advisory data for our module paths from vuln.go.dev and
analyses the code locally.

CI installs from the committed lockfiles (`npm ci`, `uv sync --frozen`), so
every run, and every audit, sees the same versions. Dependabot
(`.github/dependabot.yml`) opens weekly update PRs for npm, Go modules (root and
`tools/`), the Python SDK (`uv.lock`) and GitHub Actions.

SonarCloud reads `sonar-project.properties`. It skips generated code (`gen/`,
`ui/src/gen/`) and test data. The project key and organization follow
SonarCloud's default naming and must be confirmed when the repository is
linked. The coverage report paths are reserved: CI does not produce coverage
yet. To produce the reports locally:

- Go: `go test -coverprofile=coverage.out ./...`
- Python: `uv run --with pytest-cov pytest --cov=ajs --cov-report=xml:coverage.xml` (from `sdk/python`)
- UI: Vitest runs the component tests (`make test-ui`); coverage into `ui/coverage/lcov.info` is not set up yet.
