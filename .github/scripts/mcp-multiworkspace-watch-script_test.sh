#!/usr/bin/env bash
# check() runs each condition with eval: the single quotes are intentional.
# shellcheck disable=SC2016

# Tests of mcp-multiworkspace-watch.sh with a fake "gh" (testdata/fake-gh).
# They do not call the GitHub API.
# Run: .github/scripts/mcp-multiworkspace-watch-script_test.sh
set -euo pipefail

dir="$(cd "$(dirname "$0")" && pwd)"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
failures=0

mkdir -p "$work/bin" "$work/state"
cp "$dir/testdata/fake-gh" "$work/bin/gh"
chmod +x "$work/bin/gh"

# A value that must never be in an output of the script.
canary="ghs_canary$RANDOM$RANDOM"

export PATH="$work/bin:$PATH"
export FAKE_GH_STATE="$work/state"
export FAKE_GH_FIXTURE="$dir/testdata/upstream.json"
export GH_TOKEN="$canary"
export GITHUB_REPOSITORY="example/tracking"
export GITHUB_STEP_SUMMARY="$work/summary.md"
export UPSTREAM_REPO="multica-ai/multica"
export WATCH_ISSUE="12898"
export WATCH_PR="12905"
export RELEASE_TOPIC_PATTERN="multi-workspace|multiple workspaces|all workspaces|workspace_ids|all_workspaces"
export RELEASE_CONTEXT_PATTERN="mcp|oauth"
export WATCH_LABEL="upstream-watch"
export MARKER_KEY="mcp-multiworkspace-watch"
export WATCH_NOW="2026-12-20T12:00:00Z"
export WATCH_RETRY_DELAYS="0 0 0"

ok() { echo "ok   - $1"; }
fail() { echo "FAIL - $1"; failures=$((failures + 1)); }
check() { if eval "$2"; then ok "$1"; else fail "$1"; fi; }

# run <name>: runs the script and keeps its output in $work/<name>.log.
run() {
  : > "$work/state/calls.log"
  if "$dir/mcp-multiworkspace-watch.sh" > "$work/$1.log" 2>&1; then
    ok "$1: the script ends without error"
  else
    fail "$1: the script ends without error"
    sed 's/^/       /' "$work/$1.log"
  fi
}

comments() { if [ -f "$work/state/comments.jsonl" ]; then wc -l < "$work/state/comments.jsonl"; else echo 0; fi; }
# calls <method and path>: the number of these calls in the last run.
calls() { grep -cxF "$1" "$work/state/calls.log" || true; }
writes() { grep -cvE '^GET ' "$work/state/calls.log" || true; }

run first
check "first: creates the label" '[ -f "$work/state/label" ]'
check "first: creates 1 tracking issue with the label" \
  '[ "$(jq "[.[] | select(.labels[].name == \"upstream-watch\")] | length" "$work/state/issues.json")" = 1 ]'
check "first: the issue has the marker with the time of the run" \
  'jq -e ".[0].body | contains(\"<!-- mcp-multiworkspace-watch last-notice: 2026-12-20T12:00:00Z -->\")" "$work/state/issues.json" > /dev/null'
check "first: no comment" '[ "$(comments)" = 0 ]'

run second
check "second, without changes: no comment" '[ "$(comments)" = 0 ]'
check "second, without changes: no write" '[ "$(writes)" = 0 ]'
check "second, without changes: still 1 tracking issue" '[ "$(jq length "$work/state/issues.json")" = 1 ]'

# Simulated change: an old marker.
jq '.[0].body |= sub("last-notice: [^ ]+ -->"; "last-notice: 2026-12-17T00:00:00Z -->")' \
  "$work/state/issues.json" > "$work/state/tmp.json"
mv "$work/state/tmp.json" "$work/state/issues.json"
run old-marker
check "old marker: 1 comment" '[ "$(comments)" = 1 ]'
check "old marker: the comment lists the movement" \
  'jq -e "select(.issue == 1) | .body | contains(\"mergeado\")" "$work/state/comments.jsonl" > /dev/null'
check "old marker: the marker moves to the time of the run" \
  'jq -e ".[0].body | contains(\"last-notice: 2026-12-20T12:00:00Z\")" "$work/state/issues.json" > /dev/null'

