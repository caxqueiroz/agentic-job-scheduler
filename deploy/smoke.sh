#!/usr/bin/env bash
# Smoke and end-to-end tests for the compose stack with Docker-assigned host
# ports.
# Usage: bash deploy/smoke.sh up|check|e2e|e2e-jobs|logs|down
#   check     every service answers; the API refuses requests without a token
#   e2e       the UI's Playwright flow
#   e2e-jobs  starts the Python worker with a token, deploys the example jobs
#             in sdk/python/examples/e2e.py and checks their runs
#             (deploy/e2e_check.py), then runs every example in examples/
#             through the API, the ajs command line and MCP
#             (deploy/e2e_examples.py; needs go and uv on the host)
# Set SMOKE_PROJECT to a unique compose project name (default: ajs-smoke-$$).
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
project="${SMOKE_PROJECT:-ajs-smoke-$$}"
compose=(docker compose -f "$here/compose.yaml" -f "$here/compose.test.yaml" -p "$project")

# url_for SERVICE CONTAINER_PORT PATH -> http://127.0.0.1:<host port>PATH
url_for() {
  local mapping
  mapping="$("${compose[@]}" port "$1" "$2")"
  if [ -z "$mapping" ]; then
    echo "no host port for $1:$2" >&2
    return 1
  fi
  echo "http://${mapping}$3"
}

# wait_for SERVICE CONTAINER_PORT PATH. The host port is looked up on every
# try: a container that restarts gets a new Docker-assigned port.
wait_for() {
  local url=""
  for _ in $(seq 1 60); do
    if url="$(url_for "$1" "$2" "$3" 2>/dev/null)" && curl -fsS -o /dev/null "$url"; then
      echo "ok $url"
      return 0
    fi
    sleep 2
  done
  echo "timed out waiting for $1:$2$3 (last url: ${url:-none})" >&2
  return 1
}

check() {
  wait_for api 8080 /healthz
  wait_for orchestrator 8081 /healthz
  wait_for mcp 8082 /healthz
  wait_for temporal-ui 8080 /
  wait_for ui 80 /

  wait_for api 9090 /metrics
  wait_for orchestrator 9091 /metrics

  # Every API call needs a token: without one the API answers 401.
  local check status token
  check="$(url_for api 8080 /ajs.v1.HealthService/Check)"
  status="$(curl -sS -o /dev/null -w '%{http_code}' -H 'Content-Type: application/json' -d '{}' "$check")"
  if [ "$status" != "401" ]; then
    echo "HealthService/Check without a token: HTTP $status, want 401" >&2
    return 1
  fi
  echo "ok $check rejects requests without a token"

  # Mint a read token with the bootstrap path, then call the API with it.
  token="$("${compose[@]}" run --rm -T ajs token create --bootstrap \
    --namespace smoke --name smoke --scopes read | awk '/^token:/ {print $2}')"
  if [ -z "$token" ]; then
    echo "ajs token create --bootstrap printed no token" >&2
    return 1
  fi
  curl -fsS -H 'Content-Type: application/json' -H "Authorization: Bearer $token" -d '{}' "$check"
  echo
}

# mint_token NAMESPACE SCOPES prints a new token minted with the bootstrap path.
mint_token() {
  "${compose[@]}" run --rm -T ajs token create --bootstrap \
    --namespace "$1" --name e2e --scopes "$2" | awk '/^token:/ {print $2}'
}

# worker_started succeeds once the Python worker has logged that it polls its
# task queues. (No grep -q in a pipe: with pipefail, SIGPIPE would fail it.)
worker_started() {
  local logs
  logs="$("${compose[@]}" logs --no-color python-worker 2>&1)" || return 1
  [[ "$logs" == *'"worker started"'* ]]
}

