# Flotilla Testing

Flotilla uses one portable test environment for local runs and CI.

1. Every suite must run locally.
2. Every suite must run remotely.
3. Local and remote runs use the same launcher and the same execution environment.

The launcher is `./scripts/test-harness.sh`. It builds the environment from
[`harness/Dockerfile`](../harness/Dockerfile), copies the checked-out repository
into an ephemeral `/workspace`, and runs the requested suite inside that
container. The container starts a nested Docker daemon, so backend and
deployment tests exercise real Docker rather than a network shim.

The host needs only:

- Linux;
- a usable Docker daemon or rootless Podman (`docker info` or `podman info`);
- network access for the first environment build and nested image pulls.

The launcher auto-detects Docker first, then Podman. Override it with
`FLOTILLA_TEST_RUNTIME=docker` or `FLOTILLA_TEST_RUNTIME=podman`. The container
is privileged because nested Docker needs its own bridge network and container
namespaces; the image is built from this repository, and only this repository's
test code runs inside it.

## Running suites

```bash
./scripts/test-harness.sh verify
./scripts/test-harness.sh console
./scripts/test-harness.sh integration
./scripts/test-harness.sh release
./scripts/test-harness.sh dogfood
./scripts/test-harness.sh clean-host
./scripts/test-harness.sh all
```

`all` runs `verify`, `console`, `integration`, `release`, and `clean-host`.
`dogfood` is a separate release gate because it starts the full product stack.

Other useful entry points:

```bash
./scripts/test-harness.sh shell
./scripts/test-harness.sh -- ./verify.sh
./scripts/test-harness.sh release-build v1.0.0-rc.1
```

`release-build <tag>` writes the same Linux amd64/arm64 archives and
`checksums.txt` into the host `./dist/` directory.

The first local run builds the test environment image and is slower. Later runs
reuse the cached image; set `FLOTILLA_REBUILD_HARNESS=1` to force a rebuild.
Remote jobs set `FLOTILLA_HARNESS_CACHE=gha` to use the GitHub Actions buildx
cache for the harness image.

Nested test images are pinned by digest: the harness base (`docker:29-dind`),
dogfood service bases (`nginx:1.27-alpine`, `python:3.12-alpine`), PostgreSQL,
`traefik/whoami`, the backup helper image (`alpine:3.20`), and the local Pebble
ACME server. The clean-host Debian 12 cloud image is pinned by dated URL and
SHA-512. Update these deliberately when refreshing test dependencies.

## Suite coverage

| Suite | What it proves | Runs locally | Runs in CI |
|---|---|---|---|
| `verify` | Go formatting, vet, unit/component tests (including fleet mTLS agent RPC tests), build, golangci-lint, opinion checks, actionlint workflow checks, shell syntax and shellcheck | yes | yes |
| `console` | Locked `npm ci`, Console lint, typecheck, Vitest tests, Next static export | yes | yes |
| `integration` | Real Docker rolling deploy, health gate, scale, rollback, self-heal, volume backup/restore/purge, real ACME HTTP-01 issuance/failure/expiry-window handling against pinned Pebble, and real worker-agent mTLS enrollment/proxy/remote reconcile/logs/metrics lifecycle | yes | yes |
| `release` | Staged release build via the harness, checksum verification, clean-prefix install, idempotent reinstall, agent curl install and `.deb` packaging, tamper rejection, missing-Docker guidance, unit rendering, uninstall state retention, and explicit state purge | yes | yes |
| `clean-host` | Clean Debian 12 VM built from a pinned cloud image: systemd install/start/restart/upgrade/uninstall, secret/token handling, state retention/purge, installer-driven v0 SQLite migration, and worker-agent `.deb`/curl install, enrollment, auto placement, remote deploy/logs/ingress/destroy, drain/remove/re-enroll, and agent uninstall | yes | yes |
| `dogfood` | Release staging/install and the full product loop with real Docker/nginx/TLS, API, CLI, Console/Playwright, webhook rejection/replay, rollback/domain invariance, actual `flotilla-web` and `flotilla-demo` stacks, custom-domain verification, backup/restore/purge, and cleanup | yes | yes |
| `release-build` | The exact tagged release artifacts, built in the same environment as tests | yes | release workflow |

### The dogfood suite

`./scripts/test-harness.sh dogfood` replaces the manual happy path in
[`V1-DOGFOOD.md`](./V1-DOGFOOD.md) with an executable test. It runs entirely
inside an ephemeral container and touches only container-local `/etc/hosts`,
`/etc/nginx`, `/var/lib/nginx`, and `/tmp` state.

It performs these checks in order:

