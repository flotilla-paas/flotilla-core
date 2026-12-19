# Flotilla v1.0 Dogfood Contract

Status: approved. This document fixes the v1.0 implementation contract. It
refines [`ROADMAP-v1.md`](../ROADMAP-v1.md) and builds on
[`ARCHITECTURE-v0.md`](./ARCHITECTURE-v0.md).

## Scope and invariants

v1.0 is the Console and CLI self-host release, validated first by an internal
dogfood pass. It includes:

- Console MVP and `flotilla` CLI over the public API.
- Single-admin authentication, sessions, and API tokens.
- Generic signed git webhooks for push-to-deploy.
- Persisted asynchronous operations and an explicit lifecycle state machine.
- `Project -> Environment -> Service` isolation from day one.
- Custom domains and built-in ACME TLS for exact hostnames.
- Persistent database volumes with local manual backup/restore.
- Bounded local logs and short-window metrics.

Not in v1.0: teams/RBAC/SSO, billing, marketplace, autoscaling, preview
environments, HA databases, object storage, alerting, tracing, K3s, portable
fleet restore, cross-host overlay/mesh networking, edge-device management, or
non-HTTP protocol ingress.

The original guideposts remain in force: Service is the unit of thought;
Kubernetes vocabulary stays out of the default UX; opinionated defaults with
escape hatches; UI-first, never UI-only; exact runtime rollback; secrets never
leak; portable, self-hostable intent.

## Data model, naming, and API

### Object model

- `Project -> Environment -> Service`.
- An Environment is a full isolation boundary. It owns its services, local
  Docker bridge network, env/secrets, domains, releases, attachments, and
  operations. v1.0 is single-host: there is no cross-host overlay/mesh,
  NAT traversal, subnet router, edge-device agent, or non-HTTP ingress.
- `production` is created automatically for every project. Environment cloning
  is an explicit later copy operation.
- Project slugs are globally unique. Environment slugs are unique within a
  project. Service slugs are unique within an environment.
- Slugs are lowercase, DNS-safe, and length-limited.

### Hostnames

- Every service gets a stable managed hostname:
  `<service>.<env>.<project>.<public-suffix>`.
- Custom domains are exact hostnames, globally unique across all services,
  normalized case-insensitively, and verified by DNS before ACME issuance.
- Custom domains are additive. The managed hostname remains active when custom
  domains are added or removed.

### API version and addressing

- `/api/v1` is the only public API in v1.0. `/api/v0` is retired.
- Opening a v0 SQLite database migrates it in place: create a `production`
  environment for each project and attach existing services to it. Existing
  relationships are preserved.
- Collections are nested for creation/listing:
  - `/api/v1/projects`
  - `/api/v1/projects/{project}/environments`
  - `/api/v1/environments/{env}/services`
- Items and actions use immutable global IDs:
  - `/api/v1/services/{id}`
  - `/api/v1/operations/{id}`
  - `/api/v1/releases/{id}`
- IDs are opaque and prefixed: `prj_`, `env_`, `svc_`, `rel_`, `op_`, `dom_`,
  `att_`, `tok_`, `bkp_`, and equivalent typed prefixes.
- Timestamps are UTC RFC3339.
- Lists use cursor pagination: default limit 50, maximum 200.
- Errors use a standard JSON envelope with stable error codes, message, optional
  details, and a request ID response header.
- Mutating action endpoints support `Idempotency-Key`. Keys and request
  fingerprints are stored for 24 hours. Repeating the same key and request
  returns the original Operation; reusing a key for a different request returns
  `409 Conflict`.

## Authentication, sessions, and Console gate

- There is one admin account. Passwords are hashed with Argon2id.
- First-run setup uses a one-time setup token. When stdout is an interactive
  terminal, `flotillad` prints the token once. In non-interactive or service
  mode it writes the token to `$FLOTILLA_ROOT/data/setup-token` (file mode
  `0600`, state directory mode `0700`) and logs only the path, never the raw
  token. Startup fails if the token cannot be printed or written. The
  plaintext file is removed after successful setup and on startup when an
  admin already exists. Operators retrieve it locally, for example with
  `sudo cat $FLOTILLA_ROOT/data/setup-token`. Password reset requires local
  access or a one-time token.
