# Agents working in this repository

Read `SPEC.md` first. It is the source of truth for what we build and in
what order.

## Rules

- One pull request per ticket, with small commits. Open PRs against `main`.
- Every change comes with tests. CI must pass before review.
- Go: `log/slog`, wrapped errors (`fmt.Errorf("...: %w", err)`), early
  returns, table-driven tests, no `any` in interface method parameters.
- Connect-RPC for every API; generate code with `buf` using local plugins
  only (no remote buf.build plugins). Never edit generated code.
- Postgres: sqlc for queries, goose for migrations. Every query on job or
  run data is scoped by namespace.
- Temporal workflows must be deterministic. Add a replay test whenever a
  workflow changes.
- Python: 3.12+, `uv`, type hints, `pytest`.
- Never send code, data or schemas to an outside service. Language model
  providers are off in tests; use the stub provider.
- Never log secrets, tokens, task inputs that may hold secrets, or
  personal data.
- Synthetic data only in tests, fixtures and examples.

## Local development

`make dev` starts Temporal, Postgres, the API, the orchestrator, a Python
worker and the UI with docker compose. `make test` runs the Go and Python
tests. Pick host ports with Docker (`-p 127.0.0.1::PORT`) in tests so
several runs can share a machine.