- stages a release with `scripts/release-build.sh`;
- installs it with `deploy/install.sh` into a clean prefix and temporary state root;
- verifies installed `flotillad` and `flotilla` versions;
- generates a local CA and an exact-hostname `.test` certificate;
- starts real nginx and `flotillad`;
- verifies setup-token permissions (`0600`), completes setup, and removes the token file;
- logs in with the `flotilla` CLI and runs `flotilla whoami`;
- creates a project and deploys `traefik/whoami` with a flag-only image `start_cmd`;
- verifies HTTPS routing, HTTP-to-HTTPS redirect, and the unauthenticated Console gate (`444` rule configured);
- verifies write-only env metadata and a config restart Operation;
- verifies logs SSE, `5m`/`1h`/`24h` metrics, exact rollback history with domains unchanged, and a signed GitHub-style webhook push plus rejected invalid signature and deduplicated replay;
- runs `console/scripts/browser-smoke.mjs` against the real TLS Console with Chromium;
- builds and deploys the real `flotilla-web` stack (website/docs/console/status) and `flotilla-demo` stack (PostgreSQL + attached demo);
- assigns and verifies custom domains (`flotilla.test`, `www`, `docs`, `status`, `demo`) with HTTPS routes and HTTP redirect;
- creates, downloads, and restores a PostgreSQL backup, verifies `0600` archive permissions, and purge-destroys the database while retaining the archive;
- destroys all services and confirms API rows and Docker containers are gone.

The standalone release smoke is kept separate so installer regressions can be
diagnosed without starting the full stack.

### The clean-host suite

`./scripts/test-harness.sh clean-host` boots a disposable Debian 12 VM with
QEMU from a pinned cloud image baked into the harness environment (KVM when
available, TCG fallback otherwise). Cloud-init installs Docker Engine, nginx,
and sqlite3, then the suite runs the real release installer over systemd:
clean install, service restart, upgrade to a second tag, uninstall with state
preservation, reinstall, explicit `--purge-state`, and an installer-driven
upgrade from a legacy v0 SQLite database fixture. It verifies admin/setup-token
handling, secret-key preservation, systemd/nginx cleanup, and migrated
environment/service/release/attachment rows.

## Test rules

- A bug found during dogfood or a runbook gets a regression test at the lowest
  layer that can reproduce it. The image `start_cmd` flag override is covered by
  both a reconciler unit test and the dogfood deployment.
- Do not put shims for Docker networking, nginx reload, or container health into
  a correctness gate. Shims are useful for UI exploration, but they hide the
  environment failures these gates exist to catch.
- Each test creates unique project/service/network/volume names and temp roots,
  and cleans up on success and failure.
- Wait on explicit API/operation state or served HTTP responses with deadlines;
  nginx reload and container convergence are asynchronous.
- Missing prerequisites fail the suite; they do not silently skip a gated run.
- Do not print secrets. Tests generate ephemeral credentials and keep them in
  `0600` temporary files.
- Keep CI thin: `.github/workflows/ci.yml` and `.github/workflows/release.yml`
  call the same launcher and suites used locally. The shared suite workflow is
  `.github/workflows/verify.yml`; both push/PR CI and the release workflow call
  it.
- CI steps run through `scripts/ci-step.sh`, which emits a public `::error`
  annotation, appends the failure tail to the step summary, and writes the full
  log to `.ci-logs/` for upload as a failure artifact.

## Runbook recipes

[`RUNBOOKS.md`](./RUNBOOKS.md) catalogs stack and operator runbooks. Baseline
recipes should become harness suites over the same API/CLI path, starting with
website/docs/status, web+DB+backup/restore, git monorepo, staging/production,
and operator install/upgrade/restore. Expected-gap runbooks (forum, edge
ingestion, game server, home cloud, Vercel-style previews) record missing
capabilities as failures rather than hiding them with shims.

## Release workflow

- `push` of a `v*.*.*` tag and `workflow_dispatch` with an existing `tag` input
  both run the release workflow. Use `workflow_dispatch` to rerun a failed
  publish without moving a tag.
- Release tags containing a hyphen (for example `v1.1.0-rc.1`) publish as
  prereleases. Push an RC tag through the full release workflow before creating
  the final release tag.
- The release job runs after the shared verification workflow, creates a dark
  draft release with assets, builds and pushes the Console OCI image, and only
  then publishes the GitHub release. A failure leaves the draft unpublished
  for an idempotent retry.
- The Console GHCR package must exist and be public; changing organization
  package visibility is a one-time manual GitHub UI operation because the API
  does not expose it.

## Not automated yet

The broader runbook recipes cataloged in [`RUNBOOKS.md`](./RUNBOOKS.md) are
follow-up work tracked in the workflow tickets.
