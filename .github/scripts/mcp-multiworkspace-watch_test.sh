#!/usr/bin/env bash
# The jq expressions have Markdown code spans: the backticks are literal text.
# shellcheck disable=SC2016

# Tests of mcp-multiworkspace-watch.jq with the fixture testdata/upstream.json.
# Run: .github/scripts/mcp-multiworkspace-watch_test.sh
set -euo pipefail

dir="$(cd "$(dirname "$0")" && pwd)"
filter="$dir/mcp-multiworkspace-watch.jq"
fixture="$dir/testdata/upstream.json"
failures=0

# run <since or empty> prints the output of the filter for the fixture.
run() {
  jq --arg since "$1" '.since = (if $since == "" then null else $since end)' "$fixture" \
    | jq -f "$filter"
}

# check <name> <json> <jq expression that must be true>
check() {
  if echo "$2" | jq -e "$3" > /dev/null; then
    echo "ok   - $1"
  else
    echo "FAIL - $1"
    echo "       expression: $3"
    failures=$((failures + 1))
  fi
}

first="$(run "")"
check "first run: no comment" "$first" '.moved == false and .comment == null'
check "first run: the body has the marker with the time of the run" "$first" \
  '.body | contains("<!-- mcp-multiworkspace-watch last-notice: 2026-12-20T12:00:00Z -->")'
check "first run: the body has the state of the issue" "$first" \
  '.body | contains("Issue `#12898`: abierto")'
check "first run: the body has the state of the PR" "$first" \
  '.body | contains("PR `#12905`: mergeado")'
check "first run: the body counts 1 submitted review" "$first" \
  '.body | contains("Revisiones del PR: 1")'
check "first run: the body lists the releases that mention the topic" "$first" \
  '.body | contains("`v0.17.0`, `v0.16.5@evil")'

none="$(run "2026-12-20T11:00:00Z")"
check "no movement after the marker: no comment" "$none" '.moved == false and .comment == null and .movements == []'
check "no movement: the body keeps the marker of the input" "$none" \
  '.body | contains("last-notice: 2026-12-20T11:00:00Z")'

old="$(run "2026-12-17T00:00:00Z")"
check "old marker: there is movement" "$old" '.moved == true and (.comment | type == "string")'
check "old marker: 10 movements" "$old" '.movements | length == 10'
check "old marker: sorted by time" "$old" '.movements | map(.at) == (map(.at) | sort)'
check "old marker: the issue was closed" "$old" \
  '[.movements[] | select(.kind == "state" and (.text | contains("Issue `#12898`: cerrado")))] | length == 1'
check "old marker: the issue was reopened" "$old" \
  '[.movements[] | select(.kind == "state" and (.text | contains("Issue `#12898`: reabierto")))] | length == 1'
check "old marker: the PR was merged, without a second closed line" "$old" \
  '([.movements[] | select(.text | startswith("PR `#12905`: mergeado"))] | length == 1)
   and ([.movements[] | select(.text | startswith("PR `#12905`: cerrado"))] | length == 0)'
check "old marker: an event after the run is not counted" "$old" \
  '[.movements[] | select(.text | startswith("PR `#12905`: reabierto"))] | length == 0'
check "old marker: 1 submitted review, not the pending one" "$old" \
  '[.movements[] | select(.kind == "review")] | length == 1'
check "old marker: comments of OWNER, MEMBER and COLLABORATOR only" "$old" \
  '[.movements[] | select(.kind == "comment") | .text] | length == 3'
check "old marker: no comment of NONE or CONTRIBUTOR" "$old" \
  '.comment | (contains("random-user") or contains("multica-team") or contains("vercel")) | not'
check "old marker: releases with the topic and mcp or oauth on one line, or with a reference to the issue or the PR" "$old" \
  '[.movements[] | select(.kind == "release") | .text] | .[0] == "Release `v0.16.3` menciona el tema" and .[2] == "Release `v0.17.0` menciona el tema"'
check "old marker: a backtick in an upstream value does not close the code span" "$old" \
  '[.movements[] | select(.kind == "release") | .text][1] == "Release `v0.16.5@evil [x](https://github.com/multica-ai/multica/issues/1)` menciona el tema"'
check "old marker: the comment has the window" "$old" \
  '.comment | contains("2026-12-17T00:00:00Z") and contains("2026-12-20T12:00:00Z")'
check "old marker: the body gets the new marker" "$old" \
  '.body | contains("last-notice: 2026-12-20T12:00:00Z")'
check "old marker: the comment has the links" "$old" \
  '.comment | contains("https://github.com/multica-ai/multica/pull/12905#pullrequestreview-7")'

# GitHub notifies a user for each @login and adds a reference to the upstream
# timeline for each link to an issue or a PR. The text must not do either.
for name in first old; do
  out="${!name}"
  check "$name: no @mention" "$out" \
    '[.body, (.comment // "")] | map(gsub("`[^`]*`"; "") | test("@[A-Za-z0-9]")) | any | not'
  check "$name: every upstream link is in a code span" "$out" \
    '[.body, (.comment // "")] | map(gsub("`[^`]*`"; "") | test("github\\.com/multica-ai")) | any | not'
  check "$name: every #number is in a code span" "$out" \
    '[.body, (.comment // "")] | map(gsub("`[^`]*`"; "") | test("#[0-9]")) | any | not'
done

if jq '.since = "yesterday"' "$fixture" | jq -f "$filter" > /dev/null 2>&1; then
  echo "FAIL - an invalid marker must stop the filter"
  failures=$((failures + 1))
else
  echo "ok   - an invalid marker stops the filter"
fi

if [ "$failures" -ne 0 ]; then
  echo "$failures test(s) failed"
  exit 1
fi
echo "all tests passed"
