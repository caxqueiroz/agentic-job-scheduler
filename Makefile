# Agentic Job Scheduler — developer targets. Run `make help` for a list.

SHELL := /bin/bash
.SHELLFLAGS := -eu -o pipefail -c

# Code generators are pinned in tools/go.mod and run locally with `go tool`.
GOTOOL  := go tool -modfile=tools/go.mod
PYDIR   := sdk/python
UIDIR   := ui
COMPOSE := docker compose -f deploy/compose.yaml
BINS    := api orchestrator mcp ajs
# Paths written by `make generate`; check-generated looks only at these.
GENERATED := gen

.DEFAULT_GOAL := help

.PHONY: help
help: ## Show this help
	@awk 'BEGIN {FS = ":.*## "} /^[a-zA-Z_-]+:.*## / {printf "  %-16s %s\n", $$1, $$2}' $(MAKEFILE_LIST)

## ---- code generation -------------------------------------------------------

.PHONY: generate
generate: generate-proto generate-sql ## Generate Go code from protos (buf) and SQL (sqlc)

.PHONY: generate-proto
generate-proto:
	$(GOTOOL) buf lint
	$(GOTOOL) buf generate

.PHONY: generate-ui
generate-ui: ## Generate the UI's TypeScript code from protos (needs npm install in ui/)
	cd $(UIDIR) && npm run generate

.PHONY: check-generated-ui
check-generated-ui: ## Fail if the UI's generated code differs from what is committed
	@git diff --exit-code -- $(UIDIR)/src/gen || { echo "UI generated code is out of date: run make generate-ui"; exit 1; }
	@untracked="$$(git status --porcelain --untracked-files=all -- $(UIDIR)/src/gen)"; \
	if [ -n "$$untracked" ]; then echo "uncommitted generated files:"; echo "$$untracked"; exit 1; fi

.PHONY: generate-sql
generate-sql:
	@if compgen -G "sql/queries/*.sql" > /dev/null; then \
		$(GOTOOL) sqlc generate; \
	else \
		echo "sqlc: no queries in sql/queries yet, skipping"; \
	fi

.PHONY: check-generated
check-generated: ## Fail if generated code differs from what is committed (incl. new files)
	@git diff --exit-code -- $(GENERATED) || { echo "generated code is out of date: run make generate"; exit 1; }
	@untracked="$$(git status --porcelain --untracked-files=all -- $(GENERATED))"; \
	if [ -n "$$untracked" ]; then echo "uncommitted generated files:"; echo "$$untracked"; exit 1; fi

## ---- build, test, lint ------------------------------------------------------

.PHONY: build
build: ## Build the Go binaries into bin/
	@mkdir -p bin
	@for b in $(BINS); do go build -o bin/$$b ./cmd/$$b; done

.PHONY: test
test: test-go test-python ## Run Go and Python tests

.PHONY: test-go
test-go:
	go test -race ./...

.PHONY: test-python
test-python:
	cd $(PYDIR) && uv run pytest

.PHONY: lint
lint: lint-go lint-python lint-ui ## Run golangci-lint, ruff and eslint

.PHONY: lint-go
lint-go:
	golangci-lint run ./...
	$(GOTOOL) buf lint

.PHONY: lint-python
lint-python:
	cd $(PYDIR) && uv run ruff check . ../../examples ../../deploy && \
		uv run ruff format --check . ../../examples ../../deploy && uv run mypy src

.PHONY: test-ui
test-ui: ## Run the UI component tests (Vitest)
	cd $(UIDIR) && npm test

.PHONY: lint-ui
lint-ui:
	cd $(UIDIR) && npm run lint

## ---- dependency vulnerability checks ---------------------------------------
# Each check exits non-zero on a finding, so CI fails the PR. The *_DIR variables
# let scripts/vuln-selftest.sh point a check at a synthetic project.
GO_DIR         ?= .
UI_DIR         ?= $(UIDIR)
PY_DIR         ?= $(PYDIR)
PIP_AUDIT      := pip-audit==2.10.1
VULN_TMP       ?= $(or $(RUNNER_TEMP),$(TMPDIR),/tmp)

.PHONY: vuln
vuln: vuln-go vuln-ui vuln-python ## Check Go, UI and Python dependencies for known vulnerabilities

.PHONY: vuln-go
vuln-go: ## govulncheck (pinned in tools/go.mod) on reachable Go code
	$(GOTOOL) govulncheck -C $(GO_DIR) ./...

.PHONY: vuln-ui
vuln-ui: ## npm audit of the UI's runtime dependencies (high or critical fails)
	cd $(UI_DIR) && npm audit --omit=dev --audit-level=high

.PHONY: vuln-python
vuln-python: ## pip-audit of the SDK's locked runtime dependencies (any finding fails)
	@req="$$(mktemp "$(VULN_TMP)/ajs-req.XXXXXX")"; trap 'rm -f "$$req"' EXIT; \
	cd $(PY_DIR) && uv export --frozen --no-dev --no-emit-project --format requirements-txt -o "$$req" > /dev/null && \
	uvx $(PIP_AUDIT) --strict --disable-pip --no-deps -r "$$req"

.PHONY: vuln-selftest
vuln-selftest: ## Prove each vuln-* check fails on a synthetic vulnerable project
	bash scripts/vuln-selftest.sh

## ---- database ---------------------------------------------------------------

.PHONY: migrate-up
migrate-up: ## Apply migrations to DATABASE_URL
	@test -n "$${DATABASE_URL:-}" || { echo "DATABASE_URL is not set"; exit 1; }
	$(GOTOOL) goose -dir sql/migrations postgres "$$DATABASE_URL" up

.PHONY: migrate-down
migrate-down: ## Roll back one migration on DATABASE_URL
	@test -n "$${DATABASE_URL:-}" || { echo "DATABASE_URL is not set"; exit 1; }
	$(GOTOOL) goose -dir sql/migrations postgres "$$DATABASE_URL" down

## ---- local stack ------------------------------------------------------------

.PHONY: dev
dev: ## Start the local stack (Temporal, Postgres, API, orchestrator, worker, UI)
	$(COMPOSE) up -d --build

.PHONY: down
down: ## Stop the local stack
	$(COMPOSE) down

.PHONY: smoke
smoke: ## Start the stack on Docker-assigned ports, check every service, stop it
	@export SMOKE_PROJECT="ajs-smoke-$$$$"; \
	trap 'bash deploy/smoke.sh down' EXIT; \
	bash deploy/smoke.sh up && bash deploy/smoke.sh check

.PHONY: e2e
e2e: ## Start the stack on Docker-assigned ports, run the UI's Playwright flow, stop it
	@export SMOKE_PROJECT="ajs-e2e-$$$$"; \
	trap 'bash deploy/smoke.sh down' EXIT; \
	bash deploy/smoke.sh up && bash deploy/smoke.sh e2e

.PHONY: e2e-jobs
e2e-jobs: ## Start the stack, run the example jobs through the API, CLI and MCP, stop it
	@export SMOKE_PROJECT="ajs-e2e-jobs-$$$$"; \
	trap 'bash deploy/smoke.sh down' EXIT; \
	bash deploy/smoke.sh up && bash deploy/smoke.sh check && bash deploy/smoke.sh e2e-jobs

.PHONY: logs
logs: ## Follow logs of the local stack
	$(COMPOSE) logs -f

.PHONY: clean
clean: ## Remove build output
	rm -rf bin
