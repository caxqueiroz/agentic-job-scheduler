#!/usr/bin/env bash
# Smoke test for the compose stack with Docker-assigned host ports.
# Usage: bash deploy/smoke.sh up|check|logs|down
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

  if [ -z "$("${compose[@]}" ps python-worker --status running --quiet)" ]; then
    echo "python-worker is not running" >&2
    return 1
  fi
  echo "ok python-worker running"
}

# e2e runs the UI's Playwright flow against a started stack. It needs
# `npm ci` and `npm run e2e:install` in ui/ first.
e2e() {
  local api ui token
  wait_for "$(url_for api 8080 /healthz)"
  wait_for "$(url_for ui 80 /)"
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
  logs) "${compose[@]}" logs --no-color ;;
  down) "${compose[@]}" down -v ;;
  *) echo "usage: $0 up|check|e2e|logs|down" >&2; exit 2 ;;
esac