- API tokens are named, full-admin-scope tokens. They are shown once, stored
  hashed, revocable, optionally expiring, and track last-used time.
- Login and token endpoints are rate-limited.
- Sessions are persisted in SQLite with 7-day idle and 30-day absolute expiry.
- Logout revokes the current session. "Sign out everywhere" revokes all
  sessions. Password change or reset revokes all sessions and all API tokens.
- The admin API session cookie is `flotilla_session`, `HttpOnly; Secure;
  SameSite=Lax`, `Path=/`, and host-only to `api.<domain>` (no `Domain`
  attribute). It is never scoped to `.<domain>` and is never sent to managed
  service hostnames.
- `api.<domain>` serves `/api/v1`, CLI and webhook traffic, and a minimal public
  login page at `/login`. The apex Login button links to that page. Successful
  login sets the host-only API cookie and redirects to the Console handoff
  endpoint on `console.<domain>` with a short-lived, single-use handoff token.
- `console.<domain>` exchanges the one-time handoff at
  `/auth/console/complete` for a host-only `flotilla_console_session` cookie,
  separate from the admin API session credential. The control plane validates
  that cookie at `/auth/console/verify`. Both routes are proxied to the control
  plane as Console system routes; deployed-service vhosts never serve or alias
  them.
- `console.<domain>` is gated by nginx `auth_request` against the control-plane
  Console session verification route. Unauthenticated requests receive `444`
  rather than an application response. Authenticated requests are proxied to
  the static Console SPA.
- The Console calls `api.<domain>` directly with credentials. CORS uses an
  exact-origin allowlist for the apex and Console origins with credentials
  enabled. The Console cookie is only for the host gate and cannot authenticate
  admin API calls; the API still requires the host-only API cookie or a Bearer
  token.
- Cookie-authenticated mutations require an allowlisted exact `Origin` and the
  `X-CSRF-Token` returned by the session endpoint. Bearer-token requests are
  exempt. Logout or session revocation invalidates the linked Console session.
- Local `.test` development uses the same topology with a local CA/mkcert.
- Authentication is enforced independently on every API route. The Console host
  gate is concealment and UX, not the security boundary.

## Operations, lifecycle, and releases

### Operations

- Every mutating async action creates a persisted Operation.
- Operation statuses: `pending | running | succeeded | failed | cancelled`.
- An Operation records stage/progress detail, resource references, timestamps,
  error code/message, and orderable SSE events.
- Action endpoints return `202` with the Operation ID.
- `POST /api/v1/operations/{id}/cancel` requests cancellation.
- Operation event streams support replay via SSE event IDs.
- User-facing service states are `Live`, `Deploying`, `Rolling back`,
  `Restarting`, `Degraded`, `Failed`, and `Destroying`.
- There is no `Stopped` state, no Stop/Start action, and no scale-to-zero in
  v1.0. Replicas remain at least one.

### Transitions and cancellation

- A pure transition function defines legal state changes and effects.
- Cancellation succeeds only before the operation's commit point: queued,
  building, or starting/health-checking before route swap.
- After route swap, backend commit, or destroy effects begin, cancellation
  returns `409 Conflict` and the operation completes.
- Cancelled builds/rollouts clean up partial artifacts and partial new replicas,
  leaving the last-good release serving.
- On daemon restart, persisted `pending`/`running` operations become `failed`
  with an `interrupted` error. Uncommitted releases never become active.
- The reconciler re-establishes runtime from the last committed Release.
  Retrying requires a new Operation.

### Releases and config changes

- Releases are immutable, append-only runtime snapshots.
- Runtime-affecting changes after a live release (deploy, env change,
  attachment change, replica count change) persist the change, create a new
  Release snapshot, and create the corresponding Operation.
- A Release snapshot contains image digest, command/port/health settings,
  encrypted env snapshot, attachments, and replica count. Domains are separate
  routing configuration and are excluded.
