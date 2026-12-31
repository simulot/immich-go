#!/bin/bash
# Bring up the e2e Immich instance.
#
# Arguments are passed to e2e-provision.sh. See `e2e-start.sh --help`.

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

# The launch file updater calls the API, so it needs the port given on the
# command line: it must never talk to another Immich on the default port.
port="${E2E_PORT:-2283}"
previous=""
for arg in "$@"; do
  case "${arg}" in
    -h|--help) exec "${SCRIPT_DIR}/e2e-provision.sh" --help ;;
  esac
  if [ "${previous}" = "--port" ]; then
    port="${arg}"
  fi
  previous="${arg}"
done

"${SCRIPT_DIR}/e2e-provision.sh" "$@"

# Optional: point the local VS Code launch file at a new admin API key.
# The updater skips when the file is absent, and refuses to touch a tracked file.
if ! E2E_PORT="${port}" "${SCRIPT_DIR}/../update-launch-with-key.sh"; then
  echo "warning: .vscode/launch.json was not updated; the instance is up" >&2
fi