# e2e_jobs runs the example jobs end to end, in their own namespace (e2e-jobs)
# so that the UI flow never sees them.
e2e_jobs() {
  local token spec_dir api
  token="$(mint_token e2e-jobs admin)"
  if [ -z "$token" ]; then
    echo "ajs token create --bootstrap printed no token" >&2
    return 1
  fi

  # The worker asks the API for its task queues and stores task logs with
  # this token, so it serves the jobs of the e2e-jobs namespace.
  AJS_API_TOKEN="$token" "${compose[@]}" up -d --no-deps --force-recreate python-worker
  for _ in $(seq 1 60); do
    worker_started && break
    sleep 2
  done
  if ! worker_started; then
    echo "python-worker did not start" >&2
    return 1
  fi
  echo "ok python-worker started"
  wait_for python-worker 9092 /metrics || return 1

  spec_dir="$(mktemp -d)"
  for job in e2e_ok e2e_fail; do
    "${compose[@]}" run --rm --no-deps -T python-worker spec examples.e2e --job "$job" >"$spec_dir/$job.json"
  done
  api="$(url_for api 8080 "")"
  local status=0
  AJS_E2E_TOKEN="$token" python3 -I "$here/e2e_check.py" "$api" "$spec_dir" || status=$?
  e2e_examples "$token" "$spec_dir" "$api" || status=$?
  rm -rf "$spec_dir"
  return "$status"
}

# e2e_examples TOKEN SPEC_DIR API runs every example in examples/ through the
# API, the ajs command line (built here, on the host) and the MCP server
# (deploy/e2e_examples.py). It needs go and uv on the host.
e2e_examples() {
  # Called after ||, so set -e does not apply here: every step checks itself.
  local token="$1" spec_dir="$2" api="$3" repo mcp tool slack bin pair temporal status=0
  repo="$(cd "$here/.." && pwd)"
  for pair in research:research approval_pipeline:approval_pipeline \
    scheduled:digest flaky:flaky_tool client_reports:client_reports \
    catalogue:catalogue; do
    "${compose[@]}" run --rm --no-deps -T python-worker spec "examples.${pair%%:*}" \
      --job "${pair##*:}" >"$spec_dir/${pair##*:}.json" || return 1
  done
  bin="$(mktemp -d)"
  (cd "$repo" && go build -o "$bin/ajs" ./cmd/ajs) || return 1
  mcp="$(url_for mcp 8082 /mcp)" || return 1
  wait_for flaky-tool 8099 /healthz || return 1
  tool="$(url_for flaky-tool 8099 "")" || return 1
  wait_for fake-slack 8098 /healthz || return 1
  slack="$(url_for fake-slack 8098 "")" || return 1
  # The Temporal CLI in the temporal container: the suite triggers the digest
  # schedule with it rather than wait for the next cron tick.
  temporal="$(printf '%q ' "${compose[@]}" exec -T -e TEMPORAL_ADDRESS=temporal:7233 temporal temporal)"
  AJS_E2E_TOKEN="$token" python3 -I "$here/e2e_examples.py" \
    --api "$api" --mcp "$mcp" --tool "$tool" --slack "$slack" --ajs "$bin/ajs" \
    --python "uv run --project $repo/sdk/python python" \
    --spec-dir "$spec_dir" --repo "$repo" \
    --namespace e2e-jobs --temporal "$temporal" || status=$?
  rm -rf "$bin"
  return "$status"
}

# e2e runs the UI's Playwright flow against a started stack. It needs
# `npm ci` and `npm run e2e:install` in ui/ first.
e2e() {
  local api ui token
  wait_for api 8080 /healthz
  wait_for ui 80 /
  api="$(url_for api 8080 "")"
  ui="$(url_for ui 80 "")"
  token="$("${compose[@]}" run --rm -T ajs token create --bootstrap \
    --namespace e2e --name e2e --scopes admin | awk '/^token:/ {print $2}')"
  if [ -z "$token" ]; then
    echo "ajs token create --bootstrap printed no token" >&2
    return 1
  fi
  AJS_E2E_API_URL="$api" AJS_E2E_UI_URL="$ui" AJS_E2E_TOKEN="$token" \
    npm --prefix "$here/../ui" run e2e
}

case "${1:-}" in
  up) "${compose[@]}" up -d --build ;;
  check) check ;;
  e2e) e2e ;;
  e2e-jobs) e2e_jobs ;;
  logs) "${compose[@]}" logs --no-color ;;
  down) "${compose[@]}" down -v ;;
  *) echo "usage: $0 up|check|e2e|e2e-jobs|logs|down" >&2; exit 2 ;;
esac