run after-notice
check "after the notice, without changes: still 1 comment" '[ "$(comments)" = 1 ]'

check "no write to multica-ai/multica" \
  '! grep -E "^(POST|PATCH|PUT|DELETE) repos/multica-ai/" "$work/state/all-calls.log" > /dev/null'
check "the token is in no output" \
  '! grep -rF "$canary" "$work"/*.log "$work/summary.md" "$work/state" > /dev/null'

# An invalid marker stops the run without a write.
jq '.[0].body |= sub("last-notice: [^ ]+ -->"; "last-notice: yesterday -->")' \
  "$work/state/issues.json" > "$work/state/tmp.json"
mv "$work/state/tmp.json" "$work/state/issues.json"
: > "$work/state/calls.log"
if "$dir/mcp-multiworkspace-watch.sh" > "$work/invalid.log" 2>&1; then
  fail "invalid marker: the script fails"
else
  ok "invalid marker: the script fails"
fi
check "invalid marker: no write" '[ "$(writes)" = 0 ]'

# An older issue with the label and the marker, from another author.
rm -f "$work"/state/*
jq -n '[{number: 1, title: "x", user: {login: "someone"}, labels: [{name: "upstream-watch"}],
  body: "<!-- mcp-multiworkspace-watch last-notice: 2026-12-17T00:00:00Z -->"}]' > "$work/state/issues.json"
run other-author
check "other author: no comment in that issue" '[ "$(comments)" = 0 ]'
check "other author: creates its own tracking issue" \
  'jq -e "length == 2 and .[1].user.login == \"github-actions[bot]\"" "$work/state/issues.json" > /dev/null'

# A temporary error of the API in a read.
reviews="GET repos/multica-ai/multica/pulls/12905/reviews"
rm -f "$work"/state/*
echo "$reviews|3|No server is currently available (HTTP 503)" > "$work/state/fail"
run temporary-error
check "temporary error: 3 retries" '[ "$(calls "$reviews")" = 4 ]'
check "temporary error: the output of a failed call is not used" \
  'jq -e ".[0].body | contains(\"Revisiones del PR: 1.\")" "$work/state/issues.json" > /dev/null'

# run_fails <name>: the script must end with an error and without a write.
run_fails() {
  : > "$work/state/calls.log"
  if "$dir/mcp-multiworkspace-watch.sh" > "$work/$1.log" 2>&1; then
    fail "$1: the script fails"
  else
    ok "$1: the script fails"
  fi
  check "$1: no write" '[ "$(writes)" = 0 ]'
}

rm -f "$work"/state/*
echo "$reviews|9|No server is currently available (HTTP 503)" > "$work/state/fail"
run_fails long-error
check "long error: stops after 3 retries" '[ "$(calls "$reviews")" = 4 ]'
check "long error: the log has the error of gh" 'grep -q "HTTP 503" "$work/long-error.log"'

rm -f "$work"/state/*
echo "$reviews|9|Not Found (HTTP 404)" > "$work/state/fail"
run_fails permanent-error
check "permanent error: no retry" '[ "$(calls "$reviews")" = 1 ]'

# An error in the read of the labels does not mean that the label is missing.
rm -f "$work"/state/*
touch "$work/state/label"
echo "GET repos/example/tracking/labels|9|No server is currently available (HTTP 503)" > "$work/state/fail"
run_fails label-error

# A write is not repeated: GitHub can create the issue and then answer 5xx.
rm -f "$work"/state/*
echo "POST repos/example/tracking/issues|1|Server Error (HTTP 502)" > "$work/state/fail"
: > "$work/state/calls.log"
if "$dir/mcp-multiworkspace-watch.sh" > "$work/write-error.log" 2>&1; then
  fail "write error: the script fails"
else
  ok "write error: the script fails"
fi
check "write error: 1 write of the issue" '[ "$(calls "POST repos/example/tracking/issues")" = 1 ]'

check "the token is in no output of the runs with errors" \
  '! grep -rF "$canary" "$work"/*.log "$work/summary.md" "$work/state" > /dev/null'

if [ "$failures" -ne 0 ]; then
  echo "$failures test(s) failed"
  exit 1
fi
echo "all tests passed"
