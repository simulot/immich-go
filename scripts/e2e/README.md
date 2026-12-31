# E2E Immich instance

Scripts that bring up a disposable Immich instance for the end-to-end tests.

The instance has its own compose project (`immich-e2e`) and its own container
names. It never touches another Immich install on the machine. Its API listens
on `127.0.0.1` only, because the test credentials are well known.

The containers run **rootless** by default: they use the developer's uid/gid,
drop `NET_RAW` and set `no-new-privileges`, as in Immich's
`docker/docker-compose.rootless.yml`. The bind mounts stay owned by the
developer, so `e2e-cleanup.sh` does not need `sudo`.

## Prerequisites

- Docker with Compose v2 (`docker compose version`)
- `curl`
- Go, to run the tests
- Network access to `github.com/immich-app/immich` for the compose file and images

## Quick start

```bash
# Provision the instance, and wait for the API
scripts/e2e/e2e-start.sh

# Run the e2e tests
go test -v -count=1 -tags=e2e -timeout=10m ./internal/e2e/client/

# Reset the data between runs (users and API keys are kept)
scripts/e2e/e2e-reset.sh

# Remove the instance and its volumes
scripts/e2e/e2e-cleanup.sh
```

On a machine where `docker` is the podman shim (rootless podman), use
`e2e-start.sh --no-rootless`: the default `user:` mapping remaps the container
uid, and the database container then fails to `chmod` its bind mount. With
`--no-rootless`, the "root" of the containers is your own user through podman's
user namespace, so the data stays yours.

Keep `-count=1`: Go caches the test results, and doesn't see that the server
has changed.

The test data is tracked in git, under `internal/e2e/client/DATA`. A fresh clone
runs the whole suite without any other download.

CI runs the same scripts and the same `go test` command: see
`.github/workflows/e2e-tests.yml` for the full suite, and the `e2e-smoke` job of
`.github/workflows/pr-fast-feedback.yml` for the subset that runs on every PR.

## Credentials

The scripts create no user. `TestMain`, in `internal/e2e/client/common_test.go`,
creates the admin `admin@immich.app` through the API, or logs in when a previous
run has created it, then creates an API key for the run. Each test creates its
own user and key the same way. The credentials live only in memory.

The tests read these environment variables:

| Variable | Default |
|---|---|
| `e2e_url` | `http://localhost:2283` |
| `e2e_admin_password` | `admin` |

## Options

| Option | Environment variable | Default |
|---|---|---|
| `--install-dir DIR` | `E2E_INSTALL_DIR` | `internal/e2e/testdata/immich-server` |
| `--port PORT` | `E2E_PORT` | `2283` |
| `--version TAG` | `E2E_VERSION` | content of `scripts/e2e/immich.version` |
| `--force` (provision) | | refuse to replace an existing instance |
| `--no-rootless` (provision) | `E2E_ROOTLESS=false` | containers run as the current uid/gid |
| | `E2E_UID`, `E2E_GID` | `id -u`, `id -g` |
| `--yes` (cleanup) | | ask for confirmation |

`e2e-start.sh` passes its arguments to `e2e-provision.sh`. When you change the
port, give the address to the tests: `e2e_url=http://localhost:PORT go test ...`.

The Immich release is pinned in `scripts/e2e/immich.version`, for the local runs
and for CI. Edit this file to move to another release. The compose file and the
images both come from that release tag, so they cannot drift apart. To test
another Immich version once:

```bash
scripts/e2e/e2e-start.sh --version v3.3.3
```

## What each script does

| Script | Purpose |
|---|---|
| `e2e-start.sh` | Calls `e2e-provision.sh`, then puts a new admin API key in `.vscode/launch.json` when it exists |
| `e2e-provision.sh` | Downloads the compose file for the pinned release, writes a compose override, pulls the images, starts the services, waits for the API |
| `e2e-reset.sh` | Stops the server, deletes assets, albums, stacks, tags and people from the database, restarts the server |
| `e2e-cleanup.sh` | Removes the e2e containers and the volumes of the e2e project, then removes the install directory |
| `immich.version` | The pinned Immich release |
| `lib/common.sh` | Shared settings and helpers, sourced by the other scripts |

## Safety

- Every compose call uses `-p immich-e2e` and explicit `-f` files. The scripts
  never act on the `immich` project of a real installation.
- The container names are prefixed with the project name.
- `e2e-cleanup.sh` removes only the volumes attached to the e2e project, selected
  by their `com.docker.compose.project` label. It does not run
  `docker system prune` and does not remove volumes by name pattern.
- `e2e-reset.sh` resolves the database container from the e2e project. It has no
  fallback to other Postgres containers.
- `e2e-provision.sh` refuses to delete an existing instance without `--force`.
- `e2e-cleanup.sh` asks for confirmation unless `--yes` is given.
- Files created by the containers may be owned by root. The cleanup script then
  prints the `sudo rm -rf` command instead of running `sudo` itself.

## Troubleshooting

```bash
# Status of the e2e containers
docker compose -p immich-e2e ps

# Logs of the server
docker compose -p immich-e2e logs --tail=100 immich-server

# Check the API
curl -s http://localhost:2283/api/server/ping
```
