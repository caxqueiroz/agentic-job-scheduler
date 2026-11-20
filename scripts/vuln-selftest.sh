#!/usr/bin/env bash
# Proves that each dependency vulnerability check fails on a known vulnerability.
#
# For every ecosystem it writes a tiny synthetic project into a temporary
# directory, pinned to a release with a published advisory, runs the matching
# `make vuln-*` target against it and expects a non-zero exit. It then runs the
# same targets on the real tree and expects them to pass. The vulnerable
# projects are never committed, so they cannot raise alerts on this repository.
#
# Usage: scripts/vuln-selftest.sh [go|ui|python ...]   (default: all three)
# Needs network access to download the pinned packages and advisory data.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
work="$(mktemp -d "${TMPDIR:-/tmp}/ajs-vuln-selftest.XXXXXX")"
trap 'rm -rf "$work"' EXIT

failures=0

# expect_fail <name> <make target> <VAR=dir>
expect_fail() {
	local name="$1" target="$2" var="$3"
	echo "== $name: $target on a synthetic vulnerable project (must fail)"
	if make -s -C "$root" "$target" "$var" > "$work/$name.log" 2>&1; then
		echo "FAIL: $target passed on a known-vulnerable project; the gate does not work"
		cat "$work/$name.log"
		failures=$((failures + 1))
	else
		echo "ok: $target failed as expected"
		grep -E -i -m 5 'GO-[0-9]{4}-|GHSA-|PYSEC-|CVE-|severity' "$work/$name.log" || true
	fi
}

# expect_pass <name> <make target>
expect_pass() {
	local name="$1" target="$2"
	echo "== $name: $target on the real tree (must pass)"
	if make -s -C "$root" "$target"; then
		echo "ok: $target passed"
	else
		echo "FAIL: $target found vulnerabilities in this repository"
		failures=$((failures + 1))
	fi
}

selftest_go() {
	# golang.org/x/text v0.3.7: GO-2022-1059 (language.ParseAcceptLanguage),
	# reachable from main. govulncheck only reports vulnerable symbols the code calls.
	local dir="$work/go"
	mkdir -p "$dir"
	cat > "$dir/go.mod" <<'EOF'
module example.com/vulnselftest

go 1.22

require golang.org/x/text v0.3.7
EOF
	cat > "$dir/main.go" <<'EOF'
package main

import (
	"fmt"

	"golang.org/x/text/language"
)

func main() {
	tags, _, err := language.ParseAcceptLanguage("en-US,en;q=0.9")
	fmt.Println(tags, err)
}
EOF
	go -C "$dir" mod tidy
	expect_fail go vuln-go "GO_DIR=$dir"
	expect_pass go vuln-go
}

selftest_ui() {
	# lodash 4.17.20: GHSA-35jh-r3h4-6jhm (command injection, high).
	local dir="$work/ui"
	mkdir -p "$dir"
	cat > "$dir/package.json" <<'EOF'
{
  "name": "vuln-selftest",
  "private": true,
  "version": "0.0.0",
  "dependencies": { "lodash": "4.17.20" }
}
EOF
	(cd "$dir" && npm install --package-lock-only --ignore-scripts --no-audit --no-fund > /dev/null)
	expect_fail ui vuln-ui "UI_DIR=$dir"
	expect_pass ui vuln-ui
}

selftest_python() {
	# requests 2.19.1: PYSEC-2018-28 / CVE-2018-18074.
	local dir="$work/python"
	mkdir -p "$dir"
	cat > "$dir/pyproject.toml" <<'EOF'
[project]
name = "vuln-selftest"
version = "0.0.0"
requires-python = ">=3.12"
dependencies = ["requests==2.19.1"]
EOF
	(cd "$dir" && uv lock --quiet)
	expect_fail python vuln-python "PY_DIR=$dir"
	expect_pass python vuln-python
}

targets=("$@")
[ "${#targets[@]}" -gt 0 ] || targets=(go ui python)
for t in "${targets[@]}"; do
	case "$t" in
	go) selftest_go ;;
	ui) selftest_ui ;;
	python) selftest_python ;;
	*)
		echo "unknown check: $t (want go, ui or python)" >&2
		exit 2
		;;
	esac
done

if [ "$failures" -gt 0 ]; then
	echo "vuln-selftest: $failures problem(s)"
	exit 1
fi
echo "vuln-selftest: every check fails on a known vulnerability and passes on this tree"