- Pre-live config edits remain draft service configuration until the first
  deploy snapshots them.
- If a config/restart Operation fails, the previous Release remains active, the
  new Release stays recorded but inactive, and the service shows a
  failed/pending-restart state with an explicit retry action.
- Rollback creates a new Release and Operation with `rollback_of` set to the
  target. The restored runtime bundle is exact; custom domains and routing stay
  unchanged.

### Webhooks

- Each service has one public webhook endpoint:
  `POST /api/v1/webhooks/git/{service}`.
- Each service has a generated webhook secret that can be rotated.
- Supported authentication headers:
  - GitHub: `X-Hub-Signature-256`
  - GitLab: `X-Gitlab-Token`
  - Generic: `X-Flotilla-Signature`
- Signature checks use constant-time comparison.
- Only pushes to the service's configured ref/branch trigger work.
- Ping and non-matching events are ignored with `200`.
- Accepted pushes create a deploy Operation (`202`).
- Deliveries are deduplicated by delivery ID/commit. The endpoint is
  rate-limited.

## Domains and TLS

- Built-in ACME HTTP-01 for exact hostnames.
- API/Console expose DNS verification instructions and certificate
  status/expiry.
- HTTP redirects to HTTPS.
- Certificates renew automatically around 30 days before expiry with
  retry/backoff.
- ACME requires `FLOTILLA_ACME_EMAIL`.
- Let's Encrypt production is the default. An explicit directory override
  selects staging for tests/non-production.
- Certificates and ACME account material live under `$FLOTILLA_ROOT/certs` with
  restrictive permissions.
- Wildcard/DNS-01 certificates and an external-terminator mode are deferred.
- Local `.test` hostnames use local CA certificates.

## Persistent data, volumes, and backups

- Database presets: PostgreSQL, MySQL/MariaDB, and Redis using standard data
  paths. An advanced `data_path` overrides the path for other images.
- Unknown images get no persistent volume unless `data_path` is configured.
- Database volumes are named Docker volumes and survive container
  replacement/reconcile.
- Destroying a database service requires `purge_data=true` and deletes the
  named volume in the same operation. The API rejects database destroy without
  it. The CLI requires `--purge-data`. The Console checkbox is unchecked by
  default and keeps Destroy disabled until checked.
- There is no destroy-with-orphan-volume path. Manual backups are the only
  keep-data path.
- Manual backups are volume-level tar archives stored under
  `$FLOTILLA_ROOT/backups`.
- Backups can be created, listed, downloaded, and restored through API/CLI.
- Restore is a single offline Operation that stops/replaces the service
  container, restores the volume, and restarts it.
- Scheduled/offsite backups, point-in-time recovery, and portable fleet restore
  are deferred.

## Observability

- Docker json-file log rotation is fixed at `10m` x `5` per container.
- Logs API supports tail, since, and substring filtering, capped at the latest
  1,000 lines per query.
- Metrics are sampled every 15 seconds into SQLite with 24-hour retention.
- Metrics fields: CPU percent, memory used/limit, network RX/TX, restart count.
- Query ranges: `5m`, `1h`, `24h`, downsampled server-side.
- No external observability stack, alerting, or tracing in v1.0.

## CLI

- Binary name: `flotilla`.
- `flotilla auth login` exchanges the admin password over TLS for a named API
  token stored in `~/.config/flotilla/config.toml` with `0600` permissions.
- `FLOTILLA_API_URL` and `FLOTILLA_TOKEN` override config.
- Local development supports supplying a CA file; no insecure-TLS shortcut.
- Commands cover auth, projects, environments, services, deploy, operations and
  cancel, logs, metrics, env, domains, attachments, tokens, backups, rollback,
  and destroy.
- Output is human-readable tables plus `--json`.
- No interactive TUI.
- Destructive commands require explicit flags (`--yes`, `--purge-data`).

## Console

- Static-exported Next.js + Tailwind SPA in `console/`, served as a Flotilla
  web service with no Node server runtime.
