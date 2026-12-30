#!/usr/bin/env bash
# Runs the contract tests (linking flow and issue endpoints) against Multica.
# The version is the pinned one of multica.env. To test another version, set
# MULTICA_CONTRACT_IMAGE (image of multica-backend) and MULTICA_CONTRACT_COMMIT
# (start of its commit, as /health gives it).
# It needs Docker with Compose, Go and curl. It generates the development
# code, the JWT secret and the database password of each run, and never
# writes them to a file.
set -euo pipefail

here="$(cd "$(dirname "$0")" && pwd)"
root="$(cd "$here/../.." && pwd)"

# shellcheck source-path=SCRIPTDIR source=multica.env
. "$here/multica.env"
MULTICA_CONTRACT_IMAGE="${MULTICA_CONTRACT_IMAGE:-$MULTICA_PINNED_IMAGE}"
MULTICA_CONTRACT_COMMIT="${MULTICA_CONTRACT_COMMIT:-$MULTICA_PINNED_COMMIT}"
export MULTICA_CONTRACT_IMAGE MULTICA_CONTRACT_COMMIT
echo "Multica image: $MULTICA_CONTRACT_IMAGE (commit $MULTICA_CONTRACT_COMMIT)"

MULTICA_DEV_VERIFICATION_CODE="$(od -An -N4 -tu4 /dev/urandom | awk '{printf "%06d", $1 % 1000000}')"
MULTICA_JWT_SECRET="$(openssl rand -hex 32)"
MULTICA_DB_PASSWORD="$(openssl rand -hex 16)"
MULTICA_CONTRACT_PORT="${MULTICA_CONTRACT_PORT:-58181}"
export MULTICA_DEV_VERIFICATION_CODE MULTICA_JWT_SECRET MULTICA_DB_PASSWORD MULTICA_CONTRACT_PORT
# In GitHub Actions, hide the values of this run in the log.
if [ "${GITHUB_ACTIONS:-}" = "true" ]; then
  echo "::add-mask::$MULTICA_DEV_VERIFICATION_CODE"
  echo "::add-mask::$MULTICA_JWT_SECRET"
  echo "::add-mask::$MULTICA_DB_PASSWORD"
fi

project="multica-mcp-contract-$$"
compose() { docker compose -p "$project" -f "$here/compose.yaml" "$@"; }
trap 'compose down -v >/dev/null 2>&1 || true' EXIT

compose up -d --quiet-pull
url="http://127.0.0.1:${MULTICA_CONTRACT_PORT}"
for _ in $(seq 1 90); do
  if curl -fsS "$url/health" >/dev/null 2>&1; then break; fi
  sleep 2
done
curl -fsS "$url/health" >/dev/null

# The usage test changes a date and runs the rollup of the token use in the
# database, instead of a wait of up to 10 minutes.
db="$(compose ps -q postgres)"

cd "$root"
MULTICA_CONTRACT_URL="$url" MULTICA_CONTRACT_DEV_CODE="$MULTICA_DEV_VERIFICATION_CODE" MULTICA_CONTRACT_DB="$db" \
  go test -count=1 -tags contract -run Contract -v ./internal/linking/ ./internal/multica/
