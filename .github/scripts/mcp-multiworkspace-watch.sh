#!/usr/bin/env bash
# Watches the support of several workspaces in the official MCP of Multica and
# writes the result in a tracking issue of this repo. docs/upstream-watch.md
# explains the control.
#
# It only reads UPSTREAM_REPO. It writes only issues of GITHUB_REPOSITORY.
# gh reads the token from GH_TOKEN. This script never prints it.
set -euo pipefail

: "${GITHUB_REPOSITORY:?}"
: "${UPSTREAM_REPO:?}"
: "${WATCH_ISSUE:?}"
: "${WATCH_PR:?}"
: "${RELEASE_TOPIC_PATTERN:?}"
: "${RELEASE_CONTEXT_PATTERN:?}"
: "${WATCH_LABEL:?}"
: "${MARKER_KEY:?}"

dir="$(cd "$(dirname "$0")" && pwd)"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

# The window of this run ends now. An event after this time goes to the next run.
# WATCH_NOW is only for the tests.
now="${WATCH_NOW:-$(date -u +%Y-%m-%dT%H:%M:%SZ)}"

# 1. Find the tracking issue: open, with the label and the marker. The oldest
# one wins.
gh api --paginate "repos/${GITHUB_REPOSITORY}/issues?state=open&labels=${WATCH_LABEL}&per_page=100" \
  | jq -s --arg key "<!-- ${MARKER_KEY} last-notice: " \
    '[.[][] | select(.pull_request == null and ((.body // "") | contains($key)))] | sort_by(.number) | first // empty' \
  > "$work/tracking.json"

since=""
if [ -s "$work/tracking.json" ]; then
  number="$(jq -r .number "$work/tracking.json")"
  since="$(jq -r --arg key "$MARKER_KEY" \
    '.body | capture("<!-- " + $key + " last-notice: (?<t>[^ ]+) -->").t' "$work/tracking.json")"
  echo "Tracking issue: #${number}. Last notice: ${since}."
else
  echo "No open tracking issue with the label ${WATCH_LABEL}."
fi

# 2. Read the upstream state. Only GET requests.
up="repos/${UPSTREAM_REPO}"
gh api "${up}/issues/${WATCH_ISSUE}" > "$work/issue.json"
gh api --paginate "${up}/issues/${WATCH_ISSUE}/events?per_page=100" | jq -s 'add // []' > "$work/issue_events.json"
gh api --paginate "${up}/issues/${WATCH_ISSUE}/comments?per_page=100" | jq -s 'add // []' > "$work/issue_comments.json"
gh api "${up}/pulls/${WATCH_PR}" > "$work/pr.json"
gh api --paginate "${up}/issues/${WATCH_PR}/events?per_page=100" | jq -s 'add // []' > "$work/pr_events.json"
gh api --paginate "${up}/issues/${WATCH_PR}/comments?per_page=100" | jq -s 'add // []' > "$work/pr_comments.json"
gh api --paginate "${up}/pulls/${WATCH_PR}/reviews?per_page=100" | jq -s 'add // []' > "$work/pr_reviews.json"
gh api --paginate "${up}/releases?per_page=100" | jq -s 'add // []' > "$work/releases.json"

jq -n \
  --arg since "$since" --arg now "$now" --arg key "$MARKER_KEY" --arg topic "$RELEASE_TOPIC_PATTERN" --arg context "$RELEASE_CONTEXT_PATTERN" \
  --slurpfile issue "$work/issue.json" \
  --slurpfile issue_events "$work/issue_events.json" \
  --slurpfile issue_comments "$work/issue_comments.json" \
  --slurpfile pr "$work/pr.json" \
  --slurpfile pr_events "$work/pr_events.json" \
  --slurpfile pr_comments "$work/pr_comments.json" \
  --slurpfile pr_reviews "$work/pr_reviews.json" \
  --slurpfile releases "$work/releases.json" \
  '{since: (if $since == "" then null else $since end), now: $now,
    marker_key: $key, topic_pattern: $topic, context_pattern: $context,
    issue: $issue[0], issue_events: $issue_events[0], issue_comments: $issue_comments[0],
    pr: $pr[0], pr_events: $pr_events[0], pr_comments: $pr_comments[0],
    pr_reviews: $pr_reviews[0], releases: $releases[0]}' \
  | jq -f "$dir/mcp-multiworkspace-watch.jq" > "$work/result.json"

# 3. Write the result.
if [ -z "$since" ]; then
  if ! gh api "repos/${GITHUB_REPOSITORY}/labels/${WATCH_LABEL}" > /dev/null 2>&1; then
    gh api -X POST "repos/${GITHUB_REPOSITORY}/labels" \
      -f name="$WATCH_LABEL" -f color=c5def5 \
      -f description="Seguimiento automático de un tema upstream" > /dev/null
  fi
  url="$(jq --arg label "$WATCH_LABEL" \
    '{title: "Upstream: soporte de varios workspaces en el MCP oficial de Multica", body: .body, labels: [$label]}' \
    "$work/result.json" \
    | gh api -X POST "repos/${GITHUB_REPOSITORY}/issues" --input - --jq .html_url)"
  echo "Created the tracking issue: ${url}"
  echo "Created the tracking issue: ${url}" >> "${GITHUB_STEP_SUMMARY:-/dev/null}"
  exit 0
fi

if [ "$(jq -r .moved "$work/result.json")" != "true" ]; then
  echo "No upstream movement between ${since} and ${now}. Nothing to do."
  echo "No upstream movement between ${since} and ${now}." >> "${GITHUB_STEP_SUMMARY:-/dev/null}"
  exit 0
fi

# The comment goes first, the new marker after it. If the update of the marker
# fails, the next run repeats the notice: a repeated notice is better than a
# lost one.
url="$(jq '{body: .comment}' "$work/result.json" \
  | gh api -X POST "repos/${GITHUB_REPOSITORY}/issues/${number}/comments" --input - --jq .html_url)"
jq '{body: .body}' "$work/result.json" \
  | gh api -X PATCH "repos/${GITHUB_REPOSITORY}/issues/${number}" --input - > /dev/null
echo "Upstream movement: $(jq '.movements | length' "$work/result.json") item(s). Comment: ${url}"
echo "Upstream movement: $(jq '.movements | length' "$work/result.json") item(s). Comment: ${url}" >> "${GITHUB_STEP_SUMMARY:-/dev/null}"
