# Flotilla v1.0.0 Release Notes

Flotilla v1.0 makes the self-hosted control plane usable day to day through the
public API, `flotilla` CLI, and static Console.

## Highlights

- `Project -> Environment -> Service` isolation with automatic `production`
  environments and managed hostnames.
- Single-admin auth with host-only session cookies, Console handoff gate, API
  tokens, and CLI login.
- Persisted asynchronous Operations with lifecycle state machine, SSE replay,
  cancellation before commit points, retry, idempotency keys, and restart
  recovery.
- Immutable Release snapshots, write-only encrypted env, attachments, exact
  rollback, and config restart Operations.
- Signed git webhooks with secret rotation and delivery deduplication.
- Custom domains, DNS verification, built-in ACME HTTP-01 TLS, and local
  `.test` TLS mode.
- Persistent database volumes, manual tar backups, offline restore, and
  explicit purge-on-destroy.
- Bounded logs (1,000-line query cap, redaction, Docker rotation) and metrics
  sampling with `5m`/`1h`/`24h` ranges.
- Static-exported Console and full CLI command surface.
- Local verification gates for Go, Console, and Docker integration plus
  tag-triggered release packaging with checksums and pinned installer.
- Clean-host Debian VM validation for systemd install/restart/upgrade/uninstall
  and legacy v0 SQLite upgrade, plus real Pebble ACME HTTP-01 coverage.
- Published Console OCI image: `ghcr.io/flotilla-paas/flotilla-console:v1.0.0`
  (switch package visibility to Public in GitHub settings if it is still private).

## Upgrade notes

- v0 SQLite databases migrate in place; existing services are attached to the
  created `production` environment.
- v0 routes are retired in favor of `/api/v1`; update clients and scripts.
- The admin session cookie is host-only; configure `FLOTILLA_PUBLIC_DOMAIN`,
  `FLOTILLA_CONSOLE_ORIGIN`, CORS origins, and trusted proxy settings per
  `DEVELOPMENT.md`.
- Webhooks, custom domains/ACME, volumes/backups, and Console distribution are
  new in v1.

## Not included

Teams/RBAC/SSO, billing, marketplace, autoscaling, preview environments, HA
databases, object storage, alerting, tracing, K3s, and portable fleet restore.
