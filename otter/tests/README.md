# Otter tests

The test suite has two layers: an always-local suite behind `make tests`, and
opt-in end-to-end scripts that exercise a real container manager.

## Local suite

From `otter/`:

```sh
make tests
```

`tests` is a phony aggregate: it runs `make test` (`go vet ./...` plus
`go test -v ./...`) and then `tests-local`, which runs:

| Check | What it does |
| --- | --- |
| `tests/golang/check.sh` | `go build ./...`, `go vet ./...`, `go mod verify`, `golangci-lint run`, standalone `staticcheck` when installed, and temporary Go test overlays for the CLI, runtime adapters, and container lifecycle |
| `tests/python/check.py` | Renders the embedded help screens with `NO_COLOR=1` and compares stdout byte-for-byte. It also checks in-container initialization, exports, and diagnostics. |
| `tests/shellcheck/check.sh` | Shellchecks shipped shell assets, image scripts and all test scripts |
| `tests/scripts/check.sh` | Release-version validation, otter-init `pipefail`, VideoLAN key and locale-detection regressions, and image-pipeline properties-writer queue and base-image preflight checks in throwaway copies |
| `tests/e2e/cli/check.sh` | CLI smoke/negative cases using an isolated `HOME` and a fake `podman`; no real runtime, root or network |
| `tests/e2e/backup/check.sh` | Container-free backup/restore negative cases with an isolated `HOME`; verifies strict archive rejection and no registry queries |
| `tests/e2e/images/check.sh` | Validates `images/images.json` and `images/images-properties.json` (enabled build metadata and architecture-matched sizes), then compares the catalog with `otter registry list --json` |
| `tests/holt/check.sh` | Holt's live box list against a fake `otter daemon watch` that splits JSON and UTF-8 across chunks, writes stderr diagnostics, loses the daemon and comes back; the Registry and Cleanup pages in a headless Electron; skipped without Node or `holt/node_modules` |

A helper built for these checks is compiled into a temporary directory, so the
suite does not use or overwrite `bin/otter`. Set `OTTER_BIN=/path/to/otter` to
reuse an existing binary. Missing optional tools (`golangci-lint`,
`staticcheck`, `shellcheck`) are reported as `SKIP` instead of failing.

No part of `make tests` needs sudo, a container daemon or registry access.

## Container end-to-end checks

The scripts in `e2e/ci/` exercise common CLI operations against a real
container manager. The distro scripts are:

| Script | Test image |
| --- | --- |
| `alpine.sh` | Alpine |
| `arch.sh` | Arch Linux (skipped on arm64) |
| `fedora.sh` | Fedora |
| `gentoo.sh` | Gentoo |
| `rocky.sh` | Rocky Linux |
| `tumbleweed.sh` | openSUSE Tumbleweed |
| `ubuntu.sh` | Ubuntu |
| `void.sh` | Void Linux |

Each script accepts a runtime and mode:

```sh
bash otter/tests/e2e/ci/alpine.sh podman rootless
```

Runtimes are `podman`, `docker` and `nerdctl`; modes are `rootless` and
`rootful`; all six combinations are supported. Invalid values exit 2. Missing
runtimes, a missing `otter` binary and distro/architecture mismatches print an
explicit `SKIP` line and exit 0.
Docker rootless runs require a rootless daemon selected by the active Docker
context or `DOCKER_HOST`. The harness skips if the selected daemon is rootful.

By default these scripts are **read-only**: they check `registry list`, `list`
and a negative `inspect` case, and print `SKIP` for the mutating steps. Set
`OTTER_E2E_MUTATE=1` to run the full create/start/clone/remove flow locally.
CI sets `CI=true`, so the workflow jobs keep running the full flow. Rootful
mode needs permission to run the selected container manager as root.

To run locally, first build Otter and put its binary on `PATH`:

```sh
cd otter
make build
cd ..
export PATH="$PWD/otter/bin:$PATH"
bash otter/tests/e2e/cli/check.sh
bash otter/tests/e2e/ci/alpine.sh podman rootless
```

Mutating runs use container names like `otter-test-alpine-<pid>` (override the
suffix with `OTTER_E2E_ID`) and remove those names on exit. They refuse to
start if any of the test container names are already in use. Removing the
test clone also removes the local image tag created for it.

## Other opt-in Makefile checks

```sh
make GOARCH=arm64 build   # cross-build; not part of make tests
make version VERSION=1.2.3
```

`make version` validates `VERSION` before rewriting the embedded asset
versions; it no longer accepts an unvalidated positional goal. The Makefile
echo is explicit that version, commit and build time are injected at build time
while Go's own version is reported at runtime.

## Continuous integration

[`ci-tests.yml`](../../.github/workflows/ci-tests.yml) runs on pushes and pull
requests. It builds the Go application for amd64 and arm64, runs the
`make tests` suite and a security scan, and calls the end-to-end workflows.
The end-to-end matrix includes rootful and rootless jobs for Podman, Docker
and nerdctl. The runner's Docker is rootful, so rootless Docker jobs install
Docker's rootless daemon and point `DOCKER_HOST` at it; rootless nerdctl jobs
install the full nerdctl bundle and set up rootless containerd. On alpine,
both also run `home_mapping.sh`. Every alpine job also runs `clone.sh`,
`modify.sh` and `ephemeral.sh`, in its own engine and mode. In CI, a job
whose engine or mode isn't available fails instead of skipping, so none can
pass having tested nothing.
