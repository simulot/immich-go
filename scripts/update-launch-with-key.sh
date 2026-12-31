#!/bin/bash
# Put an admin API key of the e2e instance into the local VS Code launch
# configuration.
#
# The file is optional: the script exits 0 when it is absent. The file must be
# git-ignored, so the key cannot be committed by accident. The key is never
# printed.
#
# The key is created through the API of the e2e instance. The admin is created
# too when the instance has none yet, with the credentials that the e2e tests
# use (see internal/e2e/client/common_test.go).
#
# Environment:
#   E2E_PORT             loopback port of the e2e instance (default: 2283)
#   e2e_admin_password   password of admin@immich.app (default: admin)

set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
LAUNCH="${ROOT}/.vscode/launch.json"
API="http://localhost:${E2E_PORT:-2283}/api"
ADMIN_EMAIL="admin@immich.app"
ADMIN_PASSWORD="${e2e_admin_password:-admin}"

if [ ! -f "${LAUNCH}" ]; then
  echo "skipped: ${LAUNCH} does not exist"
  exit 0
fi

if git -C "${ROOT}" ls-files --error-unmatch -- .vscode/launch.json >/dev/null 2>&1; then
  echo "refused: .vscode/launch.json is tracked by git; it must not receive an API key" >&2
  exit 1
fi

if ! git -C "${ROOT}" check-ignore -q .vscode/launch.json; then
  echo "refused: .vscode/launch.json is not git-ignored" >&2
  exit 1
fi

# post PATH BODY [curl options]: post a JSON body, print the response.
# The body goes through stdin, to keep the password out of the process list.
post() {
  local path="$1" body="$2"
  shift 2
  printf '%s' "${body}" |
    curl -sf -X POST -H 'Content-Type: application/json' --data-binary @- "$@" "${API}${path}"
}

# json_string FIELD: print the value of a string field of the JSON on stdin.
json_string() {
  sed -n 's/.*"'"$1"'":"\([^"]*\)".*/\1/p'
}

# Escape the characters that are special in a JSON string.
PASSWORD_JSON="$(printf '%s' "${ADMIN_PASSWORD}" | sed 's/[\\"]/\\&/g')"
LOGIN='"email":"'"${ADMIN_EMAIL}"'","password":"'"${PASSWORD_JSON}"'"'

# The sign-up is refused when the instance already has an admin: just log in.
post /auth/admin-sign-up "{${LOGIN},\"name\":\"e2e admin\"}" >/dev/null || true

TOKEN="$(post /auth/login "{${LOGIN}}" | json_string accessToken)" || TOKEN=""
if [ -z "${TOKEN}" ]; then
  echo "failed: can't log in as ${ADMIN_EMAIL} on ${API}" >&2
  exit 1
fi

KEY="$(post /api-keys '{"name":"vscode-launch","permissions":["all"]}' \
  -H "Authorization: Bearer ${TOKEN}" | json_string secret)" || KEY=""
if [ -z "${KEY}" ]; then
  echo "failed: can't create an admin API key on ${API}" >&2
  exit 1
fi

# Escape the characters that are special in a sed replacement.
ESCAPED="$(printf '%s' "${KEY}" | sed 's/[&|\\]/\\&/g')"

sed -i.bak -E "s|(--api-key=)[^\"]*|\1${ESCAPED}|g" "${LAUNCH}"
rm -f "${LAUNCH}.bak"

echo "updated ${LAUNCH}"