- Navigation: project switcher -> project overview (environment switcher,
  service list) -> service tabs (`Overview`, `Releases`, `Logs`, `Metrics`,
  `Env`, `Domains`, `Attachments`, `Settings`).
- Create service is a single-page form with source choice (git/image), defaults,
  and an Advanced section. "Create & deploy" is primary; "Create only" is
  secondary.
- Deploy progress appears live on the service overview with deep-linkable
  operation and Release detail pages.
- Rollback confirmation shows current vs target Release summary.
- Destroy requires typing the service name. Database services also require the
  unchecked-by-default data deletion checkbox.
- No separate fleet/node screen and no Kubernetes vocabulary.
- Every Console action uses the public API.
- All env values are write-only after saving: encrypted at rest and never
  returned in plaintext by API, Console, or CLI. Reads expose keys and metadata
  only. Values are set/overwritten/deleted by key.

## Dogfood topology

Local `.test` hostnames:

- `flotilla.test` and `www.flotilla.test`
- `api.flotilla.test`
- `console.flotilla.test`
- `docs.flotilla.test`
- `status.flotilla.test`

Projects and services:

- `flotilla-web` / `production`
  - `website` on apex + `www`
  - `docs`
  - `console`
  - `status`
- `flotilla-demo` / `production`
  - PostgreSQL service
  - small demo web service to exercise attachments, persistent volumes, and
    backup/restore
- `api.<domain>` and the login page are control-plane system routes, not a
  managed project service.

The v1.0 website surface is a minimal landing page, Login link, and docs.
Pricing, trust/legal, and changelog pages are deferred until commercial
launch.

## Verification and release gate

Local gate scripts:

- `./verify.sh`: Go format, vet, unit/race tests, build, golangci-lint, opinion
  checks, shell syntax, shellcheck.
- `./verify-console.sh`: locked npm install, typecheck, lint, unit/component
  tests, production build.
- `./verify-integration.sh`: `FLOTILLA_DOCKER_TESTS=1` Docker flows covering
  deploy, webhook, rollback, auth, volumes, backup/restore, and recovery.

GitHub CI runs all three local scripts. A Playwright browser smoke against the
live local `.test` stack is part of the dogfood checklist initially and moves
into CI only once stable.

`v1.0.0-rc.1` is tagged after the local dogfood checklist passes, and
`v1.0.0` after the clean-host installer/release smoke also passes:

- v0 database migration and `/api/v1` behavior.
- Admin setup/login, Console `444` gate, and CLI token login.
- `flotilla-web` services deployed through Flotilla and healthy.
- Signed webhook fixture push-to-deploy.
- Operation lifecycle, SSE, cancellation pre-commit, crash recovery.
- Exact rollback.
- Write-only env handling and config-change Release/restart operations.
- Managed and custom domain routing with local TLS and ACME integration
  coverage.
- PostgreSQL volume persistence, backup/restore, and explicit purge.
- Bounded logs/metrics in API, CLI, and Console.
- Console create/deploy/rollback/logs/env/backup/destroy workflows.
- CLI/API parity with no Console-only endpoints.
- Updated README, API, DEVELOPMENT, architecture, and release notes.
- All three gate scripts green.
- Release packaging, checksums, pinned installer, and clean-host install smoke
  test pass.

### Release gates

- **Internal dogfood pass**: local `.test` stack and checklist above; engineering
  verification on a development machine.
- **v1.0.0 self-host release**: tagged GitHub release with Linux `amd64`/`arm64`
  binaries, checksums, pinned `curl | sh` installer, Console OCI image plus
  static assets, upgrade/uninstall docs, and clean-host install smoke test.
  Intended for personal use and early self-hosters; no production TLD or
  commercial launch is required. Personal daily-use dogfooding is expected to
  begin on the v1.1 multi-VM release (Proxmox host plus a few VMs).
- **Commercial launch**: separate later gate covering a production TLD, expanded
  marketing site (pricing/trust/legal/changelog), real public DNS + Let's
  Encrypt issuance + live GitHub webhook delivery, and support/announcement
  planning. It is not required to tag `v1.0.0` and does not block the
  self-host release.
